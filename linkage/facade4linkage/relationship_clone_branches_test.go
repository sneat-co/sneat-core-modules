package facade4linkage

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCloneRelationshipValueReturnsMarshalErrorAndZeroValue(t *testing.T) {
	cloned, err := cloneRelationshipValue(func() {})
	require.Error(t, err)
	require.Nil(t, cloned)

	copied, err := cloneRelationshipValue(map[string][]string{"a": {"b"}})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"a": {"b"}}, copied)
}

func TestAuthorizeRelationshipBatchRefusesAnUncloneableBatchBeforeAnyPolicyRuns(t *testing.T) {
	called := 0
	policy := relationshipPolicyFunc(func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		called++
		return nil
	})
	// encoding/json refuses a time whose year is outside [0, 9999].
	batch := contract4linkage.RelationshipMutationBatch{ActorUserID: "actor", ObservedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
	err := sneatcoretesting.NewMemoryDB().RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return authorizeRelationshipBatch(ctx, tx, []contract4linkage.RelationshipMutationPolicy{policy}, batch)
	})
	require.ErrorContains(t, err, "year outside of range")
	require.Zero(t, called, "no policy sees a batch that could not be detached")
}

func TestUpdateRelatedFieldsRefusesASourceGraphThatCannotBeDetached(t *testing.T) {
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})
	cyclic := &dbo4linkage.RelatedItem{}
	cyclic.SubPaths = map[string]*dbo4linkage.RelatedItem{"/loop": cyclic}
	callbacks := 0
	var updates interface{}
	err := db.RunReadwriteTransaction(facade.NewContextWithUserID(context.Background(), "actor"), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		item := dbo4linkage.NewWithRelatedAndIDsAndUserID()
		item.RelatedIDs = []string{dbo4linkage.NoRelatedID}
		item.Related = dbo4linkage.RelatedModules{"branch709": {"items": {"loop": cyclic}}}
		var err error
		updates, err = UpdateRelatedFields(ctx, tx, time.Now().UTC(), "actor", "space1", branchRef("source"),
			dto4linkage.UpdateRelatedFieldRequest{Related: branchLink(branchRef("target"))}, item, func([]update.Update) { callbacks++ })
		return err
	})
	require.ErrorContains(t, err, `invalid nested relationship at "/loop"`)
	require.Nil(t, updates)
	require.Zero(t, callbacks)
}

func TestUpdateRelatedFieldsRefusesACommandThatLosesItsRolesWhenDetached(t *testing.T) {
	// An empty but non-nil role list passes request validation, yet is dropped
	// (omitempty) when the command is detached, leaving a command with no roles.
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})
	command := dbo4linkage.RelationshipItemRolesCommand{ItemRef: branchRef("target"), Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{}}}
	result := runBranch(facade.NewContextWithUserID(context.Background(), "actor"), db, "space1", branchRef("source"), []dbo4linkage.RelationshipItemRolesCommand{command})
	requireAborted(t, result)
	require.ErrorContains(t, result.err, "rolesOfItem|rolesToItem")
}

func TestUpdateRelatedFieldsRefusesAnEmbeddedCommandThatLosesItsRolesWhenDetached(t *testing.T) {
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{})
	embedded := branchRef("target")
	embedded.SubPath = "/items/@id=one"
	command := dbo4linkage.RelationshipItemRolesCommand{ItemRef: embedded, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{}}}
	result := runBranch(facade.NewContextWithUserID(context.Background(), "actor"), db, "space1", branchRef("source"), []dbo4linkage.RelationshipItemRolesCommand{command})
	requireAborted(t, result)
	require.ErrorContains(t, result.err, "rolesOfItem|rolesToItem")
}

func TestUpdateRelatedItemsWithLatestRelationshipsRefusesAProtectedSourceItem(t *testing.T) {
	protected := coretypes.ModuleCollectionRef{ModuleID: "cover100s", Collection: "items"}
	require.NoError(t, RegisterProtectedRelationshipCollection(protected))
	request := dto4linkage.UpdateItemRequest{ItemRef: dbo4linkage.ItemRef{ExtID: protected.ModuleID, Collection: protected.Collection, ItemID: "p1"}}
	request.SpaceID = "space1"
	request.Related = []dbo4linkage.RelationshipItemRolesCommand{
		linkContact(dbo4linkage.ItemRef{ExtID: "cover100a", Collection: "items", ItemID: "o2"}, "reader"),
	}
	err := UpdateRelatedItemsWithLatestRelationships(facade.NewContextWithUserID(context.Background(), "actor"), request, dbo4linkage.WithRelatedAndIDs{})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.ErrorContains(t, err, "protected relationship follow-up is unavailable")
}

func TestUpdateRelatedItemsWithLatestRelationshipsRefusesAProtectedRelatedCommand(t *testing.T) {
	protected := coretypes.ModuleCollectionRef{ModuleID: "cover100p", Collection: "items"}
	require.NoError(t, RegisterProtectedRelationshipCollection(protected))
	request := dto4linkage.UpdateItemRequest{ItemRef: dbo4linkage.ItemRef{ExtID: "cover100a", Collection: "items", ItemID: "o1"}}
	request.SpaceID = "space1"
	request.Related = []dbo4linkage.RelationshipItemRolesCommand{
		linkContact(dbo4linkage.ItemRef{ExtID: "cover100a", Collection: "items", ItemID: "o2"}, "reader"),
		linkContact(dbo4linkage.ItemRef{ExtID: protected.ModuleID, Collection: protected.Collection, ItemID: "p1"}, "reader"),
	}
	err := UpdateRelatedItemsWithLatestRelationships(facade.NewContextWithUserID(context.Background(), "actor"), request, dbo4linkage.WithRelatedAndIDs{})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.ErrorContains(t, err, "protected relationship follow-up is unavailable")
}

func TestCloneRelationshipCommandsIsDeepAndKeepsNilAndEmpty(t *testing.T) {
	require.Nil(t, cloneRelationshipCommands(nil))
	empty := cloneRelationshipCommands([]dbo4linkage.RelationshipItemRolesCommand{})
	require.NotNil(t, empty)
	require.Empty(t, empty)

	original := []dbo4linkage.RelationshipItemRolesCommand{{
		ItemRef: dbo4linkage.NewItemRefSameSpace("contactus", "contacts", "c1"),
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []string{"a"}},
	}}
	cloned := cloneRelationshipCommands(original)
	require.Equal(t, original, cloned)
	cloned[0].ItemRef.ItemID = "changed"
	cloned[0].Add.RolesOfItem[0] = "changed"
	cloned[0] = dbo4linkage.RelationshipItemRolesCommand{}
	require.Equal(t, "c1", original[0].ItemRef.ItemID)
	require.Equal(t, []string{"a"}, original[0].Add.RolesOfItem)
}

func TestRequireNoNestedSubPathsAcceptsOneLevelAndNilEntries(t *testing.T) {
	require.NoError(t, requireNoNestedSubPaths(nil))
	require.NoError(t, requireNoNestedSubPaths(dbo4linkage.RelatedModules{"m": {"c": {
		"nilitem": nil,
		"ok":      {SubPaths: map[string]*dbo4linkage.RelatedItem{"/a": {}, "/nil": nil}},
	}}}))
}
