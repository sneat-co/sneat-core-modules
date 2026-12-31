package facade4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestRequestSpaceTimezone(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleMember, nil)
	ctx := archiveCtx(db, renameActorID)
	request := dto4spaceus.SetSpaceTimezoneRequest{
		SpaceRequest: renameRequest("x").SpaceRequest, Timezone: "Europe/Dublin", OnlyIfUnset: true,
	}
	require.NoError(t, RequestSpaceTimezone(ctx, request))
	request.Timezone = "Asia/Tokyo"
	require.ErrorIs(t, RequestSpaceTimezone(ctx, request), ErrTimezoneAlreadySet)
	require.ErrorIs(t, ErrTimezoneAlreadySet, facade.ErrConflict)
	request.OnlyIfUnset = false
	require.NoError(t, RequestSpaceTimezone(ctx, request))

	request.Timezone = ""
	require.Error(t, RequestSpaceTimezone(ctx, request))

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
		if err := tx.Get(ctx, space.Record); err != nil {
			return err
		}
		require.Equal(t, "Asia/Tokyo", space.Data.Timezone.Iana)
		space.Data.Status = dbmodels.StatusArchived
		return tx.Set(ctx, space.Record)
	}))
	request.Timezone = "Europe/Dublin"
	require.ErrorIs(t, RequestSpaceTimezone(ctx, request), ErrTimezoneNotActiveSpace)
}
