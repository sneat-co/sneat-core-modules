package facade4invitus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// txEventDB records when the claim transaction opens, so a test can order the
// gift space resolution against it.
type txEventDB struct {
	dal.DB
	events *steps
}

func (db txEventDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	*db.events = append(*db.events, "tx")
	return db.DB.RunReadwriteTransaction(ctx, worker, options...)
}

// TestClaimPassesPreparedGiftSpace (plan ledger L22): the accepter's Personal
// Space is resolved before the claim transaction opens, never inside it, and
// the granter receives that prepared space to re-read inside the transaction.
func TestClaimPassesPreparedGiftSpace(t *testing.T) {
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(nil)
	})
	var events steps
	SetInviteGiftSpaceResolver(func(ctx facade.ContextWithUser) (coretypes.SpaceID, error) {
		events = append(events, "resolve:"+ctx.User().GetUserID())
		return "personal-u-1", nil
	})
	require.NotNil(t, inviteGiftSpaceResolver, "the setter installs the resolver")
	var got contract4invitus.InviteGiftGrant
	SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
		events = append(events, "grant")
		got = g
		return nil, nil
	})

	base := sneatcoretesting.NewMemoryDB()
	seedGiftedInvite(t, base, "i-gift-space", 2, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
	claimed, err := NewService(txEventDB{DB: base, events: &events}).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-gift-space", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, steps{"resolve:u-1", "tx", "grant"}, events)
	assert.Equal(t, coretypes.SpaceID("personal-u-1"), got.GiftSpaceID)
	assert.Equal(t, "u-1", got.UserID)
	assert.Equal(t, []string{"u-1"}, claimed.Data.AcceptedByUserIDs)
}
