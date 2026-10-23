package api4aicloud

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

func newFreeMoneyRig(t *testing.T, mode aicloud.MeterMode, maximum *int64) *meterRig {
	t.Helper()
	return newMeterRig(t, func(r *meterRig) {
		settings := record.NewKeyWithID("fakeFreeSettings", "datatug")
		if err := r.db.RunReadwriteTransaction(r.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, record.NewRecordWithData(settings, &dbo4aicloud.FreeMoneySettingsDbo{
				V: 1, Product: "datatug", Revision: 1, FirstMicroEUR: 100, LaterMicroEUR: 50, GlobalMicroEUR: 100,
			}))
		}); err != nil {
			t.Fatal(err)
		}
		r.resolver.def = freePayer
		r.meter.Mode, r.meter.RequireMoney = mode, true
		r.meter.FreeMoneyGuard = aicloud.FreeMoneyGuardFunc(func(_ context.Context, input aicloud.MoneyGuardInput) (*aicloud.FreeMoneyRequest, error) {
			return &aicloud.FreeMoneyRequest{
				Product: input.Product, UserID: input.UserID, AccountID: input.AccountID, PeriodID: input.PeriodID,
				ModelID: input.ModelID, BoundID: "fake-bound", MaxMicroEUR: *maximum, Proven: true, Prepared: *input.Prepared,
				SettingsKey:      settings,
				PersonCounterKey: record.NewKeyWithParentAndID(record.NewKeyWithID("fakeFreePeople", input.UserID), "months", input.PeriodID),
				GlobalCounterKey: record.NewKeyWithID("fakeFreeGlobal", input.PeriodID),
			}, nil
		})
	})
}

func TestFreeMoneyHTTPRefusalAndObserveFirstPeriod(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			maximum := int64(101)
			r := newFreeMoneyRig(t, mode, &maximum)
			if rr := r.chat(call{text: "first", id: idOne}); rr.Code != http.StatusTooManyRequests || r.modelCalls() != 0 || r.firstMonth("u1") != "" {
				t.Fatalf("hard refusal: %d %s", rr.Code, rr.Body.String())
			}
			maximum = 60
			if rr := r.chat(call{text: "first", id: idOne}); rr.Code != http.StatusOK || r.modelCalls() != 1 || r.firstMonth("u1") != "2026-10" {
				t.Fatalf("guarded admission: %d %s", rr.Code, rr.Body.String())
			}
			if rr := r.chat(call{text: "second", id: idTwo, user: "u2"}); rr.Code != http.StatusTooManyRequests || r.modelCalls() != 1 || r.firstMonth("u2") != "" {
				t.Fatalf("global cap: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestFreeMoneyHTTPGuardFailuresNeverInvoke(t *testing.T) {
	for name, mutate := range map[string]func(*meterRig){
		"missing guard": func(r *meterRig) { r.meter.FreeMoneyGuard = nil },
		"unknown bound": func(r *meterRig) {
			r.meter.FreeMoneyGuard = aicloud.FreeMoneyGuardFunc(func(context.Context, aicloud.MoneyGuardInput) (*aicloud.FreeMoneyRequest, error) {
				return nil, errors.New("unknown")
			})
		},
		"store fault": func(r *meterRig) {
			r.meter.Store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, errors.New("store down")
			}}
		},
		"revoked payer": func(r *meterRig) { r.resolver.err = errors.New("revoked") },
	} {
		t.Run(name, func(t *testing.T) {
			max := int64(10)
			r := newFreeMoneyRig(t, aicloud.MeterObserve, &max)
			mutate(r)
			if rr := r.chat(call{text: "q", id: idOne}); rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || r.firstMonth("u1") != "" {
				t.Fatalf("guard failure: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}
