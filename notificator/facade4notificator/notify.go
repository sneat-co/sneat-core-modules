package facade4notificator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// Notification is the high-level, channel-agnostic entry point extensions call at
// the moment a business event happens (design §2.1). The tuple
// {Extension, SubjectKind, SubjectID, EventID} is the idempotency/dedup key — the
// same tree key AddNotification already uses — so re-delivering the same business
// event is a safe no-op.
//
// Recipients: supply EXACTLY ONE of UserID (notify one user) or SpaceID
// (space-scoped fan-out to every space member). ExcludeUserIDs is only meaningful
// for the SpaceID case (e.g. skip the actor who caused the event).
type Notification struct {
	Extension   coretypes.ExtID `json:"extension"`
	SubjectKind string          `json:"subjectKind"`
	SubjectID   string          `json:"subjectID"`
	EventID     string          `json:"eventID"`

	// UserID notifies exactly one user. Mutually exclusive with SpaceID.
	UserID string `json:"userID,omitempty"`
	// SpaceID fans the notification out to every member of the space. Mutually
	// exclusive with UserID.
	SpaceID string `json:"spaceID,omitempty"`
	// ExcludeUserIDs are member userIDs to skip during a SpaceID fan-out.
	ExcludeUserIDs []string `json:"excludeUserIDs,omitempty"`

	// Params is structured data for the registered NotificationTypeSpec.Render.
	Params map[string]any `json:"params,omitempty"`
	// NotBefore optionally holds delivery until the given time.
	NotBefore time.Time `json:"notBefore,omitempty"`
}

// Validate checks the required fields and the UserID-xor-SpaceID recipient rule.
func (v Notification) Validate() error {
	if v.Extension == "" {
		return validation.NewErrRequestIsMissingRequiredField("extension")
	}
	if v.SubjectKind == "" {
		return validation.NewErrRequestIsMissingRequiredField("subjectKind")
	}
	if v.SubjectID == "" {
		return validation.NewErrRequestIsMissingRequiredField("subjectID")
	}
	if v.EventID == "" {
		return validation.NewErrRequestIsMissingRequiredField("eventID")
	}
	if v.UserID == "" && v.SpaceID == "" {
		return validation.NewBadRequestError(errors.New("exactly one of userID or spaceID is required"))
	}
	if v.UserID != "" && v.SpaceID != "" {
		return validation.NewBadRequestError(errors.New("userID and spaceID are mutually exclusive"))
	}
	return nil
}

// getSpaceMemberUserIDs resolves a space's member userIDs. It reads the
// authoritative space membership list (SpaceDbo.UserIDs) via facade4spaceus — the
// same field every space read/write is authorized against — so space-scoped
// fan-out never invents membership. It is a seam so tests can inject members
// without seeding a full space record.
var getSpaceMemberUserIDs = func(ctx context.Context, db dal.DB, spaceID string) ([]string, error) {
	space, err := facade4spaceus.GetSpaceByID(ctx, db, coretypes.SpaceID(spaceID))
	if err != nil {
		return nil, err
	}
	if !space.Record.Exists() {
		return nil, fmt.Errorf("space %q not found", spaceID)
	}
	return space.Data.UserIDs, nil
}

// Notify is the unified facade (design §2.1–2.2, §2.6): it looks up the
// registered NotificationTypeSpec for (Extension, SubjectKind, EventID), resolves
// the recipient set (one user, or a space's members minus ExcludeUserIDs), and
// enqueues one deduplicated, async delivery per recipient by reusing the existing
// AddNotification path — which persists the {Extension.SubjectKind.SubjectID.EventID}
// tree key (idempotent: a repeat call is a no-op) and enqueues the Cloud Tasks
// delayer. The recipient's own linked channels and the spec's DefaultChannels →
// FallbackChain then drive per-channel delivery in the async worker (§2.4).
//
// It returns the userIDs a notification was enqueued for. A per-recipient failure
// during a fan-out does not abort the others; the joined error is returned.
func Notify(ctx context.Context, n Notification) (recipients []string, err error) {
	if err = validateNotification(n); err != nil {
		return nil, err
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return service.Notify(ctx, n)
}

// Notify resolves recipients and queues notifications using the service DB.
func (s *Service) Notify(ctx context.Context, n Notification) (recipients []string, err error) {
	if err = validateNotification(n); err != nil {
		return nil, err
	}

	var userIDs []string
	if n.UserID != "" {
		userIDs = []string{n.UserID}
	} else {
		members, mErr := getSpaceMemberUserIDs(ctx, s.db, n.SpaceID)
		if mErr != nil {
			return nil, fmt.Errorf("failed to resolve members of spaceID=%s: %w", n.SpaceID, mErr)
		}
		excluded := make(map[string]bool, len(n.ExcludeUserIDs))
		for _, id := range n.ExcludeUserIDs {
			excluded[id] = true
		}
		for _, id := range members {
			if id == "" || excluded[id] {
				continue
			}
			userIDs = append(userIDs, id)
		}
	}

	now := time.Now()
	for _, userID := range userIDs {
		req := AddNotificationRequest{
			Extension:   n.Extension,
			UserID:      userID,
			SubjectKind: n.SubjectKind,
			SubjectID:   n.SubjectID,
			EventID:     n.EventID,
			// CreatedOn is required metadata; there is no single originating bot for
			// a converged notification, so record the extension that raised it.
			CreatedOn: string(n.Extension),
			CreateAt:  now,
			NotBefore: n.NotBefore,
			Params:    n.Params,
			// Propagate the originating space so the async in-app channel can route
			// the inbox write to /spaces/{spaceID}/notifications (design §2.6). Empty
			// for user-level notifications. Non-in-app channels ignore it.
			SpaceID: n.SpaceID,
		}
		if _, aErr := addNotificationFunc(ctx, s, req); aErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to enqueue notification for userID=%s: %w", userID, aErr))
			continue
		}
		recipients = append(recipients, userID)
	}
	return recipients, err
}

func validateNotification(n Notification) error {
	if err := n.Validate(); err != nil {
		return err
	}
	// A notification type must be registered for the extension (design §2.2): no
	// spec means no channels and no renderer, so there is nothing to deliver.
	if _, ok := extensions4notificator.GetNotificationType(string(n.Extension)); !ok {
		return fmt.Errorf("no notification type registered for extension %q", n.Extension)
	}
	return nil
}

// addNotificationFunc is a seam over AddNotification for testing Notify's
// fan-out/dedup orchestration independently of the persistence layer.
var addNotificationFunc = func(ctx context.Context, service *Service, request AddNotificationRequest) (entries4notificator.NotificatorUserEntry, error) {
	return service.AddNotification(ctx, request)
}
