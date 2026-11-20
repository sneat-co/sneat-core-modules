package discount4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	kindVoucher = dbo4invitus.DiscountKindVoucher
	kindCode    = dbo4invitus.DiscountKindCode
)

func (e *env) userRecord(uid string) referral4invitus.Record {
	e.t.Helper()
	var rec referral4invitus.Record
	require.NoError(e.t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		rec, err = referral4invitus.NewStore().ReadTx(ctx, tx, uid, askstage)
		return err
	}))
	return rec
}

func TestVoucher_ReserveConsume(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	claim := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)

	st := e.read("u-bob", voucher)
	require.NoError(t, st.Check(t0))
	assert.Equal(t, kindVoucher, st.Kind)
	assert.Equal(t, "u-ann", st.ReferrerUserID())

	st, err := e.reserve("u-bob", voucher, claim)
	require.NoError(t, err)
	assert.False(t, st.countDue, "a voucher needs no count")
	assert.Equal(t, dbo4invitus.DiscountClaimReserved, e.invite(voucher).DiscountClaim.Status)
	assert.Equal(t, "ch1", e.userRecord("u-bob").DiscountClaim.ChargeRef)
	_, err = e.reserve("u-bob", voucher, claim)
	assert.NoError(t, err, "a retry of the same charge is a no-op")

	// A second payer can not use the held voucher.
	_, err = e.reserve("u-dan", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-dan", "ch2", t0))
	assert.ErrorIs(t, err, ErrVoucherUsed)

	at := t0.Add(time.Minute)
	_, err = e.step("u-bob", voucher, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		if err := e.svc.ConsumeFirstDiscount(ctx, tx, st, claim, at); err != nil {
			return err
		}
		return e.svc.MarkFirstPurchase(ctx, tx, st, at.Add(time.Second)) // already set by Consume
	})
	require.NoError(t, err)
	inv := e.invite(voucher)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, inv.Status)
	assert.Equal(t, []string{"u-bob"}, inv.AcceptedByUserIDs)
	assert.Equal(t, 1, inv.AcceptedCount)
	assert.Equal(t, dbo4invitus.DiscountClaimConsumed, inv.DiscountClaim.Status)
	rec := e.userRecord("u-bob")
	assert.Equal(t, dbo4invitus.DiscountClaimConsumed, rec.DiscountClaim.Status)
	assert.True(t, rec.FirstPurchaseAt.Equal(at))

	_, err = e.consume("u-bob", voucher, claim, at)
	assert.NoError(t, err, "consuming again is a no-op")
	_, err = e.release("u-bob", voucher, claim, at)
	assert.ErrorIs(t, err, ErrClaimConsumed)
	_, err = e.reserve("u-bob", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch9", t0))
	assert.ErrorIs(t, err, ErrAlreadyPurchased)
}

func TestVoucher_AcceptedByPayerAlreadyListed(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	claim := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, claim)
	require.NoError(t, err)
	inv := *e.invite(voucher)
	inv.AcceptedByUserIDs = []string{"u-bob"}
	e.seed(voucher, inv)
	_, err = e.consume("u-bob", voucher, claim, t0)
	require.NoError(t, err)
	assert.Equal(t, []string{"u-bob"}, e.invite(voucher).AcceptedByUserIDs)
}

func TestVoucher_ReleaseThenReuse(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	claim := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-bob", voucher, claim)
	require.NoError(t, err)

	other := claim
	other.ChargeRef = "ch-other"
	_, err = e.release("u-bob", voucher, other, t0)
	assert.NoError(t, err, "another charge's release leaves the claim alone")
	assert.Equal(t, dbo4invitus.DiscountClaimReserved, e.invite(voucher).DiscountClaim.Status)
	_, err = e.consume("u-bob", voucher, other, t0)
	assert.ErrorIs(t, err, ErrClaimNotFound)

	at := t0.Add(time.Minute)
	_, err = e.release("u-bob", voucher, claim, at)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.DiscountClaimReleased, e.invite(voucher).DiscountClaim.Status)
	assert.Equal(t, dbo4invitus.DiscountClaimReleased, e.userRecord("u-bob").DiscountClaim.Status)
	_, err = e.release("u-bob", voucher, claim, at)
	assert.NoError(t, err, "releasing again is a no-op")
	_, err = e.reserve("u-bob", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", at))
	assert.ErrorIs(t, err, ErrClaimReleased, "a released hold is not re-armed")

	// The released voucher is free for another payer.
	dan := claimFor(kindVoucher, voucher, "u-ann", "u-dan", "ch2", at)
	_, err = e.reserve("u-dan", voucher, dan)
	require.NoError(t, err)
	// Bob's stale claim can not be consumed over Dan's.
	stale := *e.invite(voucher)
	e.seed(voucher, stale)
	bobRec := e.userRecord("u-bob")
	bobRec.DiscountClaim.Status, bobRec.DiscountClaim.ReleasedAt = dbo4invitus.DiscountClaimReserved, nil
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return referral4invitus.NewStore().WriteTx(ctx, tx, "u-bob", askstage, bobRec)
	}))
	_, err = e.consume("u-bob", voucher, claim, at)
	assert.ErrorIs(t, err, ErrDiscountClaimTaken)
	// Releasing Bob's charge releases Bob's record only.
	_, err = e.release("u-bob", voucher, claim, at)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.DiscountClaimReserved, e.invite(voucher).DiscountClaim.Status)
}

func TestCode_ReserveConsumeReleaseAndCount(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	bob := claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0)
	dan := claimFor(kindCode, code, "u-cara", "u-dan", "ch2", t0)

	st, err := e.reserve("u-bob", code, bob)
	require.NoError(t, err)
	assert.True(t, st.countDue)
	before := *e.invite(code)
	assert.Zero(t, before.ReservedCount, "a checkout never writes the code invite")
	c := e.codeClaim(code, "u-bob")
	assert.False(t, c.Counted)
	assert.Equal(t, "", c.CountedStatus)

	e.now = time.Date(2026, 11, 20, 12, 0, 30, 0, time.UTC)
	e.svc.EnqueueCodeCount(e.ctx, st)
	assert.Equal(t, []string{"invitus-count-" + code + "-20261120-1200|35s"}, e.enqueued)
	assert.False(t, st.countDue)
	e.svc.EnqueueCodeCount(e.ctx, st)
	assert.Len(t, e.enqueued, 1, "nothing due, nothing enqueued")
	e.now = t0

	_, err = e.reserve("u-dan", code, dan)
	require.NoError(t, err)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Minute))
	inv := e.invite(code)
	assert.Equal(t, 2, inv.ReservedCount)
	assert.Zero(t, inv.AcceptedCount)
	c = e.codeClaim(code, "u-bob")
	assert.True(t, c.Counted)
	assert.Equal(t, dbo4invitus.DiscountClaimReserved, c.CountedStatus)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Minute))
	assert.Equal(t, 2, e.invite(code).ReservedCount, "counting again changes nothing")

	_, err = e.consume("u-bob", code, bob, t0.Add(time.Minute))
	require.NoError(t, err)
	_, err = e.release("u-dan", code, dan, t0.Add(time.Minute))
	require.NoError(t, err)
	_, err = e.release("u-dan", code, dan, t0.Add(time.Minute))
	require.NoError(t, err, "released again is a no-op")
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Minute))
	inv = e.invite(code)
	assert.Zero(t, inv.ReservedCount)
	assert.Equal(t, 1, inv.AcceptedCount)

	// Dan re-reserves the code after the release: the new claim keeps the
	// counted status, so the count adds it once.
	dan2 := claimFor(kindCode, code, "u-cara", "u-dan", "ch3", t0.Add(2*time.Minute))
	_, err = e.reserve("u-dan", code, dan2)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.DiscountClaimReleased, e.codeClaim(code, "u-dan").CountedStatus)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Minute))
	assert.Equal(t, 1, e.invite(code).ReservedCount)

	// The code claim of another charge blocks consuming this one.
	_, err = e.consume("u-dan", code, dan, t0)
	assert.ErrorIs(t, err, ErrClaimNotFound)
}

func TestCheck_Refusals(t *testing.T) {
	voucherInvite := func() *dbo4invitus.InviteDbo {
		return &dbo4invitus.InviteDbo{FromUserID: "u-ann", Status: dbo4invitus.InviteStatusPending, Expires: t0.Add(time.Hour)}
	}
	live := claimFor(kindVoucher, "V", "u-ann", "u-x", "c", t0)
	at := t0
	cases := map[string]struct {
		st   FirstDiscountState
		want error
	}{
		"purchased":  {FirstDiscountState{User: referral4invitus.Record{FirstPurchaseAt: &at}}, ErrAlreadyPurchased},
		"user claim": {FirstDiscountState{User: referral4invitus.Record{DiscountClaim: &live}}, ErrUserDiscountUsed},
		"no invite":  {FirstDiscountState{}, ErrDiscountNotFound},
		"wrong type": {FirstDiscountState{Invite: voucherInvite()}, ErrWrongTargetType},
		"self":       {FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-ann", Invite: voucherInvite()}, ErrSelfDiscount},
		"revoked": {FirstDiscountState{Kind: kindCode, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.Status = dbo4invitus.InviteStatusRevoked
			return v
		}()}, ErrDiscountRevoked},
		"expired status": {FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.Status = dbo4invitus.InviteStatusExpired
			return v
		}()}, ErrDiscountExpired},
		"past expires": {FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.Expires = t0.Add(-time.Second)
			return v
		}()}, ErrDiscountExpired},
		"voucher accepted": {FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.Status = dbo4invitus.InviteStatusAccepted
			return v
		}()}, ErrVoucherUsed},
		"voucher held": {FirstDiscountState{Kind: kindVoucher, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.DiscountClaim = &live
			return v
		}()}, ErrVoucherUsed},
		"code declined": {FirstDiscountState{Kind: kindCode, PayerUserID: "u-bob", Invite: func() *dbo4invitus.InviteDbo {
			v := voucherInvite()
			v.Status = dbo4invitus.InviteStatusDeclined
			return v
		}()}, ErrDiscountRevoked},
	}
	for name, c := range cases {
		assert.ErrorIs(t, c.st.Check(t0), c.want, name)
	}
	ok := FirstDiscountState{Kind: kindCode, PayerUserID: "u-bob", Invite: voucherInvite()}
	assert.NoError(t, ok.Check(t0))
	assert.Equal(t, "", (&FirstDiscountState{}).ReferrerUserID())
}

func TestReadFirstDiscountTx(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	read := func(product, payer, codeID string) (*FirstDiscountState, error) {
		var st *FirstDiscountState
		err := e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			st, err = e.svc.ReadFirstDiscountTx(ctx, tx, product, payer, codeID)
			return err
		})
		return st, err
	}
	_, err := read("other", "u-bob", code)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = read(askstage, "", code)
	assert.ErrorIs(t, err, ErrClaimMismatch)
	st, err := read(askstage, "u-bob", "")
	require.NoError(t, err)
	assert.Nil(t, st.Invite)
	assert.ErrorIs(t, st.Check(t0), ErrDiscountNotFound)
	st, err = read(askstage, "u-bob", "ZZZZZZZZ")
	require.NoError(t, err)
	assert.Nil(t, st.Invite)

	referral := *e.invite(code)
	referral.TargetType, referral.TargetIDs = dbo4invitus.TargetTypeReferral, []string{askstage, "u-cara"}
	e.seed("QQQQQQQQ", referral)
	st, err = read(askstage, "u-bob", "QQQQQQQQ")
	require.NoError(t, err)
	assert.Equal(t, "", st.Kind)
	assert.ErrorIs(t, st.Check(t0), ErrWrongTargetType)

	e.f.get = failOn("claims")
	_, err = read(askstage, "u-bob", code)
	assert.ErrorIs(t, err, errBoom)
	e.f.get = failOn("invites/" + code)
	_, err = read(askstage, "u-bob", code)
	assert.ErrorIs(t, err, errBoom)
	e.f.get = failOn("users")
	_, err = read(askstage, "u-bob", code)
	assert.ErrorIs(t, err, errBoom)
}

func TestReserve_Refusals(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	good := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	_, err := e.reserve("u-ann", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-ann", "ch1", t0))
	assert.ErrorIs(t, err, ErrSelfDiscount)
	for name, mutate := range map[string]func(*dbo4invitus.DiscountClaim){
		"status":   func(c *dbo4invitus.DiscountClaim) { c.Status = dbo4invitus.DiscountClaimConsumed },
		"kind":     func(c *dbo4invitus.DiscountClaim) { c.Kind = kindCode },
		"code":     func(c *dbo4invitus.DiscountClaim) { c.CodeID = "OTHER" },
		"payer":    func(c *dbo4invitus.DiscountClaim) { c.PayerUserID = "u-dan" },
		"referrer": func(c *dbo4invitus.DiscountClaim) { c.ReferrerUserID = "u-eve" },
		"invalid":  func(c *dbo4invitus.DiscountClaim) { c.Units = 0 },
	} {
		c := good
		mutate(&c)
		_, err = e.reserve("u-bob", voucher, c)
		assert.ErrorIs(t, err, ErrClaimMismatch, name)
	}
}

func TestClaimWriteFailures(t *testing.T) {
	e := newEnv(t)
	voucher := e.mintVoucher("u-ann")
	code := e.createCode("u-cara", "youtube")
	vc := claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", t0)
	cc := claimFor(kindCode, code, "u-cara", "u-dan", "ch2", t0)

	for _, part := range []string{"users", "invites/" + voucher} {
		e.f.set = failOn(part)
		_, err := e.reserve("u-bob", voucher, vc)
		assert.ErrorIs(t, err, errBoom, part)
	}
	e.f.set = failOn("claims")
	_, err := e.reserve("u-dan", code, cc)
	assert.ErrorIs(t, err, errBoom)
	e.f.set = nil

	_, err = e.reserve("u-bob", voucher, vc)
	require.NoError(t, err)
	_, err = e.reserve("u-dan", code, cc)
	require.NoError(t, err)
	for _, part := range []string{"users", "invites/" + voucher} {
		e.f.set = failOn(part)
		_, err = e.consume("u-bob", voucher, vc, t0)
		assert.ErrorIs(t, err, errBoom, part)
		_, err = e.release("u-bob", voucher, vc, t0)
		assert.ErrorIs(t, err, errBoom, part)
	}
	e.f.set = failOn("users")
	_, err = e.step("u-bob", voucher, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		return e.svc.MarkFirstPurchase(ctx, tx, st, t0)
	})
	assert.ErrorIs(t, err, errBoom)
	e.f.set = nil

	// Mismatched claims never touch the stored ones.
	_, err = e.consume("u-bob", voucher, cc, t0)
	assert.ErrorIs(t, err, ErrClaimMismatch)
	_, err = e.release("u-bob", voucher, cc, t0)
	assert.ErrorIs(t, err, ErrClaimMismatch)

	// An invalid stored invite or code claim is not written back.
	_, err = e.step("u-bob", voucher, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		st.Invite.Limit = 0
		return e.svc.ConsumeFirstDiscount(ctx, tx, st, vc, t0)
	})
	assert.ErrorContains(t, err, "invalid discount invite")
	_, err = e.step("u-dan", code, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		st.CodeClaim.CountedStatus = "bogus"
		return e.svc.ConsumeFirstDiscount(ctx, tx, st, cc, t0)
	})
	assert.ErrorContains(t, err, "invalid discount code claim")
}

func TestMarkFirstPurchase_WithoutDiscount(t *testing.T) {
	e := newEnv(t)
	_, err := e.step("u-bob", "", func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		return e.svc.MarkFirstPurchase(ctx, tx, st, t0)
	})
	require.NoError(t, err)
	assert.True(t, e.userRecord("u-bob").FirstPurchaseAt.Equal(t0))
}

func TestEnqueueCodeCount_FailureIsLoggedNotReturned(t *testing.T) {
	e := newEnv(t)
	e.enqErr = errBoom
	st := &FirstDiscountState{CodeID: "ASK7QX2P", countDue: true}
	e.svc.EnqueueCodeCount(e.ctx, st)
	assert.True(t, st.countDue, "still due after a failed enqueue")
	e.svc.enqueue = nil
	e.svc.EnqueueCodeCount(e.ctx, st)
	assert.False(t, st.countDue, "no port: nothing to enqueue")
}

func TestRelease_RefusesAConsumedVoucherClaim(t *testing.T) {
	e := newEnv(t)
	claim := claimFor(kindVoucher, "V7K2QX9MPA", "u-ann", "u-bob", "ch1", t0)
	consumed := claim
	at := t0
	consumed.Status, consumed.ConsumedAt = dbo4invitus.DiscountClaimConsumed, &at
	st := &FirstDiscountState{Kind: kindVoucher, CodeID: claim.CodeID, Invite: &dbo4invitus.InviteDbo{DiscountClaim: &consumed}}
	assert.ErrorIs(t, e.svc.ReleaseFirstDiscount(e.ctx, nil, st, claim, t0), ErrClaimConsumed)
}
