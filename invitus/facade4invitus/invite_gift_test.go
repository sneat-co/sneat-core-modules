package facade4invitus

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedGiftedInvite(t *testing.T, db dal.DB, id string, limit int, gift *dbo4invitus.InviteGift) {
	t.Helper()
	inv := &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}},
		},
		FromUserID: "u-from",
		Status:     dbo4invitus.InviteStatusSent,
		Pin:        "1234",
		Limit:      limit,
		TargetType: dbo4invitus.TargetTypeCMVoucher,
		TargetIDs:  []string{"v1", "1"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		Gift:       gift,
		Product:    "committedme",
	}
	require.NoError(t, inv.Validate())
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(id), inv))
	}))
}

// AC6: With no granter installed, accepting a gifted invite fails and writes nothing;
// accepting an invite without a gift is unaffected; declining a gifted invite is unaffected.
func TestClaimInvite_GiftFailClosedWithoutGranter(t *testing.T) {
	useTestGiftSpaceResolver(t)
	SetInviteGiftGranter(nil)
	t.Cleanup(func() { SetInviteGiftGranter(nil) })

	db := sneatcoretesting.NewMemoryDB()
	svc := NewService(db)
	seedGiftedInvite(t, db, "i-gifted", 1, &dbo4invitus.InviteGift{
		Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 1500, ExpiresDays: 90,
	})
	seedGiftedInvite(t, db, "i-plain", 1, nil)

	_, err := svc.ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-gifted", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, ErrInviteGiftGranterNotInstalled)

	stored := NewInviteEntry("i-gifted")
	require.NoError(t, db.Get(context.Background(), stored.Record))
	assert.Empty(t, stored.Data.AcceptedByUserIDs)
	assert.Zero(t, stored.Data.AcceptedCount)

	// Declining a gifted invite does not require a granter and never grants.
	declined, err := svc.ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-gifted", Pin: "1234"},
		Operation:     InviteClaimOperationDecline,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"u-1"}, declined.Data.DeclinedByUserIDs)
	assert.Equal(t, 1, declined.Data.DeclinedCount)

	// Non-gifted invite is unaffected when no granter is installed.
	plain, err := svc.ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-plain", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, plain.Data.AcceptedCount)
}

// AC7: A granter error leaves the invite unchanged (no acceptance recorded).
func TestClaimInvite_GiftGranterErrorLeavesInviteUnchanged(t *testing.T) {
	useTestGiftSpaceResolver(t)
	boom := errors.New("wallet full")
	SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
		return nil, boom
	})
	t.Cleanup(func() { SetInviteGiftGranter(nil) })

	db := sneatcoretesting.NewMemoryDB()
	svc := NewService(db)
	seedGiftedInvite(t, db, "i-err", 1, &dbo4invitus.InviteGift{
		Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 1500, ExpiresDays: 90,
	})

	_, err := svc.ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-err", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.ErrorIs(t, err, boom)

	stored := NewInviteEntry("i-err")
	require.NoError(t, db.Get(context.Background(), stored.Record))
	assert.Empty(t, stored.Data.AcceptedByUserIDs)
	assert.Zero(t, stored.Data.AcceptedCount)
}

// Verifies ExpiresAt calculation from claim time (nil when ExpiresDays == 0).
func TestClaimInviteTx_GiftExpiresAtCalculation(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	t.Cleanup(func() { SetInviteGiftGranter(nil) })

	t.Run("expiresDays > 0", func(t *testing.T) {
		var got contract4invitus.InviteGiftGrant
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
			got = g
			return nil, nil
		})
		inv := groupInvite()
		inv.Data.Product = "committedme"
		inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500, ExpiresDays: 90}
		var s steps
		_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 1), now, "u-1", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
		require.NoError(t, err)
		assert.Equal(t, "committedme", got.Product)
		assert.Equal(t, "u-1", got.UserID)
		assert.Equal(t, "mi_group", got.InviteID)
		assert.Equal(t, "EUR", got.Currency)
		assert.Equal(t, 1500, got.AmountMinor)
		require.NotNil(t, got.ExpiresAt)
		assert.Equal(t, now.Add(90*24*time.Hour), *got.ExpiresAt)
	})

	t.Run("expiresDays == 0 gives nil ExpiresAt", func(t *testing.T) {
		var got contract4invitus.InviteGiftGrant
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
			got = g
			return nil, nil
		})
		inv := groupInvite()
		inv.Data.Product = "committedme"
		inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 500, ExpiresDays: 0}
		var s steps
		_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 1), now, "u-1", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
		require.NoError(t, err)
		assert.Nil(t, got.ExpiresAt)
	})
}

// Verifies call order: prepareJoinInviteReferral (read) -> grantInviteGift -> tx.Set -> runJoinInviteReferral (write).
func TestClaimInviteTx_GiftOrderWithJoinReferral(t *testing.T) {
	var s steps
	SetJoinInviteReferralHook(s.hook(nil, nil))
	SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
		s = append(s, "gift")
		return func() { s = append(s, "afterCommit") }, nil
	})
	t.Cleanup(func() {
		SetJoinInviteReferralHook(nil)
		SetInviteGiftGranter(nil)
	})

	inv := groupInvite()
	inv.Data.Product = "committedme"
	inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500, ExpiresDays: 30}
	afterCommit, err := claimInviteTx(testUserCtx("newcomer"), setTx(t, &s, 1), time.Now(), "newcomer", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
	require.NoError(t, err)
	assert.Equal(t, steps{"prepare:inviter>newcomer", "gift", "set", "referral"}, s)
	require.NotNil(t, afterCommit)
	afterCommit()
	assert.Equal(t, steps{"prepare:inviter>newcomer", "gift", "set", "referral", "afterCommit"}, s)
}

type retryingClaimDB struct {
	dal.DB
	retriesRemaining int
	commitErr        error
}

func (db *retryingClaimDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	for {
		if db.retriesRemaining > 0 {
			db.retriesRemaining--
			// Run a discarded attempt against a throwaway tx (rollback via sentinel error).
			discardErr := errors.New("discarded retry attempt")
			_ = db.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
				if err := worker(c, tx); err != nil {
					return err
				}
				return discardErr
			}, options...)
			continue
		}
		if db.commitErr != nil {
			commitErr := db.commitErr
			return db.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
				if err := worker(c, tx); err != nil {
					return err
				}
				return commitErr
			}, options...)
		}
		return db.DB.RunReadwriteTransaction(ctx, worker, options...)
	}
}

// AC9: The after-commit function runs once after commit, never when the transaction fails,
// and on transaction retries only the committed attempt's after-commit function runs.
func TestClaimInvite_GiftAfterCommitOnlyAfterCommitAndRetrySafe(t *testing.T) {
	useTestGiftSpaceResolver(t)
	t.Cleanup(func() {
		SetInviteGiftGranter(nil)
		SetJoinInviteReferralHook(nil)
	})

	t.Run("runs once after commit", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-ok", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500, ExpiresDays: 90})
		var ran int
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
			return func() { ran++ }, nil
		})
		_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-ok", Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
		require.NoError(t, err)
		assert.Equal(t, 1, ran)
	})

	t.Run("never runs when commit fails", func(t *testing.T) {
		base := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, base, "i-fail-commit", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		commitErr := errors.New("commit failed")
		var ran int
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
			return func() { ran++ }, nil
		})
		_, err := NewService(&retryingClaimDB{DB: base, commitErr: commitErr}).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-fail-commit", Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
		require.ErrorIs(t, err, commitErr)
		assert.Zero(t, ran)
	})

	t.Run("on retry only committed attempt afterCommit runs", func(t *testing.T) {
		base := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, base, "i-retry", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		var attempt int
		var ran []int
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
			attempt++
			n := attempt
			return func() { ran = append(ran, n) }, nil
		})
		_, err := NewService(&retryingClaimDB{DB: base, retriesRemaining: 2}).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-retry", Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
		require.NoError(t, err)
		assert.Equal(t, 3, attempt)
		assert.Equal(t, []int{3}, ran, "only the committed attempt's afterCommit must run")
	})

	t.Run("on retry where committed attempt returns nil afterCommit, earlier attempt afterCommit is cleared", func(t *testing.T) {
		base := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, base, "i-retry-nil", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		var attempt int
		var ran []int
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
			attempt++
			n := attempt
			if n == 1 {
				return func() { ran = append(ran, n) }, nil
			}
			return nil, nil
		})
		_, err := NewService(&retryingClaimDB{DB: base, retriesRemaining: 1}).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-retry-nil", Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
		require.NoError(t, err)
		assert.Equal(t, 2, attempt)
		assert.Empty(t, ran)
	})

	t.Run("never runs when referral write fails after granter succeeded", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		seedGiftedInvite(t, db, "i-ref-fail", 1, &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500})
		var ran int
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
			return func() { ran++ }, nil
		})
		refErr := errors.New("referral write failed")
		SetJoinInviteReferralHook(func(context.Context, dal.ReadSession, dbo4invitus.InviteDbo, string, time.Time) (JoinInviteReferralWriter, error) {
			return func(context.Context, dal.ReadwriteTransaction) error { return refErr }, nil
		})
		_, err := NewService(db).ClaimInvite(testUserCtx("u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-ref-fail", Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
		require.ErrorIs(t, err, refErr)
		assert.Zero(t, ran)
	})
}

// AC10: CreateMassInviteWithID carries Gift through unchanged, and a reserved-ID
// replay with a different gift returns ErrReservedInviteConflict.
func TestCreateMassInviteWithID_GiftImmutableOnReplay(t *testing.T) {
	ctx, s, id, request := reservedInviteFixture(t)
	request.Invite.TargetType = dbo4invitus.TargetTypeCMVoucher
	request.Invite.TargetIDs = []string{"v1", "1"}
	request.Invite.Limit = 1
	request.Invite.Product = "committedme"
	request.Invite.Gift = &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
		ExpiresDays: 90,
	}

	first, err := s.CreateMassInviteWithID(ctx, id, request, remoteClientInfo)
	require.NoError(t, err)
	require.Equal(t, request.Invite.Gift, first.Invite.Data.Gift)

	// Equal replay (with a distinct InviteGift pointer holding identical values) succeeds.
	sameGiftReq := request
	sameGiftReq.Invite.Gift = &dbo4invitus.InviteGift{
		Currency:    dbo4invitus.InviteGiftCurrencyEUR,
		AmountMinor: 1500,
		ExpiresDays: 90,
	}
	replay, err := s.CreateMassInviteWithID(ctx, id, sameGiftReq, remoteClientInfo)
	require.NoError(t, err)
	assert.Equal(t, id, replay.Invite.ID)
	assert.Equal(t, first.Invite.Data.Gift, replay.Invite.Data.Gift)

	baseline := NewMassInviteEntry(id)
	require.NoError(t, s.db.Get(ctx, baseline.Record))
	before := *baseline.Data

	conflicts := map[string]*dbo4invitus.InviteGift{
		"different amount":      {Currency: "EUR", AmountMinor: 2000, ExpiresDays: 90},
		"different expiresDays": {Currency: "EUR", AmountMinor: 1500, ExpiresDays: 30},
		"no expiry":             {Currency: "EUR", AmountMinor: 1500, ExpiresDays: 0},
		"gift removed":          nil,
	}
	// The product is part of the binding: a replay naming another product conflicts.
	otherProduct := request
	otherProduct.Invite.Product = "qnastage"
	_, err = s.CreateMassInviteWithID(ctx, id, otherProduct, remoteClientInfo)
	require.ErrorIs(t, err, ErrReservedInviteConflict)

	for name, gift := range conflicts {
		t.Run(name, func(t *testing.T) {
			changed := request
			changed.Invite.Gift = gift
			resp, err := s.CreateMassInviteWithID(ctx, id, changed, remoteClientInfo)
			require.ErrorIs(t, err, ErrReservedInviteConflict)
			assert.Empty(t, resp.Invite.ID)
			loaded := NewMassInviteEntry(id)
			require.NoError(t, s.db.Get(ctx, loaded.Record))
			assert.True(t, reflect.DeepEqual(before, *loaded.Data))
		})
	}

	// Adding a gift to a previously non-gifted reserved invite is also a conflict.
	t.Run("gift added to non-gifted invite", func(t *testing.T) {
		id2, err := NewMassInviteID()
		require.NoError(t, err)
		noGift := request
		noGift.Invite.Gift = nil
		_, err = s.CreateMassInviteWithID(ctx, id2, noGift, remoteClientInfo)
		require.NoError(t, err)
		withGift := request
		withGift.Invite.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500, ExpiresDays: 90}
		_, err = s.CreateMassInviteWithID(ctx, id2, withGift, remoteClientInfo)
		require.ErrorIs(t, err, ErrReservedInviteConflict)
	})

	// Public CreateMassInvite (no reserved ID) can never attach a gift.
	t.Run("public CreateMassInvite refuses gifted invite", func(t *testing.T) {
		_, err := s.CreateMassInvite(ctx, request, remoteClientInfo)
		require.Error(t, err)
	})
}

// Astra r1: a mass invite whose overall status is accepted while capacity
// remains still grants each new claimant, and still fails closed without a granter.
func TestClaimInvite_GiftOnAcceptedStatusMassInviteWithCapacity(t *testing.T) {
	useTestGiftSpaceResolver(t)
	seedAccepted := func(t *testing.T, db dal.DB, id string) {
		t.Helper()
		seedGiftedInvite(t, db, id, 3, &dbo4invitus.InviteGift{Currency: dbo4invitus.InviteGiftCurrencyEUR, AmountMinor: 1500})
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			inv := NewInviteEntry(id)
			if err := tx.Get(ctx, inv.Record); err != nil {
				return err
			}
			inv.Data.Status = dbo4invitus.InviteStatusAccepted
			inv.Data.AcceptedByUserIDs = []string{"u-1"}
			inv.Data.AcceptedCount = 1
			return tx.Set(ctx, inv.Record)
		}))
	}
	accept := func(svc *Service, userID, inviteID string) (InviteEntry, error) {
		return svc.ClaimInvite(testUserCtx(userID), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: inviteID, Pin: "1234"},
			Operation:     InviteClaimOperationAccept,
		})
	}

	t.Run("granter_installed", func(t *testing.T) {
		var grants []contract4invitus.InviteGiftGrant
		SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
			grants = append(grants, g)
			return nil, nil
		})
		t.Cleanup(func() { SetInviteGiftGranter(nil) })
		db := sneatcoretesting.NewMemoryDB()
		svc := NewService(db)
		seedAccepted(t, db, "i-acc")

		got, err := accept(svc, "u-2", "i-acc")
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1", "u-2"}, got.Data.AcceptedByUserIDs)
		require.Len(t, grants, 1)
		assert.Equal(t, "u-2", grants[0].UserID)
		assert.Equal(t, "i-acc", grants[0].InviteID)

		// The earlier claimant repeating the accept is not granted again.
		_, err = accept(svc, "u-1", "i-acc")
		require.NoError(t, err)
		assert.Len(t, grants, 1)
	})

	t.Run("no_granter", func(t *testing.T) {
		SetInviteGiftGranter(nil)
		db := sneatcoretesting.NewMemoryDB()
		svc := NewService(db)
		seedAccepted(t, db, "i-acc2")

		_, err := accept(svc, "u-2", "i-acc2")
		require.ErrorIs(t, err, ErrInviteGiftGranterNotInstalled)
		stored := NewInviteEntry("i-acc2")
		require.NoError(t, db.Get(context.Background(), stored.Record))
		assert.Equal(t, []string{"u-1"}, stored.Data.AcceptedByUserIDs)
		assert.Equal(t, 1, stored.Data.AcceptedCount)
	})
}

// Fable r1 m1: a gift on a non-mass invite (a damaged record; Validate refuses
// it) fails the accept instead of being skipped silently, and writes nothing.
func TestClaimInviteTx_GiftOnNonMassInviteRefused(t *testing.T) {
	SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, _ contract4invitus.InviteGiftGrant) (func(), error) {
		t.Fatal("granter must not be called")
		return nil, nil
	})
	t.Cleanup(func() { SetInviteGiftGranter(nil) })
	inv := groupInvite()
	inv.Data.Type = dbo4invitus.InviteTypePersonal
	inv.Data.Product = "committedme"
	inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 1500}
	var s steps
	_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 0), time.Now(), "u-1", "", inv, accept(InviteClaimOperationAccept))
	require.ErrorIs(t, err, ErrInviteGiftOnNonMassInvite)
	assert.Empty(t, s)
}

// A gift is credited to the product named on the invite, whatever its type.
func TestClaimInviteTx_GiftProductComesFromTheInvite(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	t.Cleanup(func() { SetInviteGiftGranter(nil) })
	var got contract4invitus.InviteGiftGrant
	calls := 0
	SetInviteGiftGranter(func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, g contract4invitus.InviteGiftGrant) (func(), error) {
		got, calls = g, calls+1
		return nil, nil
	})
	for _, product := range []string{"committedme", "qnastage"} {
		inv := groupInvite() // one type, two products
		inv.Data.Product = product
		inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 100}
		var s steps
		_, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 1), now, "u-1", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
		require.NoError(t, err)
		assert.Equal(t, product, got.Product)
	}
	assert.Equal(t, 2, calls)

	// A legacy invite (no product) is accepted and carries no gift, even with
	// no granter installed.
	SetInviteGiftGranter(nil)
	inv := groupInvite()
	inv.Data.Gift = &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 100}
	var s steps
	afterCommit, err := claimInviteTx(testUserCtx("u-1"), setTx(t, &s, 1), now, "u-1", testGiftSpaceID, inv, accept(InviteClaimOperationAccept))
	require.NoError(t, err)
	assert.Nil(t, afterCommit)
	assert.Equal(t, steps{"set"}, s)
	assert.Equal(t, 2, calls, "no gift for a legacy invite")
}

// A gifted invite without a product is refused at creation.
func TestCreateMassInviteRequest_GiftNeedsProduct(t *testing.T) {
	req := CreateMassInviteRequest{Invite: dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link"},
		Gift:       &dbo4invitus.InviteGift{Currency: "EUR", AmountMinor: 100},
	}}
	err := req.Validate()
	require.ErrorIs(t, err, ErrInviteGiftNeedsProduct)
	req.Invite.Product = "committedme"
	require.NotErrorIs(t, req.Validate(), ErrInviteGiftNeedsProduct)
}

// testGiftSpaceID is the Personal Space a claim test prepares for a gift.
const testGiftSpaceID coretypes.SpaceID = "personal-test"

// useTestGiftSpaceResolver installs a resolver that prepares testGiftSpaceID
// for the claiming user, as the core composition root does with
// facade4auth.ResolvePersonalSpace.
func useTestGiftSpaceResolver(t *testing.T) {
	t.Helper()
	SetInviteGiftSpaceResolver(func(facade.ContextWithUser) (coretypes.SpaceID, error) {
		return testGiftSpaceID, nil
	})
	t.Cleanup(func() { SetInviteGiftSpaceResolver(nil) })
}
