package facade4linkage

import (
	"context"
	"fmt"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func UpdateItemRelationships(ctx facade.ContextWithUser, request dto4linkage.UpdateItemRequest) (item record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID], err error) {
	// This source loader is Space-bound; unlike reciprocal targets it cannot
	// resolve an explicit spaceless source. Never report a different namespace
	// to the policy than the source key actually loaded/written.
	if strings.HasSuffix(request.ItemID, dbo4linkage.SpaceItemIDSeparator) {
		return item, fmt.Errorf("%w: spaceless relationship source is unavailable", facade.ErrUnauthorized)
	}
	if request.ItemRef, err = normalizeRelationshipRef(request.SpaceID, request.ItemRef); err != nil {
		return item, err
	}
	if err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, request.SpaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) (err error) {
			if request.SpaceID != "" {
				spaceEntry := dbo4spaceus.NewSpaceEntry(request.SpaceID)
				if err = tx.Get(ctx, spaceEntry.Record); err != nil {
					return fmt.Errorf("failed to load owning space %s: %w", request.SpaceID, err)
				}
				params.Space = spaceEntry
				if spaceEntry.Data != nil && spaceEntry.Data.InviteGate != "" {
					userID := ""
					if ctx.User() != nil {
						userID = ctx.User().GetUserID()
					}
					if err = contract4spaceus.CheckGatedWrite(ctx, tx, contract4spaceus.GatedWriteParams{
						SpaceID:      request.SpaceID,
						Gate:         spaceEntry.Data.InviteGate,
						Action:       contract4spaceus.WriteActionUpdateRelated,
						ActorUserID:  userID,
						TargetUserID: userID,
						Payload:      request,
					}); err != nil {
						return err
					}
				}
			}
			item, err = txUpdateItemRelationships(ctx, tx, params, request)
			return err
		},
	); err != nil {
		return item, err
	}
	// Protected endpoints have complete reciprocal updates in the original
	// transaction. Never run a separate, unguarded legacy follow-up for them.
	protected := protectedRelationshipRef(request.ItemRef)
	for _, command := range request.Related {
		protected = protected || protectedRelationshipRef(command.ItemRef)
	}
	if !protected {
		if err = UpdateRelatedItemsWithLatestRelationships(ctx, request, *item.Data.WithRelatedAndIDs); err != nil {
			return item, err
		}
	}
	return item, err
}

func txUpdateItemRelationships(
	ctx context.Context, tx dal.ReadwriteTransaction,
	params *dal4spaceus.SpaceWorkerParams,
	request dto4linkage.UpdateItemRequest,
) (item record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID], err error) {
	key := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, request.ExtID, request.Collection, request.ItemID)
	item = record.NewDataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID](request.ItemID, key, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	if err = tx.Get(ctx, item.Record); err != nil {
		return item, err
	}
	var itemUpdates []update.Update
	userID := params.UserID()
	params.RecordUpdates, err = UpdateRelatedFields(ctx, tx,
		params.Started,
		userID,
		request.SpaceID,
		request.ItemRef, request.UpdateRelatedFieldRequest, item.Data,
		func(updates []update.Update) {
			itemUpdates = append(itemUpdates, updates...)
		})
	if err != nil {
		return item, err
	}
	if len(itemUpdates) > 0 {
		if err = tx.Update(ctx, item.Key, itemUpdates); err != nil {
			return item, err
		}
	}
	return item, nil
}
