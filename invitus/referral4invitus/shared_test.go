package referral4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFixPoint_SharedRecord(t *testing.T) {
	ctx := context.Background()
	at := t0.Add(-time.Hour)
	claim := testDiscountClaim()
	shared := &Record{DiscountClaim: &claim}
	store := &fakeStore{rec: Record{}}
	sctx := WithSharedRecord(ctx, "creator", "amastage", shared)

	write, err := mustFix(store)(sctx, readerWith("rA"), "amastage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
	require.NoError(t, err)
	require.NotContains(t, store.readUsers, "creator", "the shared record is not read again")
	// Another writer changes the shared record before the fix point writes.
	shared.FirstPurchaseAt = &at
	require.NoError(t, write(sctx, nil))
	require.Equal(t, "rA", shared.Fixed.ReferrerID)
	require.NotNil(t, store.rec.DiscountClaim, "the write keeps the other writer's fields")
	require.True(t, store.rec.FirstPurchaseAt.Equal(at))

	// A referrer fixed on the shared record since the read is kept.
	shared2 := &Record{}
	sctx2 := WithSharedRecord(ctx, "creator", "amastage", shared2)
	store2 := &fakeStore{}
	write, err = mustFix(store2)(sctx2, readerWith("rA"), "amastage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
	require.NoError(t, err)
	shared2.FixFromDiscount("u-cara", testCodeID, "youtube", t0)
	require.NoError(t, write(sctx2, nil))
	require.Equal(t, "u-cara", shared2.Fixed.ReferrerID)
	require.Zero(t, store2.writes)

	// A failed write leaves the shared record as it was.
	shared3 := &Record{}
	sctx3 := WithSharedRecord(ctx, "creator", "amastage", shared3)
	store3 := &fakeStore{wrErr: errors.New("boom")}
	write, err = mustFix(store3)(sctx3, readerWith("rA"), "amastage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
	require.NoError(t, err)
	require.Error(t, write(sctx3, nil))
	require.Nil(t, shared3.Fixed)

	// A shared record of another person is ignored.
	require.Nil(t, sharedRecordOf(sctx, "other", "amastage"))
	require.Nil(t, sharedRecordOf(sctx, "creator", "committedme"))
}
