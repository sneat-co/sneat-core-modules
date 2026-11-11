package facade4linkage

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// TestUpdateItemWithLatestRelationshipsFromRelatedItem_FirstTimeSync_NilRelated
// is a regression test for a panic found by code review:
// updateItemWithLatestRelationshipsFromRelatedItem's itemRef parameter names
// the OTHER item's record -- the one this call fetches, mutates and persists
// -- while its relatedItemRef parameter is the key under which that record's
// own Related map stores the reciprocal RelatedItem (pointing back at the
// item that is driving this sync). When recordItemRef's record has never been
// synced before, its Related map is nil: GetRelatedItemByRef took that nil
// map by value, so the newly created *RelatedItem lived only in an orphaned
// local map copy never wired back onto item.Data.Related, AND the freshly
// created *RelatedItem itself had a nil RolesOfItem map. Writing
// relatedItem.RolesOfItem[roleID] = role therefore panicked with "assignment
// to entry in nil map" on a brand-new related item.
func TestUpdateItemWithLatestRelationshipsFromRelatedItem_FirstTimeSync_NilRelated(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("space_first_sync")
		userID  = "user_1"
	)
	// recordItemRef is the item whose record updateItemWithLatestRelationshipsFromRelatedItem
	// fetches, mutates and (should) persist -- passed as its "itemRef" parameter.
	recordItemRef := dbo4linkage.ItemRef{ExtID: "module1", Collection: "items", ItemID: "related_item_1"}
	// sourceItemRef is the item driving the sync -- passed as its "relatedItemRef"
	// parameter, and used as the key under which recordItemRef's Related map
	// stores the reciprocal RelatedItem.
	sourceItemRef := dbo4linkage.ItemRef{ExtID: "module1", Collection: "items", ItemID: "item_1"}

	ctx0, db := sneatcoretesting.SetupMemoryDB(t)
	ctx := facade.NewContextWithUserID(ctx0, userID)

	// Seed space authority
	seedLinkageSpace(t, db, string(spaceID), "First Sync Space", []string{userID})

	// Seed recordItemRef's record with a nil Related map so the code under
	// test exercises the first-time-sync path.
	key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, recordItemRef)
	seed := record.NewDataWithID(recordItemRef.DocID(), key, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	})
	require.Nil(t, seed.Data.Related)
	require.NoError(t, db.RunReadwriteTransaction(ctx0, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, seed.Record)
	}))

	// sourceItemRef's own Related map already records a role pointing at
	// recordItemRef (RolesToItem) -- this is what drives the reciprocal sync.
	relatedByModuleOfSourceItem := dbo4linkage.RelatedModules{
		string(recordItemRef.ExtID): {
			recordItemRef.Collection: {
				recordItemRef.ItemID: {
					RolesToItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleSpouse: &dbo4linkage.RelationshipRole{},
					},
				},
			},
		},
	}

	require.NotPanics(t, func() {
		err := updateItemWithLatestRelationshipsFromRelatedItem(ctx, spaceID, recordItemRef, sourceItemRef, relatedByModuleOfSourceItem)
		require.NoError(t, err)
	})

	// NOTE on scope: this test intentionally stops at "no panic, no error".
	// The non-subpath branch under test never calls tx.Update/tx.Set, so the
	// merged role never reaches storage regardless of this fix -- that is a
	// separate, pre-existing defect (predates this PR: git diff
	// origin/main...HEAD only adds the itemRef.SubPath!="" branch above this
	// one) reported alongside this fix rather than silently patched here.
	// Confirmed here for the record: reloading recordItemRef from db after the
	// call above still shows a nil Related map.
	reread := record.NewDataWithID(recordItemRef.DocID(), key, new(dbo4linkage.WithRelatedAndIDsAndUserID))
	require.NoError(t, db.Get(ctx0, reread.Record))
	require.Nil(t, reread.Data.Related, "documents the separate pre-existing no-op-persistence defect; see review comment")
}
