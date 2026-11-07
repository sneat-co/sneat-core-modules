package api4aicloud

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/strongo/aichat/ai/decision"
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

func TestMoneyGuardCannotRewritePreparedFingerprintBeforeAdmission(t *testing.T) {
	maximum := int64(10)
	r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	store := &scriptedStore{inner: r.meter.Store}
	r.meter.Store = store
	r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(_ context.Context, input aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
		if input.Prepared == nil || input.CallID == "" {
			t.Fatalf("guard received no stable prepared call: %+v", input)
		}
		input.Prepared.BodySHA256 = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
		fence := record.NewKeyWithID("testMoneyFences", "acct-pro")
		month := record.NewKeyWithParentAndID(fence, "months", input.PeriodID)
		return &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: input.ModelID, BoundID: "wrong-body",
			FenceKey: fence, CounterKey: month, BasisRevision: 1, MaxMicroEUR: 10, Proven: true,
			Prepared: *input.Prepared}, nil
	})
	rr := r.chat(call{text: "q", id: idOne})
	if rr.Code != http.StatusServiceUnavailable || len(store.admits) != 0 || r.modelCalls() != 0 {
		t.Fatalf("mutated guard reached admission or model: status=%d admits=%d model=%d", rr.Code, len(store.admits), r.modelCalls())
	}
}

func TestRequiredMoneyDecisionIsClosedUntilPrepared(t *testing.T) {
	maximum := int64(10)
	r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	store := &scriptedStore{inner: r.meter.Store}
	r.meter.Store = store
	body, err := json.Marshal(decision.Request{Product: "datatug", Text: "classify this"})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.h.Decision(w, r.request(http.MethodPost, "/v0/ai/decision", body, call{}))
	if w.Code != http.StatusServiceUnavailable || len(store.admits) != 0 || r.modelCalls() != 0 {
		t.Fatalf("unprepared decision status=%d admits=%d model=%d: %s", w.Code, len(store.admits), r.modelCalls(), w.Body.String())
	}
}

func TestMeterMoneyRoomRefusalCannotInvokeModel(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterEnforce, aicloud.MeterObserve} {
		t.Run(string(mode), func(t *testing.T) {
			maximum := int64(110)
			r := newPaidMeterRig(t, mode, &maximum)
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
		})
	}
}

func newPaidMeterRig(t *testing.T, mode aicloud.MeterMode, maximum *int64) *meterRig {
	t.Helper()
	return newMeterRig(t, func(r *meterRig) {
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
		r.meter.Mode, r.meter.RequireMoney = mode, true
		r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(_ context.Context, input aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
			if input.AccountID != "acct-pro" || input.PeriodID != "2026-10" || input.Product != "datatug" {
				t.Fatalf("unresolved payer: %+v", input)
			}
			return &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: input.ModelID, BoundID: "bound", FenceKey: fence, CounterKey: month, BasisRevision: 1, MaxMicroEUR: *maximum, Proven: true, Prepared: *input.Prepared}, nil
		})
	})
}

func TestObservedMoneyGuardFailsClosedWhileOrdinaryObservationServes(t *testing.T) {
	for name, mutate := range map[string]func(*meterRig){
		"missing guard": func(r *meterRig) { r.meter.MoneyGuard = nil },
		"unknown basis": func(r *meterRig) {
			r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(context.Context, aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
				return nil, aicloud.ErrPaidBasisUnresolved
			})
		},
		"nil bound": func(r *meterRig) {
			r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(context.Context, aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) { return nil, nil })
		},
		"unproven bound": func(r *meterRig) {
			r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(ctx context.Context, input aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
				return &aicloud.PaidMoneyRequest{}, nil
			})
		},
		"store fault": func(r *meterRig) {
			r.meter.Store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, errors.New("store down")
			}}
		},
		"missing reservation receipt": func(r *meterRig) {
			r.meter.Store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{Admitted: true}, nil
			}}
		},
		"store gives no refusal reason": func(r *meterRig) {
			r.meter.Store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, nil
			}}
		},
		"resolver revoked": func(r *meterRig) { r.resolver.err = errors.New("membership revoked") },
		"dirty fence": func(r *meterRig) {
			fence := record.NewKeyWithID("testMoneyFences", "acct-pro")
			if err := r.db.RunReadwriteTransaction(r.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, record.NewRecordWithData(fence, &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "acct-pro", IngestEpoch: 2, ReconciledEpoch: 1, Unresolved: true}))
			}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			maximum := int64(40)
			r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
			mutate(r)
			rr := r.chat(call{text: "q", id: idOne})
			if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || r.used("acct-pro") != 0 {
				t.Fatalf("hard guard failure response=%d, model=%d, count=%d: %s", rr.Code, r.modelCalls(), r.used("acct-pro"), rr.Body.String())
			}
		})
	}
	ordinary := newMeterRig(t, func(r *meterRig) {
		r.meter.Mode = aicloud.MeterObserve
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{}, errors.New("observer down")
		}}
	})
	if rr := ordinary.chat(call{text: "q"}); rr.Code != http.StatusOK || ordinary.modelCalls() != 1 {
		t.Fatalf("ordinary observe changed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestMoneyRequiredDoesNotPermitOffModeBypass(t *testing.T) {
	maximum := int64(40)
	r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	r.meter.Mode = aicloud.MeterOff
	if rr := r.chat(call{text: "q"}); rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 {
		t.Fatalf("required money with off meter: %d %s", rr.Code, rr.Body.String())
	}
}

func TestPaidObservedLiveContextCannotRebindOrInvoke(t *testing.T) {
	maximum := int64(40)
	r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	if rr := r.chat(call{text: "q", id: idOne}); rr.Code != http.StatusOK || r.modelCalls() != 1 {
		t.Fatalf("first call: %d %s", rr.Code, rr.Body.String())
	}
	r.resolver.mu.Lock()
	r.resolver.def = aicloud.Payer{AccountID: "team-1", Kind: "organisation", Plan: "team", MonthlyLimit: 7, Models: []string{"m-fast"}, Trusted: true}
	r.resolver.mu.Unlock()
	if rr := r.chat(call{text: "q", id: idOne, account: "team-1"}); rr.Code != http.StatusConflict || r.modelCalls() != 1 {
		t.Fatalf("rebound payer: %d %s", rr.Code, rr.Body.String())
	}
	r.resolver.mu.Lock()
	r.resolver.def = proPayer
	r.resolver.mu.Unlock()
	r.h.cfg.Meters["sneat"] = r.meter
	if rr := r.chat(call{text: "q", id: idOne, product: "sneat"}); rr.Code != http.StatusConflict || r.modelCalls() != 1 {
		t.Fatalf("rebound product: %d %s", rr.Code, rr.Body.String())
	}
	r.resolver.err = errors.New("membership revoked")
	if rr := r.chat(call{text: "new", id: idTwo}); rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 1 {
		t.Fatalf("revoked membership: %d %s", rr.Code, rr.Body.String())
	}
	month := &dbo4aicloud.PaidMoneyMonthDbo{}
	key := record.NewKeyWithParentAndID(record.NewKeyWithID("testMoneyFences", "acct-pro"), "months", "2026-10")
	if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil {
		t.Fatal(err)
	}
	if month.OutstandingMicroEUR != 40 || r.used("acct-pro") != 1 {
		t.Fatalf("refused calls changed liability or count: %+v", month)
	}
}
