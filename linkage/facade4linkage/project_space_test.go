package facade4linkage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type projectSpaceTestAdapter struct {
	endpoints map[contract4linkage.RelationshipEntityRef]contract4linkage.ProjectSpaceEndpoint
	writes    int
	// failUpdateAt, when > 0, makes the Nth UpdateProjectSpaceEndpoint call fail.
	failUpdateAt int
	updateCalls  int
}

func (a *projectSpaceTestAdapter) LoadProjectSpaceEndpoint(_ context.Context, _ dal.ReadTransaction, r contract4linkage.RelationshipEntityRef) (contract4linkage.ProjectSpaceEndpoint, error) {
	e, ok := a.endpoints[r]
	if !ok {
		return e, errors.New("missing")
	}
	return e, nil
}
func (a *projectSpaceTestAdapter) UpdateProjectSpaceEndpoint(_ context.Context, _ dal.ReadwriteTransaction, e contract4linkage.ProjectSpaceEndpoint, version int64, g contract4linkage.WithRelatedAndIDs) error {
	a.updateCalls++
	if a.failUpdateAt > 0 && a.updateCalls == a.failUpdateAt {
		return errProjectSpaceUpdate
	}
	if a.endpoints[e.Ref].Version != version {
		return ErrProjectSpaceConflict
	}
	e.Linkage = g
	e.Version++
	a.endpoints[e.Ref] = e
	a.writes++
	return nil
}

var errProjectSpaceUpdate = errors.New("injected endpoint update failure")

func projectSpaceFixture() (*projectSpaceTestAdapter, contract4linkage.ProjectSpaceCommand) {
	return projectSpaceFixtureFor("project", "target")
}

func projectSpaceFixtureFor(itemID string, spaceID coretypes.SpaceID) (*projectSpaceTestAdapter, contract4linkage.ProjectSpaceCommand) {
	p := contract4linkage.RelationshipEntityRef{SpaceID: "owning", ItemRef: coretypes.ItemRef{ExtID: "datatug", Collection: "projects", ItemID: itemID}}
	s := RootSpaceRelationshipRef(spaceID)
	a := &projectSpaceTestAdapter{endpoints: map[contract4linkage.RelationshipEntityRef]contract4linkage.ProjectSpaceEndpoint{}}
	for _, r := range []contract4linkage.RelationshipEntityRef{p, s} {
		path := fmt.Sprintf("spaces/%s/ext/%s/%s/%s", r.SpaceID, r.ItemRef.ExtID, r.ItemRef.Collection, r.ItemRef.ItemID)
		if r == s {
			path = fmt.Sprintf("spaces/%s/ext/linkage", spaceID)
		}
		a.endpoints[r] = contract4linkage.ProjectSpaceEndpoint{Ref: r, RecordPath: path, Linkage: dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{"-"}}}}
	}
	return a, contract4linkage.ProjectSpaceCommand{Project: p, SpaceID: spaceID, Roles: []string{"viewer", "owner", "viewer"}}
}
func runProjectSpace(t *testing.T, v ProjectSpaceFacade, c contract4linkage.ProjectSpaceCommand) error {
	t.Helper()
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	return sneatcoretesting.NewMemoryDB().RunReadwriteTransaction(ctx, func(_ context.Context, tx dal.ReadwriteTransaction) error { return v.ApplyTx(ctx, tx, c) })
}
func TestProjectSpaceAssociationLifecycle(t *testing.T) {
	a, c := projectSpaceFixture()
	calls := 0
	v, err := NewProjectSpaceFacade(a, relationshipPolicyFunc(func(_ context.Context, _ dal.ReadTransaction, b contract4linkage.RelationshipMutationBatch) error {
		calls++
		require.Len(t, b.Entities, 2)
		require.Equal(t, 0, a.writes%2)
		require.Equal(t, "actor", b.ActorUserID)
		return nil
	}))
	require.NoError(t, err)
	require.NoError(t, runProjectSpace(t, v, c))
	ref := coretypes.ItemRef{ExtID: "spaceus", Collection: "spaces", ItemID: "target@target"}
	edge := dbo4linkage.GetRelatedItemByRef(a.endpoints[c.Project].Linkage.Related, ref, false)
	require.True(t, edge.Associated)
	require.Len(t, edge.RolesOfItem, 2)
	c.ExpectedProjectVersion = 1
	c.ExpectedSpaceVersion = 1
	c.Roles = nil
	require.NoError(t, runProjectSpace(t, v, c))
	edge = dbo4linkage.GetRelatedItemByRef(a.endpoints[c.Project].Linkage.Related, ref, false)
	require.NotNil(t, edge)
	require.True(t, edge.Associated)
	require.Empty(t, edge.RolesOfItem)
	c.ExpectedProjectVersion = 2
	c.ExpectedSpaceVersion = 2
	c.Unlink = true
	require.NoError(t, runProjectSpace(t, v, c))
	require.Nil(t, dbo4linkage.GetRelatedItemByRef(a.endpoints[c.Project].Linkage.Related, ref, false))
	require.Equal(t, 3, calls)
}
func TestProjectSpaceDenialsDoNotRequestWrites(t *testing.T) {
	for _, mode := range []string{"policy", "stale", "wrong physical root"} {
		t.Run(mode, func(t *testing.T) {
			a, c := projectSpaceFixture()
			policy := relationshipPolicyFunc(func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
				return nil
			})
			if mode == "policy" {
				policy = func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
					return facade.ErrUnauthorized
				}
			}
			if mode == "stale" {
				c.ExpectedSpaceVersion = 9
			}
			if mode == "wrong physical root" {
				r := RootSpaceRelationshipRef(c.SpaceID)
				e := a.endpoints[r]
				e.RecordPath = "spaces/target/ext/spaceus/spaces/target"
				a.endpoints[r] = e
			}
			v, err := NewProjectSpaceFacade(a, policy)
			require.NoError(t, err)
			require.Error(t, runProjectSpace(t, v, c))
			require.Zero(t, a.writes)
		})
	}
}
