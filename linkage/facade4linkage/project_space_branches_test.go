package facade4linkage

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func allowAllRelationshipPolicy() relationshipPolicyFunc {
	return func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return nil
	}
}

func TestNewProjectSpaceFacadeRequiresAdapterAndPolicy(t *testing.T) {
	a, _ := projectSpaceFixture()
	policy := allowAllRelationshipPolicy()
	for name, args := range map[string]struct {
		adapter contract4linkage.ProjectSpaceEndpointAdapter
		policy  contract4linkage.RelationshipMutationPolicy
	}{
		"nil adapter":          {nil, policy},
		"typed nil adapter":    {(*projectSpaceTestAdapter)(nil), policy},
		"nil policy":           {a, nil},
		"typed nil policy":     {a, (*nilRelationshipPolicyStub)(nil)},
		"nil func policy":      {a, relationshipPolicyFunc(nil)},
		"nil adapter and both": {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			v, err := NewProjectSpaceFacade(args.adapter, args.policy)
			require.ErrorContains(t, err, "project Space adapter and policy are required")
			require.Equal(t, ProjectSpaceFacade{}, v)
		})
	}
}

type blankUser struct{}

func (blankUser) GetUserID() string { return "" }

func TestProjectSpaceApplyTxRefusesUnauthenticatedOrUnconfiguredUse(t *testing.T) {
	a, c := projectSpaceFixture()
	configured, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
	require.NoError(t, err)
	db := sneatcoretesting.NewMemoryDB()
	run := func(v ProjectSpaceFacade, ctx facade.ContextWithUser, nilTx bool) error {
		return db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
			if nilTx {
				tx = nil
			}
			return v.ApplyTx(ctx, tx, c)
		})
	}
	actor := facade.NewContextWithUserID(context.Background(), "actor")
	require.ErrorIs(t, run(ProjectSpaceFacade{}, actor, false), facade.ErrUnauthorized, "zero facade has no adapter")
	require.ErrorIs(t, run(ProjectSpaceFacade{adapter: a}, actor, false), facade.ErrUnauthorized, "no policy")
	require.ErrorIs(t, run(configured, actor, true), facade.ErrUnauthorized, "no transaction")
	require.ErrorIs(t, run(configured, facade.NewContextWithUser(context.Background(), nil), false), facade.ErrUnauthorized, "no user")
	require.ErrorIs(t, run(configured, facade.NewContextWithUser(context.Background(), blankUser{}), false), facade.ErrUnauthorized, "no actor id")
	require.Zero(t, a.updateCalls)
}

func TestProjectSpaceApplyTxRefusesInvalidCommands(t *testing.T) {
	for name, mutate := range map[string]func(*contract4linkage.ProjectSpaceCommand){
		"empty owning space":     func(c *contract4linkage.ProjectSpaceCommand) { c.Project.SpaceID = "" },
		"slash in project id":    func(c *contract4linkage.ProjectSpaceCommand) { c.Project.ItemRef.ItemID = "a/b" },
		"root space as ext":      func(c *contract4linkage.ProjectSpaceCommand) { c.Project.ItemRef.ExtID = "spaceus" },
		"project subpath":        func(c *contract4linkage.ProjectSpaceCommand) { c.Project.ItemRef.SubPath = "/items/@id=x" },
		"padded target space":    func(c *contract4linkage.ProjectSpaceCommand) { c.SpaceID = " target" },
		"unlink with roles":      func(c *contract4linkage.ProjectSpaceCommand) { c.Unlink = true },
		"empty collection":       func(c *contract4linkage.ProjectSpaceCommand) { c.Project.ItemRef.Collection = "" },
		"dot in target space id": func(c *contract4linkage.ProjectSpaceCommand) { c.SpaceID = "a.b" },
	} {
		t.Run(name, func(t *testing.T) {
			a, c := projectSpaceFixture()
			mutate(&c)
			v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
			require.NoError(t, err)
			require.ErrorContains(t, runProjectSpace(t, v, c), "invalid project Space command")
			require.Zero(t, a.updateCalls)
		})
	}
	t.Run("invalid role", func(t *testing.T) {
		a, c := projectSpaceFixture()
		c.Roles = []string{"viewer", "bad@role"}
		v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
		require.NoError(t, err)
		require.ErrorContains(t, runProjectSpace(t, v, c), "invalid relationship role")
		require.Zero(t, a.updateCalls)
	})
}

func TestProjectSpaceApplyTxReturnsEndpointLoadErrors(t *testing.T) {
	for name, missing := range map[string]func(contract4linkage.ProjectSpaceCommand) contract4linkage.RelationshipEntityRef{
		"project": func(c contract4linkage.ProjectSpaceCommand) contract4linkage.RelationshipEntityRef { return c.Project },
		"space": func(c contract4linkage.ProjectSpaceCommand) contract4linkage.RelationshipEntityRef {
			return RootSpaceRelationshipRef(c.SpaceID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, c := projectSpaceFixture()
			delete(a.endpoints, missing(c))
			v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
			require.NoError(t, err)
			require.ErrorContains(t, runProjectSpace(t, v, c), "missing")
			require.Zero(t, a.updateCalls)
		})
	}
}

func TestProjectSpaceApplyTxRefusesInvalidStoredLinkage(t *testing.T) {
	for _, which := range []string{"project", "space"} {
		t.Run(which, func(t *testing.T) {
			a, c := projectSpaceFixture()
			ref := c.Project
			if which == "space" {
				ref = RootSpaceRelationshipRef(c.SpaceID)
			}
			e := a.endpoints[ref]
			e.Linkage.RelatedIDs = []string{"not-a-valid-first-id"}
			a.endpoints[ref] = e
			v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
			require.NoError(t, err)
			err = runProjectSpace(t, v, c)
			require.ErrorContains(t, err, "relatedIDs[0]")
			require.NotErrorIs(t, err, ErrProjectSpaceConflict)
			require.Zero(t, a.updateCalls)
		})
	}
}

// linkedProjectSpace links once and returns the adapter with both endpoints
// holding the association, plus a command carrying their current versions.
func linkedProjectSpace(t *testing.T) (*projectSpaceTestAdapter, contract4linkage.ProjectSpaceCommand, ProjectSpaceFacade) {
	t.Helper()
	a, c := projectSpaceFixture()
	v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
	require.NoError(t, err)
	require.NoError(t, runProjectSpace(t, v, c))
	c.ExpectedProjectVersion, c.ExpectedSpaceVersion = 1, 1
	a.updateCalls = 0
	return a, c, v
}

func TestProjectSpaceApplyTxRefusesAsymmetricStoredAssociation(t *testing.T) {
	toProject := coretypes.ItemRef{ExtID: "datatug", Collection: "projects", ItemID: "project@owning"}
	for name, tamper := range map[string]func(*dbo4linkage.RelatedItem){
		"half missing":         nil,
		"roles differ":         func(i *dbo4linkage.RelatedItem) { i.RolesToItem = dbo4linkage.RelationshipRoles{"other": {}} },
		"associated differs":   func(i *dbo4linkage.RelatedItem) { i.Associated = false },
		"space edge has paths": func(i *dbo4linkage.RelatedItem) { i.SubPaths = map[string]*dbo4linkage.RelatedItem{"/items/@id=x": {}} },
	} {
		t.Run(name, func(t *testing.T) {
			a, c, v := linkedProjectSpace(t)
			spaceRef := RootSpaceRelationshipRef(c.SpaceID)
			e := a.endpoints[spaceRef]
			if tamper == nil {
				e.Linkage.RemoveRelatedItem(toProject)
				dbo4linkage.UpdateRelatedIDs(c.SpaceID, &e.Linkage.WithRelated, &e.Linkage.WithRelatedIDs)
			} else {
				tamper(dbo4linkage.GetRelatedItemByRef(e.Linkage.Related, toProject, false))
			}
			a.endpoints[spaceRef] = e
			require.ErrorIs(t, runProjectSpace(t, v, c), ErrProjectSpaceConflict)
			require.Zero(t, a.updateCalls, "a conflicting association must not be written")
		})
	}
}

func TestProjectSpaceApplyTxRefusesGraphsThatFailValidationAfterTheChange(t *testing.T) {
	// '&' is allowed by the command guard but corrupts the relatedIDs search
	// index entry built for the new edge, so the proposed graph is invalid.
	for name, args := range map[string]struct{ item, space string }{
		"project graph": {"project", "tar&get"},
		"space graph":   {"pro&ject", "target"},
	} {
		t.Run(name, func(t *testing.T) {
			a, c := projectSpaceFixtureFor(args.item, coretypes.SpaceID(args.space))
			v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
			require.NoError(t, err)
			err = runProjectSpace(t, v, c)
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrProjectSpaceConflict)
			require.Zero(t, a.updateCalls)
		})
	}
}

func TestProjectSpaceApplyTxReturnsEndpointUpdateErrors(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		a, c := projectSpaceFixture()
		a.failUpdateAt = failAt
		v, err := NewProjectSpaceFacade(a, allowAllRelationshipPolicy())
		require.NoError(t, err)
		require.ErrorIs(t, runProjectSpace(t, v, c), errProjectSpaceUpdate)
		require.Equal(t, failAt-1, a.writes, "only the endpoints updated before the failure were written")
	}
}
