package api4aicloud

import (
	"context"
	"net/http"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

// A replayed admission still owns a reservation, but it is not a lease for
// another upstream invocation. This fake proves the handler boundary.
func TestMeterReplayedCallCannotInvokeModelAgain(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{Admitted: true, Replayed: true, CallID: "already-admitted"}, nil
		}}
	})
	rr := r.chat(call{text: "q", id: idOne})
	if rr.Code != http.StatusConflict || r.modelCalls() != 0 {
		t.Fatalf("replayed call response=%d, model calls=%d: %s", rr.Code, r.modelCalls(), rr.Body.String())
	}
}

func TestMeterMoneyRoomRefusalCannotInvokeModel(t *testing.T) {
	maximum := int64(110)
	r := newMeterRig(t, func(r *meterRig) {
		fence := record.NewKeyWithID("testMoneyFences", "acct-pro")
		month := record.NewKeyWithParentAndID(fence, "months", "2026-10")
		if err := r.db.RunReadwriteTransaction(r.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Set(ctx, record.NewRecordWithData(fence, &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "acct-pro", IngestEpoch: 1, ReconciledEpoch: 1})); err != nil {
				return err
			}
			return tx.Set(ctx, record.NewRecordWithData(month, &dbo4aicloud.PaidMoneyMonthDbo{V: 1, Mode: "fake", AccountID: "acct-pro", PeriodID: "2026-10", BasisRevision: 1, BasisMicroEUR: 200}))
		}); err != nil {
			t.Fatal(err)
		}
		inner := r.store
		r.store = &scriptedStore{inner: inner, admit: func(ctx context.Context, req aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			req.RequireMoney = true
			req.MoneyCounterKeys = []*record.Key{month}
			req.PaidMoney = &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: "model", BoundID: "bound", FenceKey: fence, CounterKey: month, BasisRevision: 1, MaxMicroEUR: maximum, Proven: true}
			return inner.Admit(ctx, req)
		}}
	})
	rr := r.chat(call{text: "q", id: idOne})
	if rr.Code != http.StatusTooManyRequests || r.modelCalls() != 0 {
		t.Fatalf("money refusal response=%d, model calls=%d: %s", rr.Code, r.modelCalls(), rr.Body.String())
	}
	maximum = 100
	if rr = r.chat(call{text: "q", id: idOne}); rr.Code != http.StatusOK || r.modelCalls() != 1 {
		t.Fatalf("exact edge response=%d, model calls=%d: %s", rr.Code, r.modelCalls(), rr.Body.String())
	}
	if rr = r.chat(call{text: "second question", id: idTwo}); rr.Code != http.StatusTooManyRequests || r.modelCalls() != 1 {
		t.Fatalf("exhausted room response=%d, model calls=%d: %s", rr.Code, r.modelCalls(), rr.Body.String())
	}
}
