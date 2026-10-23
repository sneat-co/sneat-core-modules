// Copyright 2026 Sneat.app
package api4aicloud

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/strongo/aichat/ai/decision"
)

type apiAdmissionAuthorityFunc func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error

func (f apiAdmissionAuthorityFunc) AuthorizeAIAdmission(ctx context.Context, tx dal.ReadTransaction, in aicloud.AdmissionAuthorityInput) error {
	return f(ctx, tx, in)
}

func TestRequiredAuthorityNeverDispatchesOnDenial(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterEnforce, aicloud.MeterObserve, aicloud.MeterOff, ""} {
		t.Run(string(mode), func(t *testing.T) {
			calls := 0
			r := newMeterRig(t, func(r *meterRig) {
				r.meter.Mode = mode
				r.resolver.def.AuthorityScopeID = "trusted-project"
				store, err := facade4aicloud.NewAuthorizedQuestionStore(nil, apiAdmissionAuthorityFunc(func(_ context.Context, tx dal.ReadTransaction, in aicloud.AdmissionAuthorityInput) error {
					calls++
					if _, ok := tx.(dal.ReadwriteTransaction); ok {
						t.Fatal("writable authority")
					}
					if in.ScopeID != "trusted-project" || in.UserID != "u1" || in.AccountID != proPayer.AccountID || in.CallID == "" {
						t.Fatalf("input=%+v", in)
					}
					return errors.New("SECRET authorizer payload")
				}), func() time.Time { return r.clock })
				if err != nil {
					t.Fatal(err)
				}
				r.store = store
			})
			rr := r.chat(call{text: "hello", id: idOne, project: "forged-project"})
			if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || strings.Contains(rr.Body.String(), "SECRET") {
				t.Fatalf("status=%d provider=%d body=%s", rr.Code, r.modelCalls(), rr.Body)
			}
			want := 1
			if mode == aicloud.MeterOff || mode == "" {
				want = 0
			}
			if calls != want {
				t.Fatalf("authority calls=%d want=%d", calls, want)
			}
		})
	}
}
func TestRequiredAuthorityResolverFailureAndMissingScopeNeverDispatch(t *testing.T) {
	for _, failure := range []string{"resolver", "scope"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			r := newMeterRig(t, func(r *meterRig) {
				r.meter.Mode = aicloud.MeterObserve
				if failure == "resolver" {
					r.resolver.err = errors.New("unavailable")
				}
				store, err := facade4aicloud.NewAuthorizedQuestionStore(nil, apiAdmissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error { calls++; return nil }), func() time.Time { return r.clock })
				if err != nil {
					t.Fatal(err)
				}
				r.store = store
			})
			rr := r.chat(call{text: "hello", id: idOne, project: "not-trusted-scope"})
			if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || calls != 0 {
				t.Fatalf("status=%d provider=%d authority=%d", rr.Code, r.modelCalls(), calls)
			}
		})
	}
}
func TestRequiredAuthoritySuccessUsesTrustedScope(t *testing.T) {
	var got aicloud.AdmissionAuthorityInput
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def.AuthorityScopeID = "server-scope"
		store, err := facade4aicloud.NewAuthorizedQuestionStore(nil, apiAdmissionAuthorityFunc(func(_ context.Context, _ dal.ReadTransaction, in aicloud.AdmissionAuthorityInput) error {
			got = in
			return nil
		}), func() time.Time { return r.clock.Add(time.Nanosecond) })
		if err != nil {
			t.Fatal(err)
		}
		r.store = store
	})
	rr := r.chat(call{text: "hello", id: idOne, project: "client-hint"})
	if rr.Code != http.StatusOK || r.modelCalls() != 1 || got.ScopeID != "server-scope" || got.ObservedAt != r.clock.Add(time.Nanosecond) {
		t.Fatalf("status=%d provider=%d input=%+v body=%s", rr.Code, r.modelCalls(), got, rr.Body)
	}
}

func TestRequiredAuthorityDecisionNeverDispatchesOnDenial(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterEnforce, aicloud.MeterObserve, aicloud.MeterOff} {
		t.Run(string(mode), func(t *testing.T) {
			var providerCalls atomic.Int32
			r := newMeterRig(t, func(r *meterRig) {
				r.meter.Mode = mode
				r.resolver.def.AuthorityScopeID = "trusted-project"
				r.chain = decision.Chain{Providers: []decision.Provider{countingProvider{fakeDecider: fakeDecider{name: "counting", ok: true}, calls: &providerCalls}}}
				store, err := facade4aicloud.NewAuthorizedQuestionStore(nil, apiAdmissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error {
					return errors.New("denied")
				}), func() time.Time { return r.clock })
				if err != nil {
					t.Fatal(err)
				}
				r.store = store
			})
			rr := r.decide(call{text: "hello", id: idOne})
			if rr.Code != http.StatusServiceUnavailable || providerCalls.Load() != 0 {
				t.Fatalf("status=%d provider=%d body=%s", rr.Code, providerCalls.Load(), rr.Body)
			}
		})
	}
}

func TestRequiredAuthorityMissingBindingFailsBeforeResolver(t *testing.T) {
	r := newMeterRig(t, nil)
	// Simulate losing the binding after validated startup; this must still refuse.
	r.meter.RequireAuthority = true
	r.meter.Mode = aicloud.MeterObserve
	rr := r.chat(call{text: "hello", id: idOne})
	if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || len(r.resolver.asked()) != 0 {
		t.Fatalf("status=%d provider=%d resolver=%d", rr.Code, r.modelCalls(), len(r.resolver.asked()))
	}
	for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce, aicloud.MeterOff} {
		r.meter.Mode = mode
		if !errors.Is(r.meter.Validate(), aicloud.ErrAdmissionAuthority) {
			t.Fatalf("missing binding accepted mode=%s", mode)
		}
	}
}
func TestHiddenAuthorityErrorNeverFallsThroughObserve(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.meter.Mode = aicloud.MeterObserve
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{}, aicloud.ErrAdmissionAuthority
		}}
	})
	rr := r.chat(call{text: "hello", id: idOne})
	if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 {
		t.Fatalf("status=%d provider=%d", rr.Code, r.modelCalls())
	}
}
