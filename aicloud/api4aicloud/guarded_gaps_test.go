// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
)

// scriptedPreparer is a provider whose guarded preparation outcome the test sets.
type scriptedPreparer struct {
	ai.LLMProvider
	call aicloud.PreparedChatCall
	err  error
}

func (s scriptedPreparer) PrepareGuardedChat(ai.ChatRequest) (aicloud.PreparedChatCall, error) {
	return s.call, s.err
}

func newGuardedGapRig(t *testing.T, payer string) (*meterRig, *scriptedStore) {
	t.Helper()
	maximum := int64(40)
	var r *meterRig
	if payer == "paid" {
		r = newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	} else {
		r = newFreeMoneyRig(t, aicloud.MeterObserve, &maximum)
	}
	store := &scriptedStore{inner: r.meter.Store}
	r.meter.Store = store
	return r, store
}

func TestGuardedChatRefusesProviderThatCannotPrepareWithoutSending(t *testing.T) {
	for _, payer := range []string{"paid", "free"} {
		t.Run(payer, func(t *testing.T) {
			r, store := newGuardedGapRig(t, payer)
			plain := simpleLLM("hi", "m-fast")
			r.h.cfg.LLM = plain
			rr := r.chat(call{text: "cannot prepare", id: idOne})
			if rr.Code != http.StatusServiceUnavailable || len(store.admits) != 0 || r.modelCalls() != 0 {
				t.Fatalf("status=%d admits=%d sends=%d: %s", rr.Code, len(store.admits), r.modelCalls(), rr.Body.String())
			}
		})
	}
}

func TestGuardedChatRefusesWhenPreparationFailsOrReturnsNothing(t *testing.T) {
	for name, preparer := range map[string]scriptedPreparer{
		"preparation error": {err: context.DeadlineExceeded},
		"nil prepared call": {},
	} {
		t.Run(name, func(t *testing.T) {
			r, store := newGuardedGapRig(t, "paid")
			preparer.LLMProvider = simpleLLM("hi", "m-fast")
			r.h.cfg.LLM = preparer
			rr := r.chat(call{text: "unpreparable", id: idOne})
			if rr.Code != http.StatusServiceUnavailable || len(store.admits) != 0 {
				t.Fatalf("status=%d admits=%d: %s", rr.Code, len(store.admits), rr.Body.String())
			}
		})
	}
}

func TestAdmitQuestionRefusesPreparedCallForAnotherModel(t *testing.T) {
	r, store := newGuardedGapRig(t, "paid")
	rr := httptest.NewRecorder()
	req := r.request(http.MethodPost, "/v0/ai/chat", nil, call{})
	q, ok := r.h.admitQuestion(rr, req, r.ctx, r.meter, aicloud.MeterObserve, questionCall{
		product: "datatug", userID: "u1", kind: aicloud.CallChat, text: "mismatch", interactionID: idOne,
		model: "m-fast", now: r.clock, callID: "call-1",
		prepared: &aicloud.PreparedCallRef{Version: 1, ProviderID: "fake", ModelID: "m-dear", Protocol: "chat-completions",
			BodySHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", OutputTokenField: "max_tokens",
			MaxOutputTokens: 10, WireRevision: 1},
	})
	if q != nil || ok || rr.Code != http.StatusServiceUnavailable || len(store.admits) != 0 {
		t.Fatalf("q=%v ok=%v status=%d admits=%d", q, ok, rr.Code, len(store.admits))
	}
}

func TestGuardedMoneyGuardResultsAreRefusedWhenUnsound(t *testing.T) {
	unsound := record.NewKeyWithID("unsound", 42) // a money key ID must be a string
	cases := []struct {
		payer  string
		name   string
		break_ func(*aicloud.FreeMoneyRequest, *aicloud.PaidMoneyRequest)
	}{
		{"free", "model differs from the prepared call", func(f *aicloud.FreeMoneyRequest, _ *aicloud.PaidMoneyRequest) { f.ModelID = "other-model" }},
		{"free", "settings key unsupported", func(f *aicloud.FreeMoneyRequest, _ *aicloud.PaidMoneyRequest) { f.SettingsKey = unsound }},
		{"free", "person counter key unsupported", func(f *aicloud.FreeMoneyRequest, _ *aicloud.PaidMoneyRequest) { f.PersonCounterKey = unsound }},
		{"free", "global counter key unsupported", func(f *aicloud.FreeMoneyRequest, _ *aicloud.PaidMoneyRequest) { f.GlobalCounterKey = unsound }},
		{"paid", "fence key missing", func(_ *aicloud.FreeMoneyRequest, p *aicloud.PaidMoneyRequest) { p.FenceKey = nil }},
		{"paid", "counter key unsupported", func(_ *aicloud.FreeMoneyRequest, p *aicloud.PaidMoneyRequest) { p.CounterKey = unsound }},
	}
	for _, tc := range cases {
		t.Run(tc.payer+"/"+tc.name, func(t *testing.T) {
			r, store := newGuardedGapRig(t, tc.payer)
			r.h.cfg.LLM = testPreparedRouter(t, func(*http.Request) (*http.Response, error) {
				t.Error("a provider call was sent although the money guard result was unsound")
				return nil, context.Canceled
			})
			if tc.payer == "free" {
				original := r.meter.FreeMoneyGuard
				r.meter.FreeMoneyGuard = aicloud.FreeMoneyGuardFunc(func(ctx context.Context, in aicloud.MoneyGuardInput) (*aicloud.FreeMoneyRequest, error) {
					got, err := original.PrepareFreeAdmission(ctx, in)
					tc.break_(got, nil)
					return got, err
				})
			} else {
				original := r.meter.MoneyGuard
				r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(ctx context.Context, in aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
					got, err := original.PrepareAdmission(ctx, in)
					tc.break_(nil, got)
					return got, err
				})
			}
			rr := r.chat(call{text: "unsound guard", id: idOne})
			if rr.Code != http.StatusServiceUnavailable || len(store.admits) != 0 {
				t.Fatalf("status=%d admits=%d: %s", rr.Code, len(store.admits), rr.Body.String())
			}
		})
	}
}
