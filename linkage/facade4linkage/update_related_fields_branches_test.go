package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// Every UpdateRelatedFields failure must abort the whole batch: no source
// callback is published and no reciprocal updates are returned.

var errBranchFault = errors.New("injected fault")

func branchRef(itemID string) dbo4linkage.ItemRef {
	return dbo4linkage.ItemRef{ExtID: "branch709", Collection: "items", ItemID: itemID}
}

func branchLink(target dbo4linkage.ItemRef) []dbo4linkage.RelationshipItemRolesCommand {
	return []dbo4linkage.RelationshipItemRolesCommand{linkContact(target, "reader")}
}

// newBranchDB stores each record as-is under spaceID (empty = spaceless /ext/).
func newBranchDB(t *testing.T, spaceID coretypes.SpaceID, graphs map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for ref, graph := range graphs {
			key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, ref)
			if err := tx.Insert(ctx, record.NewRecordWithData(key, &storedAsIsGraphDbo{WithRelatedAndIDs: graph})); err != nil {
				return err
			}
		}
		return nil
	}))
	return db
}

type branchResult struct {
	updates   []record.Updates
	callbacks int
	err       error
}

func runBranch(ctx context.Context, db dal.DB, spaceID coretypes.SpaceID, source dbo4linkage.ItemRef, commands []dbo4linkage.RelationshipItemRolesCommand) (result branchResult) {
	result.err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		item := dbo4linkage.NewWithRelatedAndIDsAndUserID()
		item.RelatedIDs = []string{dbo4linkage.NoRelatedID}
		var err error
		result.updates, err = UpdateRelatedFields(ctx, tx, time.Now().UTC(), "actor", spaceID, source,
			dto4linkage.UpdateRelatedFieldRequest{Related: commands}, item, func([]update.Update) { result.callbacks++ })
		return err
	})
	return result
}

func requireAborted(t *testing.T, result branchResult) {
	t.Helper()
	require.Error(t, result.err)
	require.Zero(t, result.callbacks, "no source update may be published")
	require.Nil(t, result.updates, "no reciprocal update may be returned")
}

func TestUpdateRelatedFieldsRefusesInvalidRefs(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})

	result := runBranch(ctx, db, "space1", dbo4linkage.ItemRef{Collection: "items", ItemID: "source"}, branchLink(branchRef("target")))
	requireAborted(t, result)
	require.ErrorContains(t, result.err, "invalid source relationship reference")

	result = runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target@otherspace")))
	requireAborted(t, result)
	require.ErrorIs(t, result.err, facade.ErrUnauthorized, "a cross-space target is refused")
}

func TestUpdateRelatedFieldsRefusesEmbeddedRefInProtectedBatch(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		t.Fatal("an embedded ref in a protected batch must be refused before the policy")
		return nil
	})
	embedded := f.contacts[0]
	embedded.SubPath = "/items/@id=child"
	result := runBranch(f.ctx, f.db, "space1", f.project, branchLink(embedded))
	requireAborted(t, result)
	require.ErrorIs(t, result.err, facade.ErrUnauthorized)
	require.ErrorContains(t, result.err, "protected batch cannot include embedded relationships")
}

func TestUpdateRelatedFieldsRefusesAnInvalidStoredTarget(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	broken := emptyRelationshipGraph()
	broken.Related = dbo4linkage.RelatedModules{"branch709": {"items": {"other": {RolesOfItem: dbo4linkage.RelationshipRoles{"": {}}}}}}
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): broken})
	result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target")))
	requireAborted(t, result)
	require.ErrorContains(t, result.err, "relationship key is empty string")
}

func TestUpdateRelatedFieldsRefusesSpacelessTargetWithoutEditGrant(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	db := newBranchDB(t, "", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})
	result := runBranch(ctx, db, "", branchRef("source"), branchLink(branchRef("target")))
	requireAborted(t, result)
	require.ErrorIs(t, result.err, facade.ErrUnauthorized)
	require.ErrorContains(t, result.err, "not granted edit on the spaceless /ext/ record")
}

func TestUpdateRelatedFieldsPlansEmbeddedTargetsThroughTheResolver(t *testing.T) {
	db := newBranchDB(t, "space1", nil)
	embedded := branchRef("list")
	embedded.SubPath = "/items/@id=todo1"
	planned := record.Updates{Record: record.NewRecordWithData(record.NewKeyWithID("planned", "1"), new(relationshipSourceDbo))}

	resolver := &capturingSubPathResolver{updates: []record.Updates{planned}}
	ctx := WithRelatedSubPathResolver(facade.NewContextWithUserID(context.Background(), "actor"), resolver)
	result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(embedded))
	require.NoError(t, result.err)
	require.Equal(t, 1, resolver.called)
	require.Equal(t, embedded, resolver.request.RelatedItemRef)
	require.Equal(t, []record.Updates{planned}, result.updates)
	require.Equal(t, 1, result.callbacks)

	failing := &capturingSubPathResolver{err: errBranchFault}
	ctx = WithRelatedSubPathResolver(facade.NewContextWithUserID(context.Background(), "actor"), failing)
	result = runBranch(ctx, db, "space1", branchRef("source"), branchLink(embedded))
	requireAborted(t, result)
	require.ErrorIs(t, result.err, errBranchFault)
}

func TestRelationshipEntityRefKeepsSpacelessNamespace(t *testing.T) {
	ref := relationshipEntityRef("space1", dbo4linkage.ItemRef{ExtID: "m", Collection: "c", ItemID: "item@"})
	require.Empty(t, ref.SpaceID, "a trailing separator selects the spaceless namespace")
	require.Equal(t, "item", ref.ItemRef.ItemID)
	ref = relationshipEntityRef("space1", dbo4linkage.ItemRef{ExtID: "m", Collection: "c", ItemID: "item"})
	require.Equal(t, coretypes.SpaceID("space1"), ref.SpaceID)
}

func TestAuthenticatedRelationshipActorFailsClosedWithoutUser(t *testing.T) {
	require.Empty(t, authenticatedRelationshipActor(context.Background()))
	require.Equal(t, "actor", authenticatedRelationshipActor(facade.NewContextWithUserID(context.Background(), "actor")))
}
