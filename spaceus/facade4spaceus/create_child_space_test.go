package facade4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

const childTestUserID = "child-space-test-user"

func setupCreateChildSpace(t *testing.T) facade.ContextWithUser {
	t.Helper()

	previousContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(previousContributor) })

	db := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntry(childTestUserID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Team", LastName: "Creator"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.club", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		}))

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), childTestUserID)
	seedSpace(t, db, "club1", "Limerick Celtics", coretypes.SpaceTypeClub, "", []string{childTestUserID})
	return ctx
}

func newTeamRequest() dto4spaceus.CreateChildSpaceRequest {
	return dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   "club1",
		Title:     "Girls U14",
		RequestID: "team-11111111-2222-3333-4444-555555555555",
	}
}

func seedParentModules(t *testing.T, ctx facade.ContextWithUser, spaceID coretypes.SpaceID, modules []string) {
	t.Helper()
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(ctx, space.Record))
	space.Data.Modules = modules
	require.NoError(t, db.RunReadwriteTransaction(ctx,
		func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))
}

func TestCreateChildSpace(t *testing.T) {
	t.Run("creates a child with the parent's type, modules and parent link", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		seedParentModules(t, ctx, "club1", []string{"sneatclub"})

		got, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)
		require.NotEmpty(t, got.Space.ID)
		assert.Equal(t, "Girls U14", got.Space.Title)
		assert.Equal(t, coretypes.SpaceTypeTeam, got.Space.Type)

		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		child := dbo4spaceus.NewSpaceEntry(got.Space.ID)
		require.NoError(t, db.Get(ctx, child.Record))
		assert.Equal(t, "club1", child.Data.ParentSpaceID)
		assert.Equal(t, coretypes.SpaceTypeTeam, child.Data.Type)
		assert.Contains(t, child.Data.Modules, "sneatclub")

		// And the listing sees it.
		children, err := ListChildSpaces(ctx, "club1")
		require.NoError(t, err)
		require.Len(t, children, 1)
		assert.Equal(t, got.Space.ID, children[0].ID)
	})

	t.Run("same RequestID replays onto the same child", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)

		first, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)
		second, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)
		assert.Equal(t, first.Space.ID, second.Space.ID)

		children, err := ListChildSpaces(ctx, "club1")
		require.NoError(t, err)
		assert.Len(t, children, 1)
	})

	t.Run("a replay of a linked child leaves it as it is", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		first, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)
		seedParentModules(t, ctx, "club1", []string{"games"})

		second, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)
		assert.Equal(t, first.Space, second.Space)

		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		child := dbo4spaceus.NewSpaceEntry(first.Space.ID)
		require.NoError(t, db.Get(ctx, child.Record))
		assert.Empty(t, child.Data.Modules, "modules the parent gained later are not copied on a replay")
	})

	t.Run("a request ID that resolves to the parent itself is refused", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		request := newTeamRequest()
		standalone, err := CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeTeam,
			Title:     request.Title,
			RequestID: request.RequestID,
		})
		require.NoError(t, err)
		request.SpaceID = standalone.Space.ID

		_, err = CreateChildSpace(ctx, request)
		require.ErrorContains(t, err, "resolves to the parent space itself")

		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		space := dbo4spaceus.NewSpaceEntry(standalone.Space.ID)
		require.NoError(t, db.Get(ctx, space.Record))
		assert.Empty(t, space.Data.ParentSpaceID, "a space never becomes its own parent")
	})

	t.Run("non-member of the parent is unauthorized", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		intruderCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "intruder")

		_, err = CreateChildSpace(intruderCtx, newTeamRequest())
		assert.True(t, errors.Is(err, facade.ErrUnauthorized), "want ErrUnauthorized, got %v", err)
	})

	t.Run("a child cannot have children", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)

		team, err := CreateChildSpace(ctx, newTeamRequest())
		require.NoError(t, err)

		_, err = CreateChildSpace(ctx, dto4spaceus.CreateChildSpaceRequest{
			SpaceID: team.Space.ID,
			Title:   "Sub-team",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "itself a child")
	})

	t.Run("rejects missing title", func(t *testing.T) {
		request := dto4spaceus.CreateChildSpaceRequest{SpaceID: "club1"}
		assert.Error(t, request.Validate())
	})
}

// changeParentBeforeLink runs change on the parent space after CreateSpace and
// the pre-check, right before the transaction that links the child.
func changeParentBeforeLink(t *testing.T, ctx facade.ContextWithUser, change func(ctx context.Context, tx dal.ReadwriteTransaction, parent dbo4spaceus.SpaceEntry) error) {
	t.Helper()
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	previous := dal4spaceus.RunSpaceWorkerWithUserContext
	t.Cleanup(func() { dal4spaceus.RunSpaceWorkerWithUserContext = previous })
	dal4spaceus.RunSpaceWorkerWithUserContext = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error) error {
		parent := dbo4spaceus.NewSpaceEntry("club1")
		require.NoError(t, db.Get(ctx, parent.Record))
		require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return change(txCtx, tx, parent)
		}))
		return previous(ctx, spaceID, worker)
	}
}

func setParent(change func(parent *dbo4spaceus.SpaceDbo)) func(context.Context, dal.ReadwriteTransaction, dbo4spaceus.SpaceEntry) error {
	return func(ctx context.Context, tx dal.ReadwriteTransaction, parent dbo4spaceus.SpaceEntry) error {
		change(parent.Data)
		return tx.Set(ctx, parent.Record)
	}
}

func TestCreateChildSpace_ReadsTheParentInTheLinkingTransaction(t *testing.T) {
	t.Run("copies the parent's current modules", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		seedParentModules(t, ctx, "club1", []string{"sneatclub"})
		changeParentBeforeLink(t, ctx, setParent(func(parent *dbo4spaceus.SpaceDbo) {
			parent.Modules = append(parent.Modules, "games")
		}))
		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)

		got, err := CreateChildSpace(withDB(ctx, newFirestoreContractDB(db)), newTeamRequest())
		require.NoError(t, err)

		child := dbo4spaceus.NewSpaceEntry(got.Space.ID)
		require.NoError(t, db.Get(ctx, child.Record))
		assert.Equal(t, []string{"sneatclub", "games"}, child.Data.Modules)
		assert.Equal(t, []string{"sneatclub", "games"}, loadBrief(t, db, childTestUserID, got.Space.ID).Modules)
	})

	t.Run("refuses a parent that has since become a child", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		changeParentBeforeLink(t, ctx, setParent(func(parent *dbo4spaceus.SpaceDbo) {
			parent.ParentSpaceID = "holding"
		}))
		_, err := CreateChildSpace(ctx, newTeamRequest())
		require.ErrorContains(t, err, "itself a child")
	})

	t.Run("refuses a caller who has since left the parent", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		changeParentBeforeLink(t, ctx, setParent(func(parent *dbo4spaceus.SpaceDbo) {
			parent.UserIDs = []string{"someone-else"}
		}))
		_, err := CreateChildSpace(ctx, newTeamRequest())
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		assert.Contains(t, err.Error(), "not a member")
	})

	t.Run("refuses a parent deleted since", func(t *testing.T) {
		ctx := setupCreateChildSpace(t)
		changeParentBeforeLink(t, ctx, func(ctx context.Context, tx dal.ReadwriteTransaction, parent dbo4spaceus.SpaceEntry) error {
			return tx.Delete(ctx, parent.Key)
		})
		_, err := CreateChildSpace(ctx, newTeamRequest())
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		assert.Contains(t, err.Error(), "does not exist")
	})
}
