package sneat_core_modules

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The core composition root installs the Personal Space resolver for invite
// gifts: a gifted claim hands the granter the accepter's resolved Personal
// Space, resolved with no bootstrap (the accepter is an existing user).
func TestCoreExtensionsResolvesInviteGiftSpaceFromPersonalSpace(t *testing.T) {
	var resolvedFor []string
	var bootstraps []*facade4auth.VerifiedPersonalBootstrap
	resolvePersonalSpace = func(ctx facade.ContextWithUser, bootstrap *facade4auth.VerifiedPersonalBootstrap) (coretypes.SpaceID, error) {
		resolvedFor = append(resolvedFor, ctx.User().GetUserID())
		bootstraps = append(bootstraps, bootstrap)
		return "personal-u-1", nil
	}
	var got contract4invitus.InviteGiftGrant
	facade4invitus.SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
		got = g
		return nil, nil
	})
	t.Cleanup(func() {
		resolvePersonalSpace = facade4auth.ResolvePersonalSpace
		facade4invitus.SetInviteGiftGranter(nil)
		facade4invitus.SetInviteGiftSpaceResolver(nil)
	})
	_ = CoreExtensions()

	db := sneatcoretesting.NewMemoryDB()
	invite := &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}},
		},
		FromUserID: "u-from",
		Status:     dbo4invitus.InviteStatusSent,
		Pin:        "1234",
		Limit:      2,
		TargetType: dbo4invitus.TargetTypeCMVoucher,
		TargetIDs:  []string{"v1", "1"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		Gift:       &dbo4invitus.InviteGift{Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 1500},
		Product:    "committedme",
	}
	require.NoError(t, invite.Validate())
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(facade4invitus.NewInviteKey("i-gift"), invite))
	}))

	_, err := facade4invitus.NewService(db).ClaimInvite(facade.NewContextWithUserID(context.Background(), "u-1"), facade4invitus.ClaimInviteRequest{
		InviteRequest: facade4invitus.InviteRequest{InviteID: "i-gift", Pin: "1234"},
		Operation:     facade4invitus.InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"u-1"}, resolvedFor)
	assert.Equal(t, []*facade4auth.VerifiedPersonalBootstrap{nil}, bootstraps)
	assert.Equal(t, coretypes.SpaceID("personal-u-1"), got.GiftSpaceID)
}
