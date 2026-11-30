package facade4notificator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/delayers4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/logus"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

type AddNotificationRequest struct {
	Extension   coretypes.ExtID `json:"extension"`
	UserID      string          `json:"userID"`
	SubjectKind string          `json:"subjectKind"`
	SubjectID   string          `json:"subjectID"`
	EventID     string          `json:"eventID"`
	CreatedOn   string          `json:"createdOn"`
	CreateAt    time.Time       `json:"createAt"`
	NotBefore   time.Time       `json:"notBefore,omitempty"`
	// SpaceID, when set, records that this event came from a space-scoped
	// Notification fan-out (design §2.6). It is persisted on the event so the async
	// in-app channel routes the inbox write to the space path. Empty for user-level
	// notifications. Additive: does not affect any existing channel.
	SpaceID string `json:"spaceID,omitempty"`
	// Params carries structured render parameters, persisted with the event so the
	// async render step can build the per-channel message (design §2.1/§2.2).
	Params map[string]any `json:"params,omitempty"`
	//
	//ReplacesEventIDs          []string `json:"replacesEventIDs,omitempty"`
	IgnoreForPendingEventIDs []string `json:"ignoreForPendingEventIDs,omitempty"`
	ResetNotBeforeIfIgnored  bool     `json:"updateNotBeforeIfIgnored,omitempty"`
}

func (v AddNotificationRequest) Validate() error {
	if v.Extension == "" {
		return validation.NewErrRecordIsMissingRequiredField("extension")
	}
	if v.UserID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID")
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
	if v.CreatedOn == "" {
		return validation.NewErrRequestIsMissingRequiredField("createdOn")
	}
	if v.CreateAt.IsZero() {
		return validation.NewErrRequestIsMissingRequiredField("createAt")
	}
	return nil
}

func AddNotification(ctx context.Context, r AddNotificationRequest) (notificatorUser entries4notificator.NotificatorUserEntry, err error) {
	if err = r.Validate(); err != nil {
		return
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return notificatorUser, err
	}
	return service.AddNotification(ctx, r)
}

// AddNotification validates and queues a notification using the service DB.
func (s *Service) AddNotification(ctx context.Context, r AddNotificationRequest) (notificatorUser entries4notificator.NotificatorUserEntry, err error) {
	if err = r.Validate(); err != nil {
		return
	}

	if err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		notificatorUser, err = addNotificationTx(ctx, tx, r)
		return err
	}); err != nil {
		return
	}

	now := time.Now()

	var delayForSendUserNotifications time.Duration
	if notificatorUser.Data.EarliestSendAt.After(now) {
		delayForSendUserNotifications = notificatorUser.Data.EarliestSendAt.Sub(now)
	} else {
		delayForSendUserNotifications = time.Second
	}
	if err = delayers4notificator.DelaySendUserNotifications(ctx, r.UserID, delayForSendUserNotifications); err != nil {
		// The record is durable, but no worker may have been scheduled. Return the
		// error so callers retry; dedup replay keeps the event and schedules again.
		err = fmt.Errorf("schedule durable user notification: %w", err)
	}
	return
}

func addNotificationTx(
	ctx context.Context, tx dal.ReadwriteTransaction, r AddNotificationRequest,
) (
	notificatorUser entries4notificator.NotificatorUserEntry, err error,
) {
	notificatorUser = entries4notificator.NewNotificatorUserEntry(r.UserID)
	if err = tx.Get(ctx, notificatorUser.Record); err != nil && !record.IsNotFound(err) {
		return
	}
	var updates []update.Update
	if notificatorUser.Data.Extensions == nil {
		notificatorUser.Data.Extensions = make(map[string]models4notificator.SubjectsByType, 1)
	}
	subjectsByType := notificatorUser.Data.Extensions[string(r.Extension)]
	if subjectsByType == nil {
		subjectsByType = make(models4notificator.SubjectsByType, 1)
		notificatorUser.Data.Extensions[string(r.Extension)] = subjectsByType
	}
	subjects := subjectsByType[r.SubjectKind]
	if subjects == nil {
		subjects = make(models4notificator.Subjects, 1)
		subjectsByType[r.SubjectKind] = subjects
	}
	subject := subjects[r.SubjectID]
	if subject == nil {
		subject = make(models4notificator.Subject, 1)
		subjects[r.SubjectID] = subject
	}
	// Dedup key: an event is keyed by its EventID under the subject (events are
	// stored at subject[r.EventID] below). Reading by r.EventID is what makes a
	// repeat AddNotification for the same Extension.SubjectKind.SubjectID.EventID a
	// no-op — the design's stated idempotency guarantee (§2.1). (This previously
	// read subject[r.SubjectID], which — when SubjectID != EventID — never matched
	// the stored event and so re-created it on every call, defeating dedup.)
	event := subject[r.EventID]
	if event == nil {
		event = &models4notificator.NotificationEvent{
			Status:         const4notificator.NotificationStatusDelayed,
			CreatedAtField: with.CreatedAtField{CreatedAt: r.CreateAt},
			CreatedOn:      r.CreatedOn,
			NotBefore:      r.NotBefore,
			Params:         r.Params,
			SpaceID:        r.SpaceID,
		}
		var ignored = false
		for _, ignoreIfPendingEventID := range r.IgnoreForPendingEventIDs {
			if _, ok := subject[ignoreIfPendingEventID]; ok {
				if r.ResetNotBeforeIfIgnored && !r.NotBefore.IsZero() {
					var notBeforeResetForEventIDs []string
					for _, ignoreIfPendingEventID = range r.IgnoreForPendingEventIDs {
						for eventID, pendingEvent := range subject {
							if eventID == ignoreIfPendingEventID {
								pendingEvent.NotBefore = r.NotBefore
								notBeforeResetForEventIDs = append(notBeforeResetForEventIDs, eventID)
							}
						}
					}
					for _, pendingEventID := range notBeforeResetForEventIDs {
						updates = append(updates, update.ByFieldPath([]string{
							"extensions", string(r.Extension), r.SubjectKind, r.SubjectID, pendingEventID, "notBefore"},
							subject,
						))
					}
					logus.Infof(ctx, "%s event ignored for subject{kind=%s, id=%s} and 'notBefore' field reset for events: %s",
						r.EventID, r.SubjectKind, r.SubjectID, strings.Join(notBeforeResetForEventIDs, ","))
				} else {
					logus.Infof(ctx, "%s event ignored for subject{kind=%s, id=%s}", r.EventID, r.SubjectKind, r.SubjectID)
				}
				ignored = true
			}
		}
		if !ignored {
			subject[r.EventID] = event
			updates = append(updates, update.ByFieldPath([]string{"extensions", string(r.Extension), r.SubjectKind, r.SubjectID}, subject))
		}
	}
	if len(updates) > 0 {
		updates = append(updates, notificatorUser.Data.UpdateEarliestSendAt()...)
		if err = notificatorUser.Data.Validate(); err != nil {
			return
		}
		if notificatorUser.Record.Exists() {
			if err = tx.Update(ctx, notificatorUser.Key, updates); err != nil {
				return
			}
		} else if err = tx.Insert(ctx, notificatorUser.Record); err != nil {
			return
		}
	}
	return
}
