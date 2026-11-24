package discount4invitus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCountTaskKeyAndDelay(t *testing.T) {
	at := time.Date(2026, 11, 20, 12, 0, 59, 0, time.FixedZone("x", 3600))
	assert.Equal(t, "invitus-count-ASK7QX2P-20261120-1100", CountTaskKey("ASK7QX2P", at))
	assert.Equal(t, 6*time.Second, CountTaskDelay(at))
}

// seedCodeClaims writes n uncounted reserved claims of code.
func (e *env) seedCodeClaims(code string, n int) {
	e.t.Helper()
	require.NoError(e.t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for i := range n {
			payer := fmt.Sprintf("u-%03d", i)
			c := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(kindCode, code, "u-cara", payer, "ch-"+payer, t0)}
			if err := tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(code, payer), c)); err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestCountCodeClaims_BatchesAndBudget(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	e.seedCodeClaims(code, 2*CountBatchSize+1)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	assert.Equal(t, 2*CountBatchSize+1, e.invite(code).ReservedCount, "loops while batches are full")
	exp := "invitus-count-" + code + "-exp-20261120-1032|32m0s" // holds expire at 10:30, +2 min
	assert.Equal(t, []string{exp, exp, exp}, e.enqueued, "one expiry count per batch, deduplicated by key")
	e.enqueued = nil

	// Past the budget a full batch enqueues a continuation and stops.
	code2 := e.createCode("u-cara", "x")
	e.seedCodeClaims(code2, CountBatchSize+1)
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code2, 0))
	assert.Equal(t, CountBatchSize, e.invite(code2).ReservedCount)
	assert.Equal(t, []string{"invitus-count-" + code2 + "-exp-20261120-1032|32m0s", "invitus-count-" + code2 + "-20261120-1000|1m5s"}, e.enqueued,
		"the batch's expiry count, then the continuation")
}

func TestCountCodeClaims_ClampsAndErrors(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	// A claim counted as reserved whose reservation the counters lost.
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		c := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(kindCode, code, "u-cara", "u-bob", "ch1", t0), CountedStatus: dbo4invitus.DiscountClaimReserved}
		at := t0
		c.Status, c.ReleasedAt = dbo4invitus.DiscountClaimReleased, &at
		return tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(code, "u-bob"), c))
	}))
	e.seedCodeClaims(code, 1)
	e.f.set = failOn("claims")
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour), errBoom)
	e.f.set = func(k *record.Key) error {
		if k.String() == "ext/invitus/invites/"+code {
			return errBoom
		}
		return nil
	}
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour), errBoom)
	e.f.set = nil
	e.f.query = errBoom
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour), errBoom)
	e.f.query = nil
	require.NoError(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour))
	inv := e.invite(code)
	assert.Zero(t, inv.ReservedCount, "never below zero")

	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, "mi_nope", time.Hour), ErrDiscountNotFound)
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, "ZZZZZZZZ", time.Hour), ErrDiscountNotFound)
	voucher := e.mintVoucher("u-ann")
	asCode := *e.invite(voucher)
	e.seed("VVVVVVVV", asCode)
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, "VVVVVVVV", time.Hour), ErrWrongTargetType)
	e.f.get = failOn("invites")
	assert.ErrorIs(t, e.svc.CountCodeClaims(e.ctx, e.db, code, time.Hour), errBoom)
}

func TestCountCodeClaimsTask(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	e.seedCodeClaims(code, 3)
	require.NoError(t, e.svc.CountCodeClaimsTask(e.ctx, code))
	assert.Equal(t, 3, e.invite(code).ReservedCount)
	assert.Error(t, e.svc.CountCodeClaimsTask(noDBCtx(), code))
	e.svc.enqueue = nil
	assert.NoError(t, e.svc.enqueueCount(e.ctx, code))
}

func TestListQnAStageDiscounts(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.listDiscounts(e.ctx, "other", "u-ann")
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.ListQnAStageDiscounts(e.ctx, "")
	assert.ErrorIs(t, err, ErrClaimMismatch)
	_, err = e.svc.ListQnAStageDiscounts(noDBCtx(), "u-ann")
	assert.Error(t, err)

	got, err := e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	require.NoError(t, err)
	assert.Equal(t, VoucherSummary{Month: "2026-11", State: VoucherNone}, got.Voucher)
	assert.Empty(t, got.Codes)

	voucher := e.mintVoucher("u-ann")
	first := e.createCode("u-ann", "youtube")
	e.now = t0.Add(time.Second)
	second := e.createCode("u-ann", "whatsapp")
	e.createCode("u-cara", "youtube")
	got, err = e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	require.NoError(t, err)
	assert.Equal(t, VoucherLeft, got.Voucher.State)
	assert.Equal(t, voucher, got.Voucher.ID)
	require.Len(t, got.Codes, 2)
	assert.Equal(t, second, got.Codes[0].ID, "newest first")
	assert.Equal(t, first, got.Codes[1].ID)
	assert.Equal(t, "whatsapp", got.Codes[0].Source)

	// Counts come from the code doc.
	inv := *e.invite(first)
	inv.ReservedCount, inv.AcceptedCount = 2, 3
	e.seed(first, inv)
	// A code row whose creator is not the user is skipped.
	stranger := *e.invite(second)
	stranger.FromUserID, stranger.From.UserID = "u-eve", "u-eve"
	stranger.TargetIDs = []string{"u-eve", "u-ann"}
	e.seed("EEEEEEEE", stranger)

	_, err = e.reserve("u-bob", voucher, claimFor(kindVoucher, voucher, "u-ann", "u-bob", "ch1", e.now))
	require.NoError(t, err)
	got, err = e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	require.NoError(t, err)
	assert.Equal(t, VoucherUsed, got.Voucher.State)
	require.Len(t, got.Codes, 2)
	assert.Equal(t, 2, got.Codes[1].ReservedCount)
	assert.Equal(t, 3, got.Codes[1].AcceptedCount)

	e.now = t0.Add(time.Hour) // the reservation expired
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), qnastage, voucher)
	require.NoError(t, err)
	got, err = e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	require.NoError(t, err)
	assert.Equal(t, VoucherRevoked, got.Voucher.State)

	e.f.query = errBoom
	_, err = e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	assert.ErrorIs(t, err, errBoom)
	e.f.get = failOn("invites")
	_, err = e.svc.ListQnAStageDiscounts(e.ctx, "u-ann")
	assert.ErrorIs(t, err, errBoom)
}
