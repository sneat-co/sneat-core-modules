package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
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

// getErrDB fails every non-transactional Get, which only the gift pre-read uses.
type getErrDB struct {
	dal.DB
	err error
}

func (db getErrDB) Get(context.Context, dalrecord.Record) error { return db.err }

func noGrant(t *testing.T) InviteGiftGranter {
	return func(facade.ContextWithUser, dal.ReadwriteTransaction, contract4invitus.InviteGiftGrant) (func(), error) {
		t.Error("granter must not be called")
		return nil, nil
	}
}

func requireNotAccepted(t *testing.T, db dal.DB, inviteID string) {
	t.Helper()
	stored := NewInviteEntry(inviteID)
	require.NoError(t, db.Get(context.Background(), stored.Record))
	assert.Empty(t, stored.Data.AcceptedByUserIDs)
	assert.Zero(t, stored.Data.AcceptedCount)
}

func acceptInvite(id string) ClaimInviteRequest {
	return ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: id, Pin: "1234"}, Operation: InviteClaimOperationAccept}
}

// A gifted acceptance fails closed, writing nothing and never granting, when
// the Personal Space cannot be prepared before the transaction.
func TestClaimInvite_GiftSpaceNotPreparedFailsClosed(t *testing.T) {
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(nil)
	})
	resolveErr := errors.New("personal space unavailable")
	for _, tc := range []struct {
		name     string
		resolver InviteGiftSpaceResolver
		want     error
	}{
		{name: "no resolver installed", want: ErrInviteGiftSpaceResolverNotInstalled},
		{name: "resolver error", resolver: func(facade.ContextWithUser) (coretypes.SpaceID, error) { return "", resolveErr }, want: resolveErr},
		{name: "resolver returns no space", resolver: func(facade.ContextWithUser) (coretypes.SpaceID, error) { return "", nil }, want: ErrInviteGiftSpaceNotPrepared},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetInviteGiftGranter(noGrant(t))
			SetInviteGiftSpaceResolver(tc.resolver)
			db := sneatcoretesting.NewMemoryDB()
			seedGiftedInvite(t, db, "i-no-space", 2, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
			_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-no-space"))
			require.ErrorIs(t, err, tc.want)
			requireNotAccepted(t, db, "i-no-space")
		})
	}

	t.Run("no granter installed: the resolver, which may write, is not called", func(t *testing.T) {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(func(facade.ContextWithUser) (coretypes.SpaceID, error) {
			t.Error("resolver must not be called")
			return "", nil
		})
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-no-granter", 2, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-no-granter"))
		require.ErrorIs(t, err, ErrInviteGiftGranterNotInstalled)
		requireNotAccepted(t, db, "i-no-granter")
	})

	t.Run("the transaction finds a gift but no prepared space", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		inv := groupInvite()
		inv.Data.Product = "committedme"
		inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500}
		var s steps
		_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 0), time.Now(), "u-1", "", inv, accept(InviteClaimOperationAccept))
		require.ErrorIs(t, err, ErrInviteGiftSpaceNotPrepared)
		assert.Empty(t, s)
	})

	t.Run("the transaction finds a gift but no granter", func(t *testing.T) {
		SetInviteGiftGranter(nil)
		inv := groupInvite()
		inv.Data.Product = "committedme"
		inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500}
		var s steps
		_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 0), time.Now(), "u-1", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
		require.ErrorIs(t, err, ErrInviteGiftGranterNotInstalled)
		assert.Empty(t, s)
	})

	t.Run("the pre-read fails", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		SetInviteGiftSpaceResolver(nil)
		readErr := errors.New("read failed")
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-read-err", 2, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		_, err := NewService(getErrDB{DB: db, err: readErr}).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-read-err"))
		require.ErrorIs(t, err, readErr)
		requireNotAccepted(t, db, "i-read-err")
	})
}

// Claims that cannot grant a gift never resolve a Personal Space: resolving
// may create one, so a plain claim must not depend on it.
func TestClaimInvite_NoGiftGrantNeverResolvesSpace(t *testing.T) {
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(nil)
	})
	SetInviteGiftSpaceResolver(func(facade.ContextWithUser) (coretypes.SpaceID, error) {
		t.Error("resolver must not be called")
		return "", errors.New("unexpected")
	})
	gift := &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500}

	t.Run("an invite without a gift", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-plain", 2, nil)
		claimed, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-plain"))
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1"}, claimed.Data.AcceptedByUserIDs)
	})

	t.Run("declining a gifted invite", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-decline", 2, gift)
		r := acceptInvite("i-decline")
		r.Operation = InviteClaimOperationDecline
		claimed, err := NewService(db).ClaimInvite(testUserCtx("u-1"), r)
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1"}, claimed.Data.DeclinedByUserIDs)
	})

	t.Run("a repeat acceptance by the same user", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-repeat", 2, gift)
		stored := NewInviteEntry("i-repeat")
		require.NoError(t, db.Get(context.Background(), stored.Record))
		stored.Data.AcceptedByUserIDs = []string{"u-1"}
		stored.Data.AcceptedCount = 1
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, stored.Record)
		}))
		claimed, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-repeat"))
		require.NoError(t, err)
		assert.Equal(t, 1, claimed.Data.AcceptedCount)
	})

	t.Run("a legacy gifted invite without a product", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-legacy", 2, gift)
		stored := NewInviteEntry("i-legacy")
		require.NoError(t, db.Get(context.Background(), stored.Record))
		stored.Data.Product = ""
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, stored.Record)
		}))
		claimed, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-legacy"))
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1"}, claimed.Data.AcceptedByUserIDs)
	})

	t.Run("a refused claim: wrong PIN", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-wrong-pin", 2, gift)
		r := acceptInvite("i-wrong-pin")
		r.Pin = "9999"
		_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), r)
		require.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
		requireNotAccepted(t, db, "i-wrong-pin")
	})

	t.Run("a refused claim: limit reached", func(t *testing.T) {
		SetInviteGiftGranter(noGrant(t))
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-full", 1, gift)
		stored := NewInviteEntry("i-full")
		require.NoError(t, db.Get(context.Background(), stored.Record))
		stored.Data.AcceptedByUserIDs = []string{"u-2"}
		stored.Data.AcceptedCount = 1
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, stored.Record)
		}))
		_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-full"))
		require.ErrorIs(t, err, ErrInviteLimitReached)
	})

	t.Run("a missing invite", func(t *testing.T) {
		_, err := NewService(sneatcoretesting.NewMemoryDB()).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-missing"))
		require.Error(t, err)
		assert.True(t, dalrecord.IsNotFound(err), "the claim transaction reports the missing invite: %v", err)
	})
}

func updateStoredInvite(t *testing.T, db dal.DB, id string, change func(inv *dbo4invitus.InviteDbo)) {
	t.Helper()
	stored := NewInviteEntry(id)
	require.NoError(t, db.Get(context.Background(), stored.Record))
	change(stored.Data)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, stored.Record)
	}))
}

// Codex review of 996451b, P2: the invite expires while the Personal Space is
// being resolved. The claim transaction checks expiry against the time of its
// own attempt, after it reads the invite, so the expired gift is never granted.
func TestClaimInvite_GiftInviteExpiringDuringResolutionIsRefused(t *testing.T) {
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(nil)
	})
	SetInviteGiftGranter(noGrant(t))
	db := sneatcoretesting.NewMemoryDB()
	seedGiftedInvite(t, db, "i-expiring", 2, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
	expires := time.Now().Add(200 * time.Millisecond)
	updateStoredInvite(t, db, "i-expiring", func(inv *dbo4invitus.InviteDbo) { inv.Expires = expires })
	SetInviteGiftSpaceResolver(func(facade.ContextWithUser) (coretypes.SpaceID, error) {
		// Hold the resolution until the invite has expired.
		time.Sleep(time.Until(expires) + 20*time.Millisecond)
		return "personal-u-1", nil
	})
	_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-expiring"))
	require.ErrorIs(t, err, ErrInviteExpired)
	requireNotAccepted(t, db, "i-expiring")
}

// Codex review of 996451b, P2 (accepted as intended, coordinator 2026-12-05):
// resolution may provision the accepter's Personal Space even when the claim
// is then refused. Here another user takes the last slot while the space is
// being resolved; the claim is refused with no gift and no acceptance.
func TestClaimInvite_LastSlotTakenDuringResolutionIsRefusedWithoutGift(t *testing.T) {
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetInviteGiftSpaceResolver(nil)
	})
	SetInviteGiftGranter(noGrant(t))
	db := sneatcoretesting.NewMemoryDB()
	seedGiftedInvite(t, db, "i-last-slot", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
	var resolved int
	SetInviteGiftSpaceResolver(func(facade.ContextWithUser) (coretypes.SpaceID, error) {
		resolved++
		updateStoredInvite(t, db, "i-last-slot", func(inv *dbo4invitus.InviteDbo) {
			inv.AcceptedByUserIDs = []string{"u-2"}
			inv.AcceptedCount = 1
		})
		return "personal-u-1", nil
	})
	_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), acceptInvite("i-last-slot"))
	require.ErrorIs(t, err, ErrInviteLimitReached)
	assert.Equal(t, 1, resolved, "the space was resolved (and may have been provisioned)")
	stored := NewInviteEntry("i-last-slot")
	require.NoError(t, db.Get(context.Background(), stored.Record))
	assert.Equal(t, []string{"u-2"}, stored.Data.AcceptedByUserIDs)
	assert.Equal(t, 1, stored.Data.AcceptedCount)
}
