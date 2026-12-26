package facade4spaceus

import (
	"fmt"
	"slices"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// CreateChildSpace creates a child Space under a parent the caller is a member
// of — e.g. a club's team ("Girls U14"). The child is a Space of type "team" —
// its own type, so URLs and user-record briefs say what it is — and inherits
// the parent's module markers, so it behaves as the same product's Space.
//
// Like RegisterSpace, this is idempotently resumable rather than atomic:
// CreateSpace owns its own transaction (it runs a user worker), and linking to
// the parent runs a space worker on the child. A retry with the same RequestID
// replays onto the same child and re-applies the link, which is a no-op when
// already set.
//
// Depth is capped at one: creating a child under a Space that itself has a
// parent is rejected, so team hierarchies cannot nest unboundedly. Lift this
// deliberately if sub-teams ever become a product need.
func CreateChildSpace(
	ctx facade.ContextWithUser,
	request dto4spaceus.CreateChildSpaceRequest,
) (
	response dto4spaceus.CreateChildSpaceResponse,
	err error,
) {
	if err = request.Validate(); err != nil {
		return response, err
	}

	parent, err := GetSpace(ctx, request.SpaceID) // also verifies membership
	if err != nil {
		return response, err
	}
	if err = checkChildSpaceParent(parent, ctx.User().GetUserID()); err != nil {
		return response, err
	}

	created, err := CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     request.Title,
		RequestID: request.RequestID,
	})
	if err != nil {
		return response, fmt.Errorf("failed to create child space: %w", err)
	}
	childID := created.Space.ID
	if childID == request.SpaceID {
		// A replayed request ID that resolves to the parent itself must never
		// make a space its own parent.
		return response, validation.NewErrBadRequestFieldValue("requestID",
			"resolves to the parent space itself")
	}

	parentID := string(request.SpaceID)
	err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, childID,
		func(txCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			// The parent is re-read with the child, in this transaction: the
			// check above ran before CreateSpace, and the parent may have
			// changed since (its modules, its own parent, its members).
			parent := dbo4spaceus.NewSpaceEntry(request.SpaceID)
			if err := params.GetRecords(txCtx, tx, parent.Record); err != nil {
				return fmt.Errorf("failed to load the child and parent spaces: %w", err)
			}
			if err := checkChildSpaceParent(parent, txCtx.User().GetUserID()); err != nil {
				return err
			}
			parentModules := parent.Data.Modules
			space := params.Space
			response.Space = dto4spaceus.ChildSpaceBrief{
				ID:    childID,
				Title: space.Data.Title,
				Type:  space.Data.Type,
			}

			if space.Data.ParentSpaceID == parentID {
				// Already linked by an earlier attempt: the parent, the
				// inherited modules and the briefs were written together then,
				// so a replay changes nothing.
				return nil
			}
			if space.Data.ParentSpaceID != "" {
				// An idempotent replay resolved to a space that belongs to a
				// DIFFERENT parent — never silently re-parent it.
				return validation.NewErrBadRequestFieldValue("requestID",
					"resolves to a space under a different parent")
			}
			// The parent's managers may archive the child, so linking hands
			// them authority over it. A replay can resolve to a space whose
			// creator no longer manages it: they may not give it away.
			_, actor, err := dal4spaceus.ReadSpaceManagerInSession(txCtx, tx, childID, txCtx.User().GetUserID())
			if err != nil {
				return err
			}
			space.Data.ParentSpaceID = parentID
			params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("parentSpaceID", parentID))
			space.Record.MarkAsChanged()

			modulesChanged := false
			for _, moduleID := range parentModules {
				if !slices.Contains(space.Data.Modules, moduleID) {
					space.Data.Modules = append(space.Data.Modules, moduleID)
					modulesChanged = true
				}
			}
			if modulesChanged {
				// One write of the field: Firestore rejects an update that
				// names the same field path twice.
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("modules", space.Data.Modules))
				space.Record.MarkAsChanged()
			}

			briefUpdates, err := syncMemberBriefsReusing(txCtx, tx, childID, space.Data, params.Started, actor)
			if err != nil {
				return err
			}
			params.RecordUpdates = append(params.RecordUpdates, briefUpdates...)
			return nil
		})
	if err != nil {
		return dto4spaceus.CreateChildSpaceResponse{}, fmt.Errorf("child space %s was created but could not be linked to parent %s: %w",
			childID, parentID, err)
	}
	return response, nil
}

// checkChildSpaceParent reports why a child space cannot be created under
// parent by userID: the parent is gone, the caller is not its member, it is not
// active (see checkSpaceStatusTransition), or it is itself a child (depth is
// capped at one).
func checkChildSpaceParent(parent dbo4spaceus.SpaceEntry, userID string) error {
	if !parent.Record.Exists() {
		return fmt.Errorf("%w: parent space %s does not exist", facade.ErrUnauthorized, parent.ID)
	}
	if !slices.Contains(parent.Data.UserIDs, userID) {
		return fmt.Errorf("%w: you are not a member of parent space %s", facade.ErrUnauthorized, parent.ID)
	}
	if parent.Data.Status != dbmodels.StatusActive {
		return validation.NewErrBadRequestFieldValue("spaceID",
			"cannot create a child space under a space that is not active")
	}
	if parent.Data.ParentSpaceID != "" {
		return validation.NewErrBadRequestFieldValue("spaceID",
			"cannot create a child space under a space that is itself a child")
	}
	return nil
}
