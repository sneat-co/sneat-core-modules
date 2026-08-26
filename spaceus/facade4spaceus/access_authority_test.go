package facade4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCurrentSpaceAccessAuthority_UsesCurrentModuleAndRoleState(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_access")
		actorID = "organiser_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	space.Data.Modules = []string{"competios"}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("modules", space.Data.Modules)})
	}))
	user := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}))

	authority := NewCurrentSpaceAccessAuthority()
	ctx := facade.WithSneatDB(context.Background(), db)
	require.NoError(t, authority.VerifyActiveOrdinarySpace(ctx, spaceID, "competios"))
	require.NoError(t, authority.AuthorizeCurrentRoles(ctx, spaceID, actorID, []string{const4contactus.SpaceMemberRoleOwner}))

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, user.Key, []update.Update{update.ByFieldPath([]string{"spaces", string(spaceID), "roles"}, []string{const4contactus.SpaceMemberRoleMember})})
	}))
	require.ErrorIs(t, authority.AuthorizeCurrentRoles(ctx, spaceID, actorID, []string{const4contactus.SpaceMemberRoleOwner}), facade.ErrUnauthorized)
}
