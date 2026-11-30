package facade4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
)

// MarkAllNotificationsReadRequest marks EVERY unread in-app inbox notification read
// for the authenticated caller. SpaceID selects the scope, with the SAME semantics
// as MarkNotificationReadRequest:
//   - empty SpaceID: the caller's own user-level inbox (/users/{callerUserID}/notifications);
//   - set SpaceID:   the space-scoped inbox (/spaces/{spaceID}/notifications), which
//     requires the caller to be a member of that space.
//
// As with single mark-read, there is deliberately no userID field: the user-level
// scope is ALWAYS the caller's own, so the caller can never bulk-read another user's inbox.
type MarkAllNotificationsReadRequest struct {
	SpaceID string `json:"spaceID,omitempty"`
}

// Validate satisfies facade.Request. All fields are optional (an empty body means
// "mark my own user-level inbox"), so there is nothing to require.
func (r MarkAllNotificationsReadRequest) Validate() error {
	return nil
}

// markAllReadFunc is an overridable seam over the bulk store write (mirroring
// markReadFunc) so tests can assert the authZ DECISION — the resolved scope — without
// a DB round-trip. This matters because dalgo2memory flattens same-leaf-id docs across
// parents, so the "user-level scope is always the caller" property can only be verified
// on the resolved scope. Production Firestore isolates by the full document path.
var markAllReadFunc = inbox4notificator.MarkAllRead

// MarkAllNotificationsRead marks all of the authenticated caller's inbox notifications
// read (the bulk counterpart of MarkNotificationRead). AuthZ mirrors single mark-read
// exactly:
//   - user-level (no SpaceID): the scope is ALWAYS the caller's own userID.
//   - space-scoped (SpaceID set): the caller MUST be a member of that space (same
//     authoritative SpaceDbo.UserIDs / HasUser check); a non-member gets facade.ErrForbidden.
//
// MarkAllRead is idempotent and treats a missing/empty collection as a no-op.
func MarkAllNotificationsRead(ctx context.Context, userID string, request MarkAllNotificationsReadRequest) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return err
	}
	return service.MarkAllNotificationsRead(ctx, userID, request)
}

// MarkAllNotificationsRead marks all matching notifications using the service DB.
func (s *Service) MarkAllNotificationsRead(ctx context.Context, userID string, request MarkAllNotificationsReadRequest) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}

	var scope inbox4notificator.Scope
	if request.SpaceID != "" {
		// Space-scoped: authorize membership before touching any doc.
		isMember, mErr := isSpaceMemberFunc(ctx, s.db, request.SpaceID, userID)
		if mErr != nil {
			return fmt.Errorf("failed to verify space membership for spaceID=%s: %w", request.SpaceID, mErr)
		}
		if !isMember {
			return fmt.Errorf("%w: user %s is not a member of space %s", facade.ErrForbidden, userID, request.SpaceID)
		}
		scope = inbox4notificator.Scope{SpaceID: request.SpaceID}
	} else {
		// User-level: the scope is the caller's own userID — never another user's.
		scope = inbox4notificator.Scope{UserID: userID}
	}

	_, err := markAllReadFunc(ctx, s.db, scope)
	return err
}
