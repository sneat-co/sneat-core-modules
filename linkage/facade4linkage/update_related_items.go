package facade4linkage

import (
	"context"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

func UpdateRelatedItemsWithLatestRelationships(
	ctx facade.ContextWithUser,
	request dto4linkage.UpdateItemRequest,
	itemData dbo4linkage.WithRelatedAndIDs,
) (err error) {
	// A post-commit repair cannot borrow the authorization of the original
	// transaction. Protected graphs are already staged atomically by the batch
	// planner and must never reach this separate legacy repair transaction.
	if protectedRelationshipRef(request.ItemRef) {
		return fmt.Errorf("%w: protected relationship follow-up is unavailable", facade.ErrUnauthorized)
	}
	for _, command := range request.Related {
		if protectedRelationshipRef(command.ItemRef) {
			return fmt.Errorf("%w: protected relationship follow-up is unavailable", facade.ErrUnauthorized)
		}
	}
	var updateErrors []error
	for i, related := range request.Related {
		err = updateItemWithLatestRelationshipsFromRelatedItem(ctx, request.SpaceID, related.ItemRef, request.ItemRef, itemData.Related)
		if err != nil {
			updateErrors = append(updateErrors, fmt.Errorf("failed to update related item (%d=%s): %w", i, related.ItemRef.ID(), err))
		}
	}
	if len(updateErrors) > 0 {
		return fmt.Errorf("failed to update %d related items: %w", len(updateErrors), errors.Join(updateErrors...))
	}
	return nil
}

func updateItemWithLatestRelationshipsFromRelatedItem(
	ctx facade.ContextWithUser,
	spaceID coretypes.SpaceID,
	itemRef dbo4linkage.ItemRef,
	relatedItemRef dbo4linkage.ItemRef,
	relatedByModuleOfRelatedItem dbo4linkage.RelatedModules,
) (err error) {
	if protectedRelationshipRef(itemRef) || protectedRelationshipRef(relatedItemRef) {
		return fmt.Errorf("%w: protected relationship follow-up is unavailable", facade.ErrUnauthorized)
	}
	itemRelationshipInRelatedItem := dbo4linkage.GetRelatedItemByRef(relatedByModuleOfRelatedItem, itemRef, false)
	if itemRelationshipInRelatedItem == nil || len(itemRelationshipInRelatedItem.RolesToItem) == 0 {
		return nil
	}

	// specscore: decisions/0002-reserved-extension-space-ids
	// Fail closed: a cross-space ("@otherSpace") ref is rejected outright; a
	// spaceless (/ext/) ref is allowed through here but its write is authorized
	// per-record against the loaded record's ACL below.
	// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
	spaceless, err := classifyRelatedItemRef(spaceID, itemRef)
	if err != nil {
		return err
	}
	userID := ctx.User().GetUserID()

	var db dal.DB
	if db, err = facade.GetSneatDB(ctx); err != nil {
		return err
	}

	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if spaceID != "" {
			spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
			if err = tx.Get(ctx, spaceEntry.Record); err != nil {
				return fmt.Errorf("failed to read space %s for reciprocal relationship update: %w", spaceID, err)
			}
			if spaceEntry.Data != nil && spaceEntry.Data.InviteGate != "" {
				if err = contract4spaceus.CheckGatedWrite(ctx, tx, contract4spaceus.GatedWriteParams{
					SpaceID:      spaceID,
					Gate:         spaceEntry.Data.InviteGate,
					Action:       contract4spaceus.WriteActionUpdateRelated,
					ActorUserID:  userID,
					TargetUserID: userID,
					Payload:      itemRef,
				}); err != nil {
					return err
				}
			}
		}

		if itemRef.SubPath != "" {
			resolver, resolveErr := relatedSubPathResolverFromContext(ctx)
			if resolveErr != nil {
				return resolveErr
			}
			roles := make([]string, 0, len(itemRelationshipInRelatedItem.RolesToItem))
			for roleID := range itemRelationshipInRelatedItem.RolesToItem {
				roles = append(roles, roleID)
			}
			updates, planErr := resolver.PlanRelatedSubPathUpdate(ctx, tx, RelatedSubPathUpdateRequest{
				ActorUserID: userID, SpaceID: spaceID, ObjectRef: relatedItemRef, RelatedItemRef: itemRef,
				ReciprocalCommand: dbo4linkage.RelationshipItemRolesCommand{ItemRef: relatedItemRef, Add: &dbo4linkage.RolesCommand{RolesOfItem: roles}},
			})
			if planErr != nil {
				return planErr
			}
			for _, planned := range updates {
				if len(planned.Updates) > 0 {
					if err := tx.Update(ctx, planned.Record.Key(), planned.Updates); err != nil {
						return err
					}
				}
			}
			return nil
		}

		key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, itemRef)
		// The record id must match the document id used to build the key (the
		// bare itemID with any "@{spaceID}" suffix stripped).
		item := record.NewDataWithID(itemRef.DocID(), key, dbo4linkage.NewWithRelatedAndIDsAndUserID())
		if err = tx.Get(ctx, item.Record); err != nil {
			return err
		}
		// specscore: decisions/0002-reserved-extension-space-ids
		// A spaceless /ext/ record is authorized per-record against its own ACL.
		if spaceless {
			if err = authorizeSpacelessRelatedWrite(userID, item.Data.ACL); err != nil {
				return err
			}
		}
		// GetRelatedItemByRef takes item.Data.Related by value: when it is nil,
		// a newly created entry would live only in an orphaned local map copy
		// and never persist back onto item.Data.Related. Pre-initialise it here
		// so the created RelatedItem is actually reachable from the record.
		if item.Data.Related == nil {
			item.Data.Related = make(dbo4linkage.RelatedModules, 1)
		}
		relatedItem := dbo4linkage.GetRelatedItemByRef(item.Data.Related, relatedItemRef, true)
		// A freshly created RelatedItem has a nil RolesOfItem map; guard it
		// before writing into it to avoid "assignment to entry in nil map".
		if relatedItem.RolesOfItem == nil {
			relatedItem.RolesOfItem = make(dbo4linkage.RelationshipRoles, len(itemRelationshipInRelatedItem.RolesToItem))
		}

		// We do not override existing roles in related item, so we do not lose a role in case of race condition
		for roleID, role := range itemRelationshipInRelatedItem.RolesToItem {
			relatedItem.RolesOfItem[roleID] = role
		}
		//if item.Data.UserID != "" {
		//	users := make(map[string]dbo4userus.UserEntry)
		//	if err = updateUserWithRelatedTx(ctx, tx, item.Data.UserID, spaceID, users, itemRef, *relatedItem); err != nil {
		//		return err
		//	}
		//
		//}
		return nil
	})
}
