package facade4notificator

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// MarkNotificationReadRequest marks ONE in-app inbox notification read (design §5
// item 8). ID is the inbox doc id (the notification's dedup identity). SpaceID
// selects the scope: when set, the target is the space-scoped doc
// /spaces/{spaceID}/notifications/{id}; when empty, the target is the AUTHENTICATED
// caller's own user-level doc /users/{callerUserID}/notifications/{id}.
//
// There is deliberately no userID field: a user-level doc is ALWAYS the caller's
// own, so the caller can never address another user's inbox.
type MarkNotificationReadRequest struct {
	ID      string `json:"id"`
	SpaceID string `json:"spaceID,omitempty"`
}

// Validate checks the required fields.
func (r MarkNotificationReadRequest) Validate() error {
	if r.ID == "" {
		return validation.NewErrRequestIsMissingRequiredField("id")
	}
	return nil
}

// getSpaceMemberUserIDsForAuth is a seam over the authoritative space-membership
// read (SpaceDbo.UserIDs via facade4spaceus.GetSpaceByID + SpaceDbo.HasUser) — the
// SAME membership source every space read/write is authorized against and that the
// notify.go space fan-out uses. Injectable so tests assert the authZ decision
// without seeding a full space record.
var isSpaceMemberFunc = func(ctx context.Context, db dal.DB, spaceID, userID string) (bool, error) {
	space, err := facade4spaceus.GetSpaceByID(ctx, db, coretypes.SpaceID(spaceID))
	if err != nil {
		return false, err
	}
	if !space.Record.Exists() {
		return false, fmt.Errorf("space %q not found", spaceID)
	}
	return space.Data.HasUser(userID), nil
}

// markReadFunc is an overridable seam over the store write (like isSpaceMemberFunc)
// so tests can assert the authZ DECISION — the scope the facade
// resolves — without a DB round-trip. That matters here because dalgo2memory flattens
// same-leaf-id docs across parents (it keys by collection/id, not the full path), so
// the "user-level scope is always the caller" property can only be verified on the
// resolved scope, not by writing+reading two users' same-id docs. Production Firestore
// isolates by the full document path, so the resolved scope is the real guarantee.
var markReadFunc = inbox4notificator.MarkRead

// MarkNotificationRead marks the requested inbox notification read for the
// authenticated caller (design §5 item 8). AuthZ (critical):
//   - user-level doc (no SpaceID): the scope is ALWAYS the caller's own userID, so
//     another user's docs are unreachable by construction.
//   - space-scoped doc (SpaceID set): the caller MUST be a member of that space
//     (reuses the authoritative SpaceDbo.UserIDs / HasUser membership check, the
//     same one notify.go fans out against). A non-member is rejected with
//     facade.ErrForbidden.
//
// MarkRead is idempotent and treats a missing doc as a no-op, so a double mark or a
// stale id is not an error.
func MarkNotificationRead(ctx context.Context, userID string, request MarkNotificationReadRequest) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	if err := request.Validate(); err != nil {
		return err
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return err
	}
	return service.MarkNotificationRead(ctx, userID, request)
}

// MarkNotificationRead marks one notification using the service DB.
func (s *Service) MarkNotificationRead(ctx context.Context, userID string, request MarkNotificationReadRequest) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	if err := request.Validate(); err != nil {
		return err
	}

	var scope inbox4notificator.Scope
	if request.SpaceID != "" {
		// Space-scoped: authorize membership before touching the doc.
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

	return markReadFunc(ctx, s.db, scope, request.ID)
}
