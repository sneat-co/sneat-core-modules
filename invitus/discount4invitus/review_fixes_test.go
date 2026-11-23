package discount4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPeekFirstDiscount_IsReadOnly(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	claim := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	st, err := e.svc.PeekFirstDiscount(e.ctx, amastage, "u-bob", voucher)
	require.NoError(t, err)
	require.NoError(t, st.Check(t0))
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		assert.ErrorIs(t, e.svc.ReserveFirstDiscount(ctx, tx, st, claim), ErrPeekedState)
		assert.ErrorIs(t, e.svc.ConsumeFirstDiscount(ctx, tx, st, claim, t0), ErrPeekedState)
		assert.ErrorIs(t, e.svc.ReleaseFirstDiscount(ctx, tx, st, claim, t0), ErrPeekedState)
		assert.ErrorIs(t, e.svc.MarkFirstPurchase(ctx, tx, st, t0), ErrPeekedState)
		return nil
	}))
	_, err = e.svc.PeekFirstDiscount(noDBCtx(), amastage, "u-bob", voucher)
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
		"after voucher expires": time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC),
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
	// A hold may end at the voucher's exclusive end (Expires + 1s), not after it.
	soon := e.mintVoucherExpiring("u-amy", t0.Add(time.Hour))
	atEnd := claimFor(kindVoucher, soon, "u-amy", "u-bob", "ch-end", t0)
	atEnd.ExpiresAt = t0.Add(time.Hour + time.Second)
	pastEnd := atEnd
	pastEnd.ExpiresAt = atEnd.ExpiresAt.Add(time.Nanosecond)
	_, err := e.reserve("u-bob", soon, pastEnd)
	assert.ErrorIs(t, err, ErrClaimMismatch, "a hold past the voucher's end")
	_, err = e.reserve("u-bob", soon, atEnd)
	require.NoError(t, err, "a hold up to the voucher's end")
	_, err = e.release("u-bob", soon, atEnd, t0)
	require.NoError(t, err)
	// Eligibility is judged at the service clock, not at a stale ReservedAt.
	e.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	stale := claimFor(kindVoucher, voucher, "u-ann", "u-dee", "ch1", t0)
	_, err = e.reserve("u-dee", voucher, stale)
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
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), amastage, voucher)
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
	inv.Expires = t0.Add(-time.Second)
	e.seed(voucher, inv)
	got, err := e.svc.ListAMAStageDiscounts(e.ctx, "u-ann")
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
		Invite: &dbo4invitus.InviteDbo{FromUserID: "u-ann", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeAMAStageVoucher}}
	assert.ErrorIs(t, st.Check(t0), ErrDiscountExpired)
	code := st
	code.Kind = kindCode
	code.Invite = &dbo4invitus.InviteDbo{FromUserID: "u-ann", Status: dbo4invitus.InviteStatusPending, TargetType: dbo4invitus.TargetTypeAMAStageDiscountCode}
	assert.NoError(t, code.Check(t0), "a code has no expiry")
}

func (e *env) writeUserRecord(uid string, rec referral4invitus.Record) {
	e.t.Helper()
	require.NoError(e.t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return referral4invitus.NewStore().WriteTx(ctx, tx, uid, amastage, rec)
	}))
}

// settle consumes the claim and fixes the referrer in one transaction.
func (e *env) settle(payer, codeID string, c dbo4invitus.DiscountClaim) error {
	_, err := e.step(payer, codeID, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		if err := e.svc.ConsumeFirstDiscount(ctx, tx, st, c, t0.Add(time.Minute)); err != nil {
			return err
		}
		return e.svc.FixReferrerFromDiscount(ctx, tx, st, c, t0.Add(time.Minute))
	})
	return err
}

func TestFixReferrerFromDiscount(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	code := e.createCode("u-cara", "youtube")

	t.Run("no record: voucher inviter is fixed", func(t *testing.T) {
		c := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
		_, err := e.reserve("u-bob", voucher, c)
		require.NoError(t, err)
		require.NoError(t, e.settle("u-bob", voucher, c))
		rec := e.userRecord("u-bob")
		require.NotNil(t, rec.Fixed)
		assert.Equal(t, "u-ann", rec.Fixed.ReferrerID)
		assert.Equal(t, voucher, rec.Fixed.Code)
		assert.Equal(t, referral4invitus.DiscountSource, rec.Fixed.Source)
		assert.Equal(t, dbo4invitus.DiscountClaimConsumed, rec.DiscountClaim.Status, "the consume is kept")
	})
	t.Run("fixed none: code creator is fixed with its source", func(t *testing.T) {
		e.writeUserRecord("u-dan", referral4invitus.Record{FixedAt: t0.Add(-time.Hour)})
		c := claimFor(kindCode, code, "u-cara", "u-dan", "ch2", t0)
		_, err := e.reserve("u-dan", code, c)
		require.NoError(t, err)
		require.NoError(t, e.settle("u-dan", code, c))
		rec := e.userRecord("u-dan")
		require.NotNil(t, rec.Fixed)
		assert.Equal(t, "u-cara", rec.Fixed.ReferrerID)
		assert.Equal(t, "youtube", rec.Fixed.Source)
	})
	t.Run("already fixed: no-op", func(t *testing.T) {
		fixed := referral4invitus.Candidate{Kind: referral4invitus.CandidateJoin, ReferrerID: "u-joe", Source: referral4invitus.JoinSource, At: t0}
		e.writeUserRecord("u-fay", referral4invitus.Record{FixedAt: t0, Fixed: &fixed})
		c := claimFor(kindCode, code, "u-cara", "u-fay", "ch3", t0)
		_, err := e.reserve("u-fay", code, c)
		require.NoError(t, err)
		require.NoError(t, e.settle("u-fay", code, c))
		assert.Equal(t, "u-joe", e.userRecord("u-fay").Fixed.ReferrerID)
	})
	t.Run("not consumed: refused; a replay is idempotent", func(t *testing.T) {
		c := claimFor(kindCode, code, "u-cara", "u-gil", "ch4", t0)
		_, err := e.reserve("u-gil", code, c)
		require.NoError(t, err)
		fix := func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
			return e.svc.FixReferrerFromDiscount(ctx, tx, st, c, t0)
		}
		_, err = e.step("u-gil", code, fix)
		assert.ErrorIs(t, err, ErrClaimNotConsumed, "reserved only")
		require.NoError(t, e.settle("u-gil", code, c))
		_, err = e.step("u-gil", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
			if err := e.svc.ConsumeFirstDiscount(ctx, tx, st, c, t0); err != nil { // a no-op: already consumed
				return err
			}
			return fix(ctx, tx, st)
		})
		assert.NoError(t, err, "a replayed settlement succeeds")
		assert.Equal(t, "u-cara", e.userRecord("u-gil").Fixed.ReferrerID, "and keeps the first fix")
		other := c
		other.ChargeRef = "ch-other"
		_, err = e.step("u-gil", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
			return e.svc.FixReferrerFromDiscount(ctx, tx, st, other, t0)
		})
		assert.ErrorIs(t, err, ErrClaimNotConsumed, "another charge")
	})
	t.Run("self, empty referrer, mismatch, peeked", func(t *testing.T) {
		self := claimFor(kindCode, code, "u-cara", "u-hal", "ch5", t0)
		stored := self
		st := &FirstDiscountState{Kind: kindCode, CodeID: code, PayerUserID: "u-hal"}
		stored.Status, stored.ConsumedAt = dbo4invitus.DiscountClaimConsumed, &t0
		st.User.DiscountClaim = &stored
		stored.ReferrerUserID = "u-hal"
		assert.NoError(t, e.svc.FixReferrerFromDiscount(e.ctx, nil, st, self, t0), "a self referral is dropped")
		assert.Nil(t, st.User.Fixed)
		stored.ReferrerUserID = ""
		assert.ErrorIs(t, e.svc.FixReferrerFromDiscount(e.ctx, nil, st, self, t0), ErrClaimMismatch)
		assert.ErrorIs(t, e.svc.FixReferrerFromDiscount(e.ctx, nil, st, claimFor(kindVoucher, voucher, "u-ann", "u-hal", "ch5", t0), t0), ErrClaimMismatch)
		st.peeked = true
		assert.ErrorIs(t, e.svc.FixReferrerFromDiscount(e.ctx, nil, st, self, t0), ErrPeekedState)
	})
	t.Run("write failure", func(t *testing.T) {
		c := claimFor(kindCode, code, "u-cara", "u-ivy", "ch6", t0)
		_, err := e.reserve("u-ivy", code, c)
		require.NoError(t, err)
		_, err = e.step("u-ivy", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
			if err := e.svc.ConsumeFirstDiscount(ctx, tx, st, c, t0); err != nil {
				return err
			}
			e.f.set = failOn("users")
			defer func() { e.f.set = nil }()
			return e.svc.FixReferrerFromDiscount(ctx, tx, st, c, t0)
		})
		assert.ErrorIs(t, err, errBoom)
	})
}

func TestFixReferrerFromDiscount_MutualReferralIsDropped(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	// Cara was referred by Bob: Bob using Cara's code must not fix Cara.
	byBob := referral4invitus.Candidate{Kind: referral4invitus.CandidateJoin, ReferrerID: "u-bob", Source: referral4invitus.JoinSource, At: t0}
	e.writeUserRecord("u-cara", referral4invitus.Record{FixedAt: t0, Fixed: &byBob})
	c := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", code, c)
	require.NoError(t, err)
	require.NoError(t, e.settle("u-bob", code, c), "a mutual referral is a no-op, not an error")
	rec := e.userRecord("u-bob")
	assert.Nil(t, rec.Fixed)
	assert.Equal(t, dbo4invitus.DiscountClaimConsumed, rec.DiscountClaim.Status, "the consume stands")

	// Another referrer of Cara does not block it.
	byJoe := byBob
	byJoe.ReferrerID = "u-joe"
	e.writeUserRecord("u-cara", referral4invitus.Record{FixedAt: t0, Fixed: &byJoe})
	d := claimFor(kindCode, code, "u-cara", "u-dan", "ch2", t0)
	_, err = e.reserve("u-dan", code, d)
	require.NoError(t, err)
	require.NoError(t, e.settle("u-dan", code, d))
	assert.Equal(t, "u-cara", e.userRecord("u-dan").Fixed.ReferrerID)

	e.f.get = failOn("users/u-cara")
	_, err = e.step("u-eve", code, func(context.Context, dal.ReadwriteTransaction, *FirstDiscountState) error { return nil })
	assert.ErrorIs(t, err, errBoom)
}

func TestSettlementAndFixPoint_ShareOneRecord(t *testing.T) {
	cfg := referral4invitus.Config{IDKey: testKey, Products: []string{amastage}, Store: referral4invitus.NewStore()}
	fixPoint, err := referral4invitus.NewFixPoint(cfg)
	require.NoError(t, err)
	for _, fixPointWritesFirst := range []bool{true, false} {
		e := newEnv(t)
		code := e.createCode("u-cara", "youtube")
		c := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
		_, err := e.reserve("u-bob", code, c)
		require.NoError(t, err)
		at := t0.Add(time.Minute)
		_, err = e.step("u-bob", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
			fix, err := st.RunFixPoint(ctx, tx, fixPoint, nil, at) // fixes "none": no codes
			if err != nil {
				return err
			}
			// The host calls the writer with its plain ctx: the shared
			// record is bound into the writer, not looked up from ctx.
			sctx := context.Background()
			settle := func() error {
				if err := e.svc.ConsumeFirstDiscount(ctx, tx, st, c, at); err != nil {
					return err
				}
				return e.svc.FixReferrerFromDiscount(ctx, tx, st, c, at)
			}
			if fixPointWritesFirst {
				if err := fix(sctx, tx); err != nil {
					return err
				}
				return settle()
			}
			if err := settle(); err != nil {
				return err
			}
			return fix(sctx, tx)
		})
		require.NoError(t, err)
		rec := e.userRecord("u-bob")
		assert.Equal(t, dbo4invitus.DiscountClaimConsumed, rec.DiscountClaim.Status, "first=%v: consume kept", fixPointWritesFirst)
		assert.NotNil(t, rec.FirstPurchaseAt, "first=%v", fixPointWritesFirst)
		require.NotNil(t, rec.Fixed, "first=%v", fixPointWritesFirst)
		assert.Equal(t, "u-cara", rec.Fixed.ReferrerID, "first=%v: referrer kept", fixPointWritesFirst)
		assert.False(t, rec.FixedAt.IsZero())
	}
}

func TestSameCharge_ComparesPayer(t *testing.T) {
	a := claimFor(kindVoucher, "V7K2QX9MPA", "u-ann", "u-x", "1", t0)
	b := a
	b.PayerUserID = "u-y"
	assert.True(t, sameCharge(&a, a))
	assert.False(t, sameCharge(&a, b), "the same chargeRef of another payer is another charge")
}

func TestCountCodeClaims_ExpiredHolds(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	bob := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0) // expires 10:30
	dan := claimFor(kindCode, code, "u-cara", "u-dan", "ch2", t0)
	eve := claimFor(kindCode, code, "u-cara", "u-eve", "ch3", t0)
	for _, c := range []dbo4invitus.DiscountClaim{bob, dan, eve} {
		_, err := e.reserve(c.PayerUserID, code, c)
		require.NoError(t, err)
	}
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Equal(t, 3, e.invite(code).ReservedCount)

	// The expiry count drops the abandoned holds.
	e.now = t0.Add(32 * time.Minute)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	inv := e.invite(code)
	assert.Zero(t, inv.ReservedCount)
	c := e.codeClaim(code, "u-bob")
	assert.Equal(t, dbo4invitus.CountedExpired, c.CountedStatus)
	assert.True(t, c.Counted)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Zero(t, e.invite(code).ReservedCount, "counting again changes nothing")

	// From expired: a late paid settlement adds an acceptance; a release adds nothing.
	_, err := e.consume("u-bob", code, bob, e.now)
	require.NoError(t, err)
	_, err = e.release("u-dan", code, dan, e.now)
	require.NoError(t, err)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	inv = e.invite(code)
	assert.Zero(t, inv.ReservedCount)
	assert.Equal(t, 1, inv.AcceptedCount)

	// A hold first counted after its expiry never adds to reservedCount.
	fay := claimFor(kindCode, code, "u-cara", "u-fay", "ch4", e.now)
	_, err = e.reserve("u-fay", code, fay)
	require.NoError(t, err)
	e.now = e.now.Add(time.Hour)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Zero(t, e.invite(code).ReservedCount)
	assert.Equal(t, dbo4invitus.CountedExpired, e.codeClaim(code, "u-fay").CountedStatus)
}

func TestCountCodeClaims_ExpiryPassErrorsAndLiveBatch(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	e.seedCodeClaims(code, CountBatchSize) // live holds, expiring at 10:30
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	// A full expiry batch of live holds changes nothing and stops.
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Equal(t, CountBatchSize, e.invite(code).ReservedCount)
	e.enqErr = errBoom
	e.seedCodeClaims(code, 1) // re-arms u-000 as uncounted
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour), "a failed expiry enqueue is logged only")
	e.svc.enqueue = nil
	e.svc.enqueueExpiries(e.ctx, code, map[string]time.Time{"k": t0})
}

func TestConsume_ReleasedHoldByPaidSettlement(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	bob := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, bob)
	require.NoError(t, err)
	_, err = e.release("u-bob", voucher, bob, t0)
	require.NoError(t, err)
	_, err = e.consume("u-bob", voucher, bob, t0.Add(time.Minute))
	require.NoError(t, err, "a verified payment consumes its released hold")
	inv := e.invite(voucher)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, inv.Status)
	assert.Equal(t, dbo4invitus.DiscountClaimConsumed, inv.DiscountClaim.Status)
	assert.Nil(t, inv.DiscountClaim.ReleasedAt)

	// Released, then taken by another payer: refused.
	v2 := e.svc.VoucherID(amastage, "u-ann", "2026-12")
	e.now = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	require.Equal(t, v2, e.mintVoucher("u-ann"))
	cal := claimFor(kindVoucher, v2, "u-ann", "u-cal", "ch2", e.now)
	_, err = e.reserve("u-cal", v2, cal)
	require.NoError(t, err)
	_, err = e.release("u-cal", v2, cal, e.now)
	require.NoError(t, err)
	_, err = e.reserve("u-dee", v2, claimFor(kindVoucher, v2, "u-ann", "u-dee", "ch3", e.now))
	require.NoError(t, err)
	_, err = e.consume("u-cal", v2, cal, e.now)
	assert.ErrorIs(t, err, ErrDiscountClaimTaken)

	// Copies that disagree are never consumed twice.
	st := &FirstDiscountState{Kind: kindVoucher, CodeID: v2, PayerUserID: "u-cal"}
	consumed := cal
	consumed.Status, consumed.ConsumedAt = dbo4invitus.DiscountClaimConsumed, &e.now
	reserved := cal
	st.User.DiscountClaim, st.Invite = &consumed, &dbo4invitus.InviteDbo{DiscountClaim: &reserved}
	assert.ErrorIs(t, e.svc.ConsumeFirstDiscount(e.ctx, nil, st, cal, e.now), ErrClaimConsumed)
	st.User.DiscountClaim, st.Invite.DiscountClaim = &reserved, &consumed
	assert.ErrorIs(t, e.svc.ConsumeFirstDiscount(e.ctx, nil, st, cal, e.now), ErrClaimConsumed)
}

// invalidInviteReader serves one stored invite for every invite key and
// nothing else, the way a hand-written or migrated doc could look.
type invalidInviteReader struct {
	dal.ReadSession
	invite dbo4invitus.InviteDbo
}

func (r invalidInviteReader) Get(_ context.Context, rec record.Record) error {
	if data, ok := rec.Data().(*dbo4invitus.InviteDbo); ok {
		*data = r.invite
		return nil
	}
	return record.ErrRecordNotFound
}

func TestReadFirstDiscountTx_InvalidInvite(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	bad := *e.invite(code)
	bad.TargetIDs = []string{"u-cara"} // no source
	_, err := e.svc.readState(e.ctx, invalidInviteReader{invite: bad}, amastage, "u-bob", code)
	assert.ErrorIs(t, err, ErrInvalidDiscountInvite, "refused before any use, never a panic")
}

func TestCheck_VoucherPendingLikeStatusIsEligible(t *testing.T) {
	st := FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob", Invite: &dbo4invitus.InviteDbo{
		FromUserID: "u-ann", Status: dbo4invitus.InviteStatusSent, TargetType: dbo4invitus.TargetTypeAMAStageVoucher, Expires: t0.Add(time.Hour)}}
	assert.NoError(t, st.Check(t0), "sent is pending-like, as for codes and the listing")
	st.Invite.Expires = t0 // the last whole usable second
	assert.NoError(t, st.Check(t0), "its last second is usable")
	assert.NoError(t, st.Check(t0.Add(time.Second-time.Nanosecond)), "through the whole second")
	assert.ErrorIs(t, st.Check(t0.Add(time.Second)), ErrDiscountExpired, "expired one second after Expires")
}

func TestRunFixPoint_RefusesAfterAWriteOrPeek(t *testing.T) {
	e := newEnv(t)
	cfg := referral4invitus.Config{IDKey: testKey, Products: []string{amastage}, Store: referral4invitus.NewStore()}
	fixPoint, err := referral4invitus.NewFixPoint(cfg)
	require.NoError(t, err)
	code := e.createCode("u-cara", "youtube")
	c := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
	_, err = e.step("u-bob", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		if err := e.svc.ReserveFirstDiscount(ctx, tx, st, c); err != nil {
			return err
		}
		_, err := st.RunFixPoint(ctx, tx, fixPoint, nil, t0)
		assert.ErrorIs(t, err, ErrFixPointAfterWrite)
		return nil
	})
	require.NoError(t, err)
	// A release that writes only the code claim also counts as a write.
	_, err = e.step("u-bob", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		st.User.DiscountClaim = nil // only the code claim is still this charge's
		if err := e.svc.ReleaseFirstDiscount(ctx, tx, st, c, t0); err != nil {
			return err
		}
		_, err := st.RunFixPoint(ctx, tx, fixPoint, nil, t0)
		assert.ErrorIs(t, err, ErrFixPointAfterWrite)
		return nil
	})
	require.NoError(t, err)
	st, err := e.svc.PeekFirstDiscount(e.ctx, amastage, "u-bob", code)
	require.NoError(t, err)
	_, err = st.RunFixPoint(e.ctx, nil, fixPoint, nil, t0)
	assert.ErrorIs(t, err, ErrPeekedState)
}

func TestCountCodeClaims_ExpiredHoldsBehindAFullPageOfLiveOnes(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	e.seedCodeClaims(code, CountBatchSize) // u-000..u-199, live until 10:30
	// u-zed sorts after every live hold and expires first.
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		c := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(kindCode, code, "u-cara", "u-zed", "ch-zed", t0)}
		c.ExpiresAt = t0.Add(time.Minute)
		return tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(code, "u-zed"), c))
	}))
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Equal(t, CountBatchSize+1, e.invite(code).ReservedCount)

	e.now = t0.Add(3 * time.Minute) // u-zed expired; the 200 before it are live
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Equal(t, CountBatchSize, e.invite(code).ReservedCount, "paged past the live holds")
	assert.Equal(t, dbo4invitus.CountedExpired, e.codeClaim(code, "u-zed").CountedStatus)

	// Past the budget the expired-hold pass enqueues a continuation.
	e.enqueued = nil
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, 0))
	assert.Equal(t, []string{"invitus-count-" + code + "-20261120-1003|1m5s"}, e.enqueued)
}

// mintVoucherExpiring mints uid's voucher and moves its end to expires.
func (e *env) mintVoucherExpiring(uid string, expires time.Time) string {
	e.t.Helper()
	id := e.mintVoucher(uid)
	inv := *e.invite(id)
	inv.Expires = expires
	e.seed(id, inv)
	return id
}
