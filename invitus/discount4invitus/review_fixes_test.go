package discount4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPeekFirstDiscount_IsReadOnly(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	claim := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	st, err := e.svc.PeekFirstDiscount(e.ctx, askstage, "u-bob", voucher)
	require.NoError(t, err)
	require.NoError(t, st.Check(t0))
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		assert.ErrorIs(t, e.svc.ReserveFirstDiscount(ctx, tx, st, claim), ErrPeekedState)
		assert.ErrorIs(t, e.svc.ConsumeFirstDiscount(ctx, tx, st, claim, t0), ErrPeekedState)
		assert.ErrorIs(t, e.svc.ReleaseFirstDiscount(ctx, tx, st, claim, t0), ErrPeekedState)
		assert.ErrorIs(t, e.svc.MarkFirstPurchase(ctx, tx, st, t0), ErrPeekedState)
		return nil
	}))
	_, err = e.svc.PeekFirstDiscount(noDBCtx(), askstage, "u-bob", voucher)
	assert.Error(t, err)
	_, err = e.svc.PeekFirstDiscount(e.ctx, "other", "u-bob", voucher)
	assert.ErrorIs(t, err, ErrUnknownProduct)
}

func TestReserve_ExpiryBounds(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann") // expires 2026-12-31T23:59:59Z
	for name, expires := range map[string]time.Time{
		"already expired":       t0,
		"beyond the max hold":   t0.Add(MaxReservationHold + time.Second),
		"after voucher expires": time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		c := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0.Add(-time.Hour))
		c.ExpiresAt = expires
		_, err := e.reserve("u-bob", voucher, c)
		assert.ErrorIs(t, err, ErrClaimMismatch, name)
	}
	// A hosted pack holds at least its order's CreatedAt + 24h (the Stripe
	// session lifetime), and the order is created after the reserve: up to
	// MaxReservationHold (26h) is accepted.
	for name, hold := range map[string]time.Duration{"pack": 24*time.Hour + time.Minute, "max": MaxReservationHold} {
		c := claimFor(kindVoucher, voucher, "u-ann", "u-"+name, "ch-"+name, t0)
		c.ExpiresAt = t0.Add(hold)
		_, err := e.reserve(c.PayerUserID, voucher, c)
		require.NoError(t, err, name)
		_, err = e.release(c.PayerUserID, voucher, c, t0)
		require.NoError(t, err, name)
	}
	// Eligibility is judged at the service clock, not at a stale ReservedAt.
	e.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	stale := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, stale)
	assert.ErrorIs(t, err, ErrDiscountExpired)
}

func TestReserve_StaleRetryAfterAnotherPayerTookTheVoucher(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	bob := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, bob)
	require.NoError(t, err)

	// Bob's hold expires unreleased; Dan takes the voucher.
	e.now = t0.Add(time.Hour)
	_, err = e.reserve("u-dan", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-dan", "ch2", e.now))
	require.NoError(t, err)
	// Bob's retry is not a no-op: the voucher is Dan's.
	retry := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", e.now)
	_, err = e.reserve("u-bob", voucher, retry)
	assert.ErrorIs(t, err, ErrVoucherUsed)
}

func TestReserve_ExpiredOwnHoldIsReservedAgain(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	_, err := e.reserve("u-bob", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0))
	require.NoError(t, err)
	e.now = t0.Add(time.Hour)
	again := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", e.now)
	_, err = e.reserve("u-bob", voucher, again)
	require.NoError(t, err)
	assert.True(t, e.invite(voucher).DiscountClaim.ExpiresAt.Equal(again.ExpiresAt), "the hold is renewed")
	assert.True(t, e.userRecord("u-bob").DiscountClaim.ExpiresAt.Equal(again.ExpiresAt))
}

func TestCode_ReserveRetryWithMissingCodeClaim(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	c := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
	_, err := e.step("u-bob", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		if err := e.svc.ReserveFirstDiscount(ctx, tx, st, c); err != nil {
			return err
		}
		st.CodeClaim = nil // as if D2c were lost
		assert.ErrorIs(t, e.svc.ReserveFirstDiscount(ctx, tx, st, c), ErrUserDiscountUsed)
		assert.ErrorIs(t, e.svc.ConsumeFirstDiscount(ctx, tx, st, c, t0), ErrDiscountClaimTaken)
		return nil
	})
	require.NoError(t, err)
}

func TestVoucher_LateConsumeAfterRevokeClearsRevoked(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	bob := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, bob)
	require.NoError(t, err)
	e.now = t0.Add(time.Hour)
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), askstage, voucher)
	require.NoError(t, err)
	_, err = e.consume("u-bob", voucher, bob, e.now)
	require.NoError(t, err)
	inv := e.invite(voucher)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, inv.Status)
	assert.True(t, inv.Revoked.IsZero())
}

func TestCountCodeClaims_AllDeltas(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	at := t0
	put := func(payer, status, counted string) {
		c := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(kindCode, code, "u-cara", payer, "ch-"+payer, t0), CountedStatus: counted}
		switch c.Status = status; status {
		case dbo4invitus.DiscountClaimConsumed:
			c.ConsumedAt = &at
		case dbo4invitus.DiscountClaimReleased:
			c.ReleasedAt = &at
		}
		require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(code, payer), c))
		}))
	}
	put("u-1", dbo4invitus.DiscountClaimReleased, "")                                // "" -> released: 0, 0
	put("u-2", dbo4invitus.DiscountClaimConsumed, "")                                // "" -> consumed: 0, +1
	put("u-3", dbo4invitus.DiscountClaimReserved, dbo4invitus.DiscountClaimReserved) // reserved -> reserved: 0, 0
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	inv := e.invite(code)
	assert.Zero(t, inv.ReservedCount)
	assert.Equal(t, 1, inv.AcceptedCount)

	// A counted reservation the counters never held is clamped at zero.
	put("u-4", dbo4invitus.DiscountClaimReleased, dbo4invitus.DiscountClaimReserved)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Zero(t, e.invite(code).ReservedCount)
	assert.True(t, e.codeClaim(code, "u-4").Counted)
}

func TestCode_ReserveRetryAndSelfUse(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	c := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", code, c)
	require.NoError(t, err)
	_, err = e.reserve("u-bob", code, c)
	assert.NoError(t, err, "an unchanged retry is a no-op")
	changed := c
	changed.SpaceID = "sp-other"
	_, err = e.reserve("u-bob", code, changed)
	assert.ErrorIs(t, err, ErrClaimMismatch, "a retry may not change the claim")

	_, err = e.reserve("u-cara", code, claimFor(kindCode, code, "u-cara", "u-cara", "ch2", t0))
	assert.ErrorIs(t, err, ErrSelfDiscount)
}

func TestCheck_LiveCodeClaimWithoutUserClaim(t *testing.T) {
	live := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(kindCode, "ASK7QX2P", "u-cara", "u-bob", "ch1", t0)}
	st := FirstDiscountState{Kind: kindCode, PayerUserID: "u-bob", CodeClaim: live,
		Invite: &dbo4invitus.InviteDbo{FromUserID: "u-cara", Status: dbo4invitus.InviteStatusPending}}
	assert.ErrorIs(t, st.Check(t0), ErrUserDiscountUsed)
}

func TestList_VoucherPastItsExpiryIsNotLeft(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	inv := *e.invite(voucher)
	inv.Expires = t0
	e.seed(voucher, inv)
	got, err := e.svc.ListAskStageDiscounts(e.ctx, "u-ann")
	require.NoError(t, err)
	assert.Equal(t, VoucherRevoked, got.Voucher.State)
}

func TestEnqueueCodeCount_NilState(t *testing.T) {
	e := newEnv(t)
	e.svc.EnqueueCodeCount(e.ctx, nil)
	assert.Empty(t, e.enqueued)
}

func TestReserve_RetryWithInvalidClaimIsRefused(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	c := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, c)
	require.NoError(t, err)
	invalid := c
	invalid.ConsumedAt = &t0 // a reserved claim has no consumedAt
	_, err = e.reserve("u-bob", voucher, invalid)
	assert.ErrorIs(t, err, ErrClaimMismatch)
}

func TestVoucherWithoutExpiry_IsExpiredEverywhere(t *testing.T) {
	st := FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob",
		Invite: &dbo4invitus.InviteDbo{FromUserID: "u-ann", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeAskStageVoucher}}
	assert.ErrorIs(t, st.Check(t0), ErrDiscountExpired)
	code := st
	code.Kind = kindCode
	code.Invite = &dbo4invitus.InviteDbo{FromUserID: "u-ann", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeAskStageDiscountCode}
	assert.NoError(t, code.Check(t0), "a code has no expiry")
}
