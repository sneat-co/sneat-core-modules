package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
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
	resolvedParent, err := contract4spaceus.ResolveIntendedParentSpaceID(ctx, string(request.SpaceID))
	if err != nil {
		return response, err
	}

	initialOwner, hadInitialOwner := contract4spaceus.GateOwnerFromContext(ctx)
	intendedChildGate := ""
	if hadInitialOwner {
		intendedChildGate = initialOwner.Gate()
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return response, err
	}

	var parent dbo4spaceus.SpaceEntry
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		parent = dbo4spaceus.NewSpaceEntry(request.SpaceID)
		if err := tx.Get(txCtx, parent.Record); err != nil {
			return err
		}
		if !parent.Record.Exists() {
			return dal.NewErrNotFoundByKey(parent.Record.Key(), errors.New("parent space not found"))
		}
		user := ctx.User()
		var userID string
		if user != nil {
			userID = user.GetUserID()
		}
		var found bool
		for _, uid := range parent.Data.UserIDs {
			if uid == userID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: you do not belong to the SpaceIDs", facade.ErrUnauthorized)
		}
		if parent.Data.ParentSpaceID != "" {
			return validation.NewErrBadRequestFieldValue("spaceID",
				"cannot create a child space under a space that is itself a child")
		}
		if parent.Data.InviteGate != "" {
			if err := checkChildCreationPolicy(txCtx, tx, GatedWriteParams{
				SpaceID:      request.SpaceID,
				Gate:         parent.Data.InviteGate,
				Action:       WriteActionCreateChildSpace,
				ActorUserID:  ctx.User().GetUserID(),
				TargetUserID: ctx.User().GetUserID(),
				Payload:      request,
			}, intendedChildGate); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return response, err
	}

	parentID := resolvedParent
	ctxWithParent := facade.NewContextWithUser(WithIntendedParentSpaceID(ctx, parentID), ctx.User())

	created, err := CreateSpace(ctxWithParent, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     request.Title,
		RequestID: request.RequestID,
	})
	if err != nil {
		return response, fmt.Errorf("failed to create child space: %w", err)
	}
	childID := created.Space.ID

	err = dal4spaceus.RunSpaceWorkerWithUserContext(ctxWithParent, childID,
		func(txCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			if err := params.GetRecords(txCtx, tx); err != nil {
				return fmt.Errorf("failed to load the child space just created: %w", err)
			}
			space := params.Space

			// Recheck parent policy in Phase 2 with live tx
			parentEntry := dbo4spaceus.NewSpaceEntry(request.SpaceID)
			if pErr := tx.Get(txCtx, parentEntry.Record); pErr != nil {
				return fmt.Errorf("failed to reload parent space %s: %w", parentID, pErr)
			}
			if !parentEntry.Record.Exists() {
				return dal.NewErrNotFoundByKey(parentEntry.Record.Key(), errors.New("parent space not found"))
			}
			if parentEntry.Data.ParentSpaceID != "" {
				return validation.NewErrBadRequestFieldValue("spaceID",
					"cannot create a child space under a space that is itself a child")
			}
			txUserID := txCtx.User().GetUserID()
			if !parentEntry.Data.HasUserID(txUserID) {
				return fmt.Errorf("%w: you do not belong to the SpaceIDs", facade.ErrUnauthorized)
			}
			// For a reserved creator, ensure current owning principal proof is included at each effect boundary
			currentGate, authErr := creationAuthorityGateForChild(txCtx, tx, txUserID, parentID)
			if authErr != nil {
				return authErr
			}
			if currentGate != space.Data.InviteGate {
				return contract4spaceus.ErrMismatchedGate
			}

			// Persisted child/receipt identity remains authoritative if a later
			// callback loses or substitutes its original creation owner.
			var receipt SystemChildReceipt
			receiptRec := dalrecord.NewRecordWithData(SystemChildReceiptKey(childID), &receipt)
			rErr := tx.Get(txCtx, receiptRec)
			currentOwner, hasCurrentOwner := contract4spaceus.GateOwnerFromContext(txCtx)
			if rErr != nil {
				if !dalrecord.IsNotFound(rErr) {
					return fmt.Errorf("failed to get system child receipt: %w", rErr)
				}
				if hadInitialOwner || (hasCurrentOwner && currentOwner.IsSystemCreator()) {
					return fmt.Errorf("missing required system child receipt for space %s", childID)
				}
			} else {
				if !hasCurrentOwner || (hadInitialOwner && currentOwner.IsSystemCreator() != initialOwner.IsSystemCreator()) {
					return contract4spaceus.ErrGateOwnerRequired
				}
				if _, err := ValidateSystemChildReceiptReplay(txCtx, tx, space, currentGate, currentOwner.Module(), txUserID, currentOwner.OperationID(), request.RequestID); err != nil {
					return err
				}
			}

			gateToCheck := parentEntry.Data.InviteGate
			if gateToCheck == "" {
				gateToCheck = space.Data.InviteGate
			}
			if gateToCheck != "" {
				if err := checkChildCreationPolicy(txCtx, tx, GatedWriteParams{
					SpaceID:      request.SpaceID,
					Gate:         gateToCheck,
					Action:       WriteActionCreateChildSpace,
					ActorUserID:  txUserID,
					TargetUserID: txUserID,
					Payload:      request,
				}, space.Data.InviteGate); err != nil {
					return err
				}
			}

			if space.Data.ParentSpaceID != parentID {
				if space.Data.ParentSpaceID != "" {
					// An idempotent replay resolved to a space that belongs to a
					// DIFFERENT parent — never silently re-parent it.
					return validation.NewErrBadRequestFieldValue("requestID",
						"resolves to a space under a different parent")
				}
				space.Data.ParentSpaceID = parentID
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("parentSpaceID", parentID))
				space.Record.MarkAsChanged()
			}

			// Inherit modules from CURRENT parent state in tx
			moduleCount := len(space.Data.Modules)
			for _, moduleID := range parentEntry.Data.Modules {
				if !slices.Contains(space.Data.Modules, moduleID) {
					space.Data.Modules = append(space.Data.Modules, moduleID)
				}
			}
			if len(space.Data.Modules) != moduleCount {
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("modules", space.Data.Modules))
				space.Record.MarkAsChanged()
			}

			response.Space = dto4spaceus.ChildSpaceBrief{
				ID:    childID,
				Title: space.Data.Title,
				Type:  space.Data.Type,
			}
			return nil
		})
	if err != nil {
		return response, fmt.Errorf("child space %s was created but could not be linked to parent %s: %w",
			childID, parentID, err)
	}
	return response, nil
}
