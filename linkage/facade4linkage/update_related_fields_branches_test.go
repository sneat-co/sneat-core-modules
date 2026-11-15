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
	"github.com/sneat-co/sneat-go-core/acl/dbo4acl"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// Every UpdateRelatedFields failure must abort the whole batch: no source
// callback is published and no reciprocal updates are returned.

var errBranchFault = errors.New("injected fault")

func replaceSeam[T any](t *testing.T, target *T, value T) {
	t.Helper()
	previous := *target
	*target = value
	t.Cleanup(func() { *target = previous })
}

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

func nthCallFails[T any](n int, clone func(T) (T, error)) func(T) (T, error) {
	calls := 0
	return func(value T) (T, error) {
		calls++
		if calls == n {
			var zero T
			return zero, errBranchFault
		}
		return clone(value)
	}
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

func TestUpdateRelatedFieldsAbortsOnCloneFailure(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})

	t.Run("commands", func(t *testing.T) {
		replaceSeam(t, &cloneRelationshipCommands, func([]dbo4linkage.RelationshipItemRolesCommand) ([]dbo4linkage.RelationshipItemRolesCommand, error) {
			return nil, errBranchFault
		})
		result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target")))
		requireAborted(t, result)
		require.ErrorIs(t, result.err, errBranchFault)
	})
	// Calls in order: source Before, source Proposed, target Before, target Proposed.
	for call, name := range []string{"source before", "source proposed", "target before", "target proposed"} {
		t.Run(name, func(t *testing.T) {
			replaceSeam(t, &cloneRelationshipGraph, nthCallFails(call+1, cloneRelationshipValue[dbo4linkage.WithRelatedAndIDs]))
			result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target")))
			requireAborted(t, result)
			require.ErrorIs(t, result.err, errBranchFault)
		})
	}
}

func TestUpdateRelatedFieldsAbortsWhenACommandCannotBeApplied(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{branchRef("target"): emptyRelationshipGraph()})
	for call, name := range []string{"source", "reciprocal"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			replaceSeam(t, &applyRelationshipCommand, func(graph *dbo4linkage.WithRelatedAndIDs, now time.Time, userID string, spaceID coretypes.SpaceID, command dbo4linkage.RelationshipItemRolesCommand) ([]update.Update, error) {
				if calls++; calls == call+1 {
					return nil, errBranchFault
				}
				return graph.AddRelationshipAndID(now, userID, spaceID, command)
			})
			result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target")))
			requireAborted(t, result)
			require.ErrorIs(t, result.err, errBranchFault)
			require.Equal(t, call+1, calls)
		})
	}
}

// storedTargetDbo stores a whole target (owner, ACL and graph) without
// validation, as a pre-fix write could.
type storedTargetDbo struct {
	dbo4linkage.WithRelatedAndIDsAndUserID
}

func (*storedTargetDbo) Validate() error { return nil }

// The target's graph is judged after the change (see the legacy tests); its
// owner and ACL are checked at load and refused without echoing stored data.
func TestUpdateRelatedFieldsRefusesTargetWithInvalidOwnerOrACL(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	for name, target := range map[string]*storedTargetDbo{
		"owner": {dbo4linkage.WithRelatedAndIDsAndUserID{WithUserID: dbmodels.WithUserID{UserID: " stored-owner "}, WithRelatedAndIDs: ptr(emptyRelationshipGraph())}},
		"acl": {dbo4linkage.WithRelatedAndIDsAndUserID{WithRelatedAndIDs: ptr(emptyRelationshipGraph()),
			ACL: &dbo4acl.ACL{Users: map[string]dbo4acl.Permissions{"": {}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Insert(ctx, record.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKeyFromItemRef("space1", branchRef("target")), target))
			}))
			result := runBranch(ctx, db, "space1", branchRef("source"), branchLink(branchRef("target")))
			requireAborted(t, result)
			require.ErrorIs(t, result.err, errInvalidRelationshipTarget)
			require.NotContains(t, result.err.Error(), "stored-owner")
		})
	}
}

func ptr[T any](v T) *T { return &v }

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
