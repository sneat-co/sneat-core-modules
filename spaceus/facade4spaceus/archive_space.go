package facade4spaceus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// The refusals of archiving and restoring a Space. The messages are shown to
// people.
var (
	ErrArchivePersonalSpace   = fmt.Errorf("%w: a personal space can not be archived", facade.ErrBadRequest)
	ErrArchiveHasActiveChild  = fmt.Errorf("%w: archive the active child spaces first", facade.ErrBadRequest)
	ErrRestoreParentNotActive = fmt.Errorf("%w: restore the parent space first", facade.ErrBadRequest)
)

// ArchiveSpace archives a Space on behalf of a current owner or admin of it or
// of its parent. The
// Space and its data are kept and its members stay members, but it is no longer
// listed among their Spaces. This is how a last owner, who can not leave,
// closes a Space. Archiving an archived Space changes nothing.
func ArchiveSpace(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest) error {
	return setSpaceStatus(ctx, request, dbmodels.StatusArchived)
}

// RestoreSpace makes an archived Space active again on behalf of a current
// owner or admin of it or of its parent.
func RestoreSpace(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest) error {
	return setSpaceStatus(ctx, request, dbmodels.StatusActive)
}

func setSpaceStatus(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest, status dbmodels.Status) error {
	if err := request.Validate(); err != nil {
		return err
	}
	authority := NewRootSpaceLifecycleAuthority()
	actorID := ctx.User().GetUserID()
	observedAt := authority.now().UTC()
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := authority.transitionRootSpaceStatusTx(ctx, tx,
			contract4spaceus.RootSpaceStatusTransitionRequest{SpaceID: request.SpaceID, TargetStatus: status},
			actorID, observedAt, true)
		return err
	})
}

// readSpaceForStatusTransition authorises the actor and returns the Space. A
// current owner or admin of the parent may archive and restore a child too:
// any member may create a child, whose creator is then its only owner, and an
// active child keeps its parent from being archived, so without this a member
// could keep the parent's last owner from ever closing it. The refusal is the
// same for a missing Space and for every other caller.
func readSpaceForStatusTransition(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, actorID string) (
	space dbo4spaceus.SpaceEntry, actor dbo4userus.UserEntry, err error,
) {
	space, actor, err = dal4spaceus.ReadSpaceManagerInSession(ctx, tx, spaceID, actorID)
	if !dal4spaceus.IsNotSpaceManager(err) || space.Record == nil || !space.Record.Exists() {
		return space, actor, err
	}
	parentID := coretypes.SpaceID(space.Data.ParentSpaceID)
	if coretypes.ValidateSpaceID(parentID) != nil { // none, or a corrupt record
		return space, actor, err
	}
	_, actor, err = dal4spaceus.ReadSpaceManagerInSession(ctx, tx, parentID, actorID)
	return space, actor, err
}

// checkSpaceStatusTransition holds the rules for archiving and restoring:
//   - a personal Space can not be archived (founder, 2026-12-26);
//   - a Space with an active child can not be archived, and a child can not be
//     restored under a parent that is not active, so an active child is never
//     under an archived parent.
//
// It only reads.
func checkSpaceStatusTransition(ctx context.Context, tx dal.ReadSession, space dbo4spaceus.SpaceEntry, target dbmodels.Status) error {
	if target == dbmodels.StatusArchived {
		if coretypes.CanonicalSpaceType(space.Data.Type) == coretypes.SpaceTypePersonal {
			return ErrArchivePersonalSpace
		}
		childID, err := firstChildSpaceID(ctx, tx, space.ID, dal.WhereField("status", dal.Equal, dbmodels.StatusActive))
		if err != nil {
			return err
		}
		if childID != "" {
			return ErrArchiveHasActiveChild
		}
		return nil
	}
	if space.Data.ParentSpaceID == "" {
		return nil
	}
	parentID := coretypes.SpaceID(space.Data.ParentSpaceID)
	if err := coretypes.ValidateSpaceID(parentID); err != nil {
		return fmt.Errorf("the space has a malformed parent space ID: %w", err)
	}
	parent := dbo4spaceus.NewSpaceEntry(parentID)
	if err := tx.Get(ctx, parent.Record); err != nil {
		return fmt.Errorf("failed to read the parent space: %w", err)
	}
	if parent.Data.Status != dbmodels.StatusActive {
		return ErrRestoreParentNotActive
	}
	return nil
}
