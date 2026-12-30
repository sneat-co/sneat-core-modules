package dal4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestReadSpaceManagerInSessionAllowsCurrentAdminOnArchivedRoot(t *testing.T) {
	const adminID = "admin"
	space := dbo4spaceus.NewSpaceEntryWithDbo(ownerTestSpaceID, validSpaceDbo(adminID))
	space.Data.Status = dbmodels.StatusArchived
	user := ownerTestUser(adminID, space, const4contactus.SpaceMemberRoleAdmin)
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for _, rec := range []dalrecord.Record{space.Record, user.Record} {
			if err := tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return nil
	}))

	gotSpace, gotUser, err := ReadSpaceManagerInSession(context.Background(), db, ownerTestSpaceID, adminID)
	require.NoError(t, err)
	require.Equal(t, ownerTestSpaceID, gotSpace.ID)
	require.Equal(t, adminID, gotUser.ID)
}

func TestReadSpaceManagerInSessionRejectsOrdinaryMemberAndOwnerOnlyStillRequiresOwner(t *testing.T) {
	const (
		memberID = "member"
		ownerID  = "owner"
	)
	space := dbo4spaceus.NewSpaceEntryWithDbo(ownerTestSpaceID, validSpaceDbo(memberID))
	space.Data.UserIDs = []string{memberID, ownerID}
	member := ownerTestUser(memberID, space, const4contactus.SpaceMemberRoleMember)
	owner := ownerTestUser(ownerID, space, const4contactus.SpaceMemberRoleOwner)
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for _, rec := range []dalrecord.Record{space.Record, member.Record, owner.Record} {
			if err := tx.Set(ctx, rec); err != nil {
				return err
			}
		}
		return nil
	}))

	_, _, err := ReadSpaceManagerInSession(context.Background(), db, ownerTestSpaceID, memberID)
	require.ErrorIs(t, err, ErrNotSpaceManager)
	require.True(t, IsNotSpaceManager(err))
	require.ErrorIs(t, err, facade.ErrForbidden)

	_, _, err = ReadSpaceOwnerInSession(context.Background(), db, ownerTestSpaceID, memberID)
	require.ErrorIs(t, err, ErrNotSpaceOwner)

	_, _, err = ReadSpaceManagerInSession(context.Background(), db, ownerTestSpaceID, ownerID)
	require.NoError(t, err)
}

func TestCheckSpaceManager(t *testing.T) {
	for role, want := range map[string]error{
		const4contactus.SpaceMemberRoleOwner:       nil,
		const4contactus.SpaceMemberRoleAdmin:       nil,
		const4contactus.SpaceMemberRoleContributor: ErrNotSpaceManager,
		const4contactus.SpaceMemberRoleMember:      ErrNotSpaceManager,
	} {
		t.Run(role, func(t *testing.T) {
			data := new(dbo4spaceus.SpaceDbo)
			data.UserIDs = []string{"u1"}
			space := dbo4spaceus.NewSpaceEntryWithDbo(ownerTestSpaceID, data)
			user := ownerTestUser("u1", space, role)
			space.Record.SetError(nil)
			user.Record.SetError(nil)
			require.Equal(t, want, CheckSpaceManager(space, user))
		})
	}
}
