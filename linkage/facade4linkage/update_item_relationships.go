package facade4linkage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// errNotSpaceMember matches the answer dal4spaceus gives a non-member, so a
// system Space cannot be told apart from any other Space by its refusal.
var errNotSpaceMember = fmt.Errorf("%w: user is not a member of the space", facade.ErrUnauthorized)

func UpdateItemRelationships(ctx facade.ContextWithUser, request dto4linkage.UpdateItemRequest) (item record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID], err error) {
	// This source loader is Space-bound; unlike reciprocal targets it cannot
	// resolve an explicit spaceless source. Never report a different namespace
	// to the policy than the source key actually loaded/written.
	if strings.HasSuffix(request.ItemID, dbo4linkage.SpaceItemIDSeparator) {
		return item, fmt.Errorf("%w: spaceless relationship source is unavailable", facade.ErrUnauthorized)
	}
	// Validate here too, not only in the HTTP handler: a missing or malformed
	// spaceID must be a validation error, not a NewSpaceKey panic inside the
	// transaction.
	if err = request.Validate(); err != nil {
		return item, err
	}
	if request.ItemRef, err = normalizeRelationshipRef(request.SpaceID, request.ItemRef); err != nil {
		return item, err
	}
	// The callback may run more than once (transaction retries). Keep each
	// attempt's record local and hand it out only when the transaction
	// succeeded, so a refused retry never returns an earlier attempt's data.
	var txItem record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID]
	if err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, request.SpaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) (err error) {
			// Membership first, before any record of the Space is read: a
			// non-member must get one answer whether the record exists or not.
			if err = params.AuthorizeSpaceAccess(ctx, tx); err != nil {
				return err
			}
			// AuthorizeSpaceAccess admits any signed-in user to a system Space,
			// leaving per-record checks to the owning extension. This generic
			// route has no owning extension, so it requires real membership
			// for every Space type, with the same answer as above.
			if !slices.Contains(params.Space.Data.UserIDs, params.UserID()) {
				return errNotSpaceMember
			}
			txItem, err = txUpdateItemRelationships(ctx, tx, params, request)
			return err
		},
	); err != nil {
		return item, err
	}
	item = txItem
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
