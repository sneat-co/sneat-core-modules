package facade4linkage

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/dalgo/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// TestCreateSpaceFriendshipTx is a spike test that writes one `friend` edge
// between two test family Spaces and asserts the edge is readable from both
// sides. It exercises the same dbo4linkage.AddRelationshipAndID() write path
// that UpdateRelatedAndIDsOfSpaceItem() drives for space items.
func TestCreateSpaceFriendshipTx(t *testing.T) {
	const (
		userID             = "user1"
		spaceX             = coretypes.SpaceID("familyx")
		spaceY             = coretypes.SpaceID("familyy")
		spaceXLinkageDocID = "spaces/familyx/ext/linkage"
		spaceYLinkageDocID = "spaces/familyy/ext/linkage"
	)
	now := time.Now()
	ctx := context.Background()

	t.Run("writes_friend_edge_visible_from_both_sides", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

		// Neither space has a linkage record yet => both are inserted.
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, r dal.Record) error {
				r.SetError(dal.ErrRecordNotFound)
				return dal.ErrRecordNotFound
			}).Times(2)

		inserted := make(map[string]*dbo4linkage.WithRelatedAndIDs, 2)
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, r dal.Record, _ ...dal.InsertOption) error {
				inserted[r.Key().String()] = r.Data().(*dbo4linkage.WithRelatedAndIDs)
				return nil
			}).Times(2)

		if err := CreateSpaceFriendshipTx(ctx, tx, now, userID, spaceX, spaceY, dbo4linkage.RelationshipRoleFriend); err != nil {
			t.Fatalf("CreateSpaceFriendshipTx() unexpected error: %v", err)
		}

		assertFriendEdge := func(fromDocID string, toSpaceID coretypes.SpaceID) {
			data := inserted[fromDocID]
			if data == nil {
				t.Fatalf("expected a linkage record to be written at %s, got records for: %v", fromDocID, keysOf(inserted))
			}
			relatedItem := dbo4linkage.GetRelatedItemByRef(data.Related, dbo4linkage.ItemRef{
				ExtID:      const4spaceus.ExtensionID,
				Collection: dbo4spaceus.SpacesCollection,
				ItemID:     string(toSpaceID) + dbo4linkage.SpaceItemIDSeparator + string(toSpaceID),
			}, false)
			if relatedItem == nil {
				t.Fatalf("%s: expected a related item for space %s", fromDocID, toSpaceID)
			}
			// `friend` is a symmetric role (its own opposite), so both directions must be set.
			assert.NotNil(t, relatedItem.RolesOfItem[dbo4linkage.RelationshipRoleFriend], "%s: rolesOfItem[friend]", fromDocID)
			assert.NotNil(t, relatedItem.RolesToItem[dbo4linkage.RelationshipRoleFriend], "%s: rolesToItem[friend]", fromDocID)
			// The edge must be indexed for search.
			assert.Contains(t, data.RelatedIDs, "m=spaceus&c=spaces&s="+string(toSpaceID)+"&i="+string(toSpaceID), "%s: relatedIDs", fromDocID)
			assert.NoError(t, data.Validate(), "%s: written record must be valid", fromDocID)
		}
		assertFriendEdge(spaceXLinkageDocID, spaceY) // edge visible from Space X
		assertFriendEdge(spaceYLinkageDocID, spaceX) // edge visible from Space Y
	})

	t.Run("updates_existing_linkage_records", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, r dal.Record) error {
				r.SetError(nil) // record exists
				return nil
			}).Times(2)
		updatedKeys := make(map[string]bool, 2)
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, key *dal.Key, _ []update.Update, _ ...dal.Precondition) error {
				updatedKeys[key.String()] = true
				return nil
			}).Times(2)

		if err := CreateSpaceFriendshipTx(ctx, tx, now, userID, spaceX, spaceY, dbo4linkage.RelationshipRoleNeighbour); err != nil {
			t.Fatalf("CreateSpaceFriendshipTx() unexpected error: %v", err)
		}
		assert.True(t, updatedKeys[spaceXLinkageDocID], "expected update of %s", spaceXLinkageDocID)
		assert.True(t, updatedKeys[spaceYLinkageDocID], "expected update of %s", spaceYLinkageDocID)
	})

	t.Run("invalid_args", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(mockCtrl) // no calls expected
		for name, args := range map[string]struct {
			space1, space2 coretypes.SpaceID
			role           dbo4linkage.RelationshipRoleID
		}{
			"empty_space1":       {"", spaceY, dbo4linkage.RelationshipRoleFriend},
			"empty_space2":       {spaceX, "", dbo4linkage.RelationshipRoleFriend},
			"same_space":         {spaceX, spaceX, dbo4linkage.RelationshipRoleFriend},
			"empty_role":         {spaceX, spaceY, ""},
			"non_symmetric_role": {spaceX, spaceY, dbo4linkage.RelationshipRoleParent},
		} {
			t.Run(name, func(t *testing.T) {
				if err := CreateSpaceFriendshipTx(ctx, tx, now, userID, args.space1, args.space2, args.role); err == nil {
					t.Error("CreateSpaceFriendshipTx() expected an error")
				}
			})
		}
	})
}

func keysOf[V any](m map[string]V) (keys []string) {
	for k := range m {
		keys = append(keys, k)
	}
	return
}
