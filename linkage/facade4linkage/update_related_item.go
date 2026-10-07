package facade4linkage

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

func UpdateRelatedItemTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	objectRef dbo4linkage.ItemRef,
	command dbo4linkage.RelationshipItemRolesCommand,
) (
	recordsUpdates []record.Updates,
	err error,
) {
	// This low-level one-edge planner cannot prove a complete protected batch.
	// Protected callers must use UpdateRelatedFields, which preloads and guards
	// every cumulative source/reciprocal graph before exposing any updates.
	if protectedRelationshipRef(objectRef) || protectedRelationshipRef(command.ItemRef) {
		return nil, fmt.Errorf("%w: protected relationships require whole-batch admission", facade.ErrUnauthorized)
	}
	relatedItemRef := command.ItemRef
	if err = objectRef.Validate(); err != nil {
		return nil, fmt.Errorf("objectRef is invalid: %w", err)
	}
	if err = command.Validate(); err != nil {
		return nil, fmt.Errorf("relationship command is invalid: %w", err)
	}
	if objectRef == relatedItemRef {
		return nil, fmt.Errorf("objectRef and command.ItemRef are the same: %+v", objectRef)
	}

	// specscore: decisions/0002-reserved-extension-space-ids
	// Fail closed: this is the untrusted, user-facing reciprocal-update write
	// path. A cross-space ("@otherSpace") ref is rejected outright; a spaceless
	// (/ext/) ref is allowed through here but its write is authorized per-record
	// against the loaded record's ACL below.
	// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
	spaceless, err := classifyRelatedItemRef(spaceID, relatedItemRef)
	if err != nil {
		return nil, err
	}

	if relatedItemRef.SubPath != "" {
		if spaceless {
			return nil, fmt.Errorf("embedded related item must be bound to the authorized Space")
		}
		resolver, resolveErr := relatedSubPathResolverFromContext(ctx)
		if resolveErr != nil {
			return nil, resolveErr
		}
		reciprocal := reverseRelationshipCommand(objectRef, command)
		return resolver.PlanRelatedSubPathUpdate(ctx, tx, RelatedSubPathUpdateRequest{
			Now: now, ActorUserID: userID, SpaceID: spaceID,
			ObjectRef: objectRef, RelatedItemRef: relatedItemRef,
			ReciprocalCommand: reciprocal,
		})
	}

	// The record id must match the document id used to build the key (the bare
	// itemID with any "@{spaceID}" suffix stripped).
	relatedItemID := relatedItemRef.DocID()

	key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, relatedItemRef)
	dbo := new(dbo4linkage.WithRelatedAndIDsAndUserID)
	dbo.WithRelatedAndIDs = new(dbo4linkage.WithRelatedAndIDs)
	related := record.NewDataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID](relatedItemID, key, dbo)
	if err = tx.Get(ctx, related.Record); err != nil {
		return recordsUpdates, fmt.Errorf("failed to get related record: %w", err)
	}
	if err = related.Data.Validate(); err != nil {
		return recordsUpdates, fmt.Errorf("record is not valid after loading from DB: %w", err)
	}

	// specscore: decisions/0002-reserved-extension-space-ids
	// A spaceless /ext/ record is authorized per-record: the caller must hold an
	// edit grant in the loaded record's own ACL. Space-bound writes were already
	// gated by space membership upstream.
	if spaceless {
		if err = authorizeSpacelessRelatedWrite(userID, dbo.ACL); err != nil {
			return nil, err
		}
	}

	var result SetRelatedResult

	relatedItemCommand := reverseRelationshipCommand(objectRef, command)

	if result, err = SetRelated(now, userID, spaceID, dbo, relatedItemRef, relatedItemCommand); err != nil {
		return nil, fmt.Errorf("failed to update related item: %w", err)
	}
	if len(result.ItemUpdates) > 0 {
		recordsUpdates = append(recordsUpdates, record.Updates{
			Record:  related.Record,
			Updates: result.ItemUpdates,
		})
	}
	//if related.Data.UserID != "" {
	//	var userUpdates record.Updates
	//	// TODO: Document use case when this is needed and if it is really used
	//	if userUpdates, err = updateUserRelated(ctx, tx, related); err != nil {
	//		return recordsUpdates, fmt.Errorf("failed to update related in user record: %w", err)
	//	} else if len(userUpdates.Updates) > 0 {
	//		recordsUpdates = append(recordsUpdates, userUpdates)
	//	}
	//}
	return recordsUpdates, nil
}

func reverseRelationshipCommand(objectRef dbo4linkage.ItemRef, command dbo4linkage.RelationshipItemRolesCommand) dbo4linkage.RelationshipItemRolesCommand {
	reversed := dbo4linkage.RelationshipItemRolesCommand{ItemRef: objectRef}
	if command.Add != nil {
		reversed.Add = &dbo4linkage.RolesCommand{RolesOfItem: command.Add.RolesToItem, RolesToItem: command.Add.RolesOfItem}
	}
	if command.Remove != nil {
		reversed.Remove = &dbo4linkage.RolesCommand{RolesOfItem: command.Remove.RolesToItem, RolesToItem: command.Remove.RolesOfItem}
	}
	return reversed
}
