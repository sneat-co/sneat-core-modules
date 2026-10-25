package api4aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/anthropic"
	"github.com/strongo/aichat/ai/openaicompat"
)

const anthropicTestModel = "claude-haiku-4-5-20251001"
const anthropicTestSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func testAnthropicPreparedRouter(t *testing.T, send preparedHTTP) *aicloud.Router {
	t.Helper()
	provider := anthropic.New(anthropic.Config{BaseURL: "https://example.invalid/v1", APIKey: "fake",
		Guarded: &anthropic.GuardedPolicy{MaxOutputTokens: 300, MaxOutboundAttempts: 1,
			TextModels: map[string]bool{anthropicTestModel: true}},
		HTTPClient: &http.Client{Transport: send}})
	router, err := aicloud.NewTableRouter(aicloud.TableConfig{
		Providers:    map[string]ai.LLMProvider{"anthropic": provider},
		Models:       []aicloud.ModelSpec{{ID: anthropicTestModel, Provider: "anthropic", Class: aicloud.ClassFast}},
		DefaultModel: anthropicTestModel,
		Products:     map[string]aicloud.ProductPolicy{"datatug": {MaxOutputTokens: 150, MaxInputTokens: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func useAnthropicMeterModel(r *meterRig) {
	r.meter.Models = map[string]aicloud.ModelWeight{anthropicTestModel: {Class: "fast", Weight: 1}}
	r.meter.DefaultModel = anthropicTestModel
	payer := r.resolver.def
	payer.Models = []string{anthropicTestModel}
	r.resolver.def = payer
}

func assertReservedBeforeSend(t *testing.T, r *meterRig, store *scriptedStore, body []byte, free bool) error {
	t.Helper()
	if len(store.admits) != 1 || store.admits[0].Prepared == nil {
		return fmt.Errorf("transport ran before prepared admission: %+v", store.admits)
	}
	admitted := store.admits[0]
	digest := sha256.Sum256(body)
	if admitted.Prepared.BodySHA256 != hex.EncodeToString(digest[:]) {
		return fmt.Errorf("transport body differs from admitted digest")
	}
	callRec := record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCallCollection, admitted.CallID), &dbo4aicloud.QuestionCallDbo{})
	if err := r.db.Get(r.ctx, callRec); err != nil {
		return fmt.Errorf("no durable call before transport: %w", err)
	}
	callDBO := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
	if callDBO.Intent.Prepared == nil || callDBO.Intent.Prepared.BodySHA256 != admitted.Prepared.BodySHA256 {
		return fmt.Errorf("durable fingerprint missing before transport")
	}
	if free {
		if callDBO.FreeMoney == nil || callDBO.FreeMoney.State != "reserved" {
			return fmt.Errorf("free liability missing before transport")
		}
		for _, key := range []*record.Key{admitted.FreeMoney.PersonCounterKey, admitted.FreeMoney.GlobalCounterKey} {
			month := &dbo4aicloud.FreeMoneyMonthDbo{}
			if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil || month.OutstandingMicroEUR != admitted.FreeMoney.MaxMicroEUR {
				return fmt.Errorf("free counter not reserved before transport: %+v, %v", month, err)
			}
		}
		return nil
	}
	if callDBO.PaidMoney == nil || callDBO.PaidMoney.State != "reserved" {
		return fmt.Errorf("paid liability missing before transport")
	}
	month := &dbo4aicloud.PaidMoneyMonthDbo{}
	if err := r.db.Get(r.ctx, record.NewRecordWithData(admitted.PaidMoney.CounterKey, month)); err != nil || month.OutstandingMicroEUR != admitted.PaidMoney.MaxMicroEUR {
		return fmt.Errorf("paid counter not reserved before transport: %+v, %v", month, err)
	}
	return nil
}

type preparedHTTP func(*http.Request) (*http.Response, error)

func (f preparedHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testPreparedRouter(t *testing.T, send preparedHTTP) *aicloud.Router {
	t.Helper()
	provider := openaicompat.New(openaicompat.Config{
		BaseURL: "https://example.invalid/v1", APIKey: "fake", Model: "m-fast",
		OutputTokenField: openaicompat.OutputTokenFieldMaxTokens,
		Guarded:          &openaicompat.GuardedPolicy{MaxOutputTokens: 300, MaxOutboundAttempts: 1},
		HTTPClient:       &http.Client{Transport: send},
	})
	router, err := aicloud.NewTableRouter(aicloud.TableConfig{
		Providers:    map[string]ai.LLMProvider{"deepseek": provider},
		Models:       []aicloud.ModelSpec{{ID: "m-fast", Provider: "deepseek", Class: aicloud.ClassFast}},
		DefaultModel: "m-fast",
		Products:     map[string]aicloud.ProductPolicy{"datatug": {MaxOutputTokens: 150, MaxInputTokens: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func TestGuardedHTTPJourneyBindsOnePreparedBodyAndDurableReplay(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			maximum := int64(10)
			r := newPaidMeterRig(t, mode, &maximum)
			store := &scriptedStore{inner: r.meter.Store}
			r.meter.Store = store
			var sends atomic.Int32
			var sentBody []byte
			r.h.cfg.LLM = testPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
				sends.Add(1)
				var err error
				sentBody, err = io.ReadAll(req.Body)
				if err != nil {
					t.Error(err)
				}
				if err := assertReservedBeforeSend(t, r, store, sentBody, false); err != nil {
					t.Error(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")), Request: req}, nil
			})
			rr := r.chat(call{text: "prepared question", id: idOne, maxTokens: 250})
			if rr.Code != http.StatusOK || sends.Load() != 1 || len(store.admits) != 1 {
				t.Fatalf("admission/stream status=%d sends=%d admits=%d: %s", rr.Code, sends.Load(), len(store.admits), rr.Body.String())
			}
			admitted := store.admits[0]
			if admitted.Prepared == nil || admitted.CallID == "" || admitted.Prepared.ProviderID != "deepseek" ||
				admitted.Prepared.ModelID != "m-fast" || admitted.Prepared.MaxOutputTokens != 150 ||
				admitted.PaidMoney == nil || admitted.PaidMoney.Prepared != *admitted.Prepared {
				t.Fatalf("guarded intent %+v", admitted)
			}
			digest := sha256.Sum256(sentBody)
			if admitted.Prepared.BodySHA256 != hex.EncodeToString(digest[:]) {
				t.Fatalf("sent body differs from reserved digest: %s", sentBody)
			}
			callRec := record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCallCollection, admitted.CallID), &dbo4aicloud.QuestionCallDbo{})
			if err := r.db.Get(r.ctx, callRec); err != nil {
				t.Fatal(err)
			}
			callDBO := callRec.Data().(*dbo4aicloud.QuestionCallDbo)
			if callDBO.Intent.Prepared == nil || callDBO.Intent.Prepared.BodySHA256 != admitted.Prepared.BodySHA256 || callDBO.PaidMoney.State != "reserved" {
				t.Fatalf("durable intent %+v", callDBO)
			}
			res, err := store.Admit(r.ctx, admitted)
			if err != nil || !res.Replayed || sends.Load() != 1 {
				t.Fatalf("durable replay res=%+v err=%v sends=%d", res, err, sends.Load())
			}
			store.admit = func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{Admitted: true, Replayed: true, CallID: admitted.CallID}, nil
			}
			rr = r.chat(call{text: "new prepared object", id: idTwo})
			if rr.Code != http.StatusConflict || sends.Load() != 1 {
				t.Fatalf("replayed new object status=%d sends=%d", rr.Code, sends.Load())
			}
		})
	}
}

func TestGuardedFreeHTTPJourneyReservesPersonalAndGlobalBeforeSend(t *testing.T) {
	for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			maximum := int64(40)
			r := newFreeMoneyRig(t, mode, &maximum)
			store := &scriptedStore{inner: r.meter.Store}
			r.meter.Store = store
			var sends atomic.Int32
			r.h.cfg.LLM = testPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
				sends.Add(1)
				body, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if err := assertReservedBeforeSend(t, r, store, body, true); err != nil {
					t.Error(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")), Request: req}, nil
			})
			rr := r.chat(call{text: "free prepared question", id: idOne})
			if rr.Code != http.StatusOK || sends.Load() != 1 || len(store.admits) != 1 || r.firstMonth("u1") != "2026-10" {
				t.Fatalf("free admission status=%d sends=%d admits=%d first=%s: %s", rr.Code, sends.Load(), len(store.admits), r.firstMonth("u1"), rr.Body.String())
			}
		})
	}
}

func TestAnthropicGuardedHTTPJourneyReservesBeforeWire(t *testing.T) {
	for _, payer := range []string{"paid", "free"} {
		for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce} {
			t.Run(payer+"/"+string(mode), func(t *testing.T) {
				maximum := int64(10)
				var r *meterRig
				if payer == "paid" {
					r = newPaidMeterRig(t, mode, &maximum)
				} else {
					r = newFreeMoneyRig(t, mode, &maximum)
				}
				useAnthropicMeterModel(r)
				store := &scriptedStore{inner: r.meter.Store}
				r.meter.Store = store
				var sends atomic.Int32
				var sentBody []byte
				r.h.cfg.LLM = testAnthropicPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
					sends.Add(1)
					var err error
					sentBody, err = io.ReadAll(req.Body)
					if err != nil {
						return nil, err
					}
					if req.URL.String() != "https://example.invalid/v1/messages" || req.Header.Get("x-api-key") != "fake" {
						t.Errorf("unexpected fake Messages request: %s", req.URL)
					}
					if err := assertReservedBeforeSend(t, r, store, sentBody, payer == "free"); err != nil {
						t.Error(err)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(anthropicTestSSE)), Request: req}, nil
				})
				rr := r.chat(call{text: "original question", id: idOne, maxTokens: 250})
				if rr.Code != http.StatusOK || sends.Load() != 1 || len(store.admits) != 1 {
					t.Fatalf("status=%d sends=%d admits=%d: %s", rr.Code, sends.Load(), len(store.admits), rr.Body.String())
				}
				ref := store.admits[0].Prepared
				if ref == nil || ref.Protocol != "anthropic-messages" || ref.ProviderID != "anthropic" ||
					ref.ModelID != anthropicTestModel || ref.OutputTokenField != "max_tokens" ||
					ref.MaxOutputTokens != 150 || ref.WireRevision != 1 ||
					!strings.Contains(string(sentBody), `"max_tokens":150`) {
					t.Fatalf("wrong prepared identity %+v body=%s", ref, sentBody)
				}
				digest := sha256.Sum256(sentBody)
				if ref.BodySHA256 != hex.EncodeToString(digest[:]) {
					t.Fatal("stored fingerprint differs from outbound bytes")
				}
				res, err := store.Admit(r.ctx, store.admits[0])
				if err != nil || !res.Replayed || sends.Load() != 1 {
					t.Fatalf("replay %+v err=%v sends=%d", res, err, sends.Load())
				}
				store.admit = func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
					return aicloud.AdmitResult{Admitted: true, Replayed: true, CallID: store.admits[0].CallID}, nil
				}
				rr = r.chat(call{text: "second", id: idTwo})
				if rr.Code != http.StatusConflict || sends.Load() != 1 {
					t.Fatalf("replayed call status=%d sends=%d", rr.Code, sends.Load())
				}
			})
		}
	}
}

func TestAnthropicUnknownUsageRetainsReservedLiability(t *testing.T) {
	for _, payer := range []string{"paid", "free"} {
		t.Run(payer, func(t *testing.T) {
			maximum := int64(10)
			var r *meterRig
			if payer == "paid" {
				r = newPaidMeterRig(t, aicloud.MeterEnforce, &maximum)
			} else {
				r = newFreeMoneyRig(t, aicloud.MeterEnforce, &maximum)
			}
			useAnthropicMeterModel(r)
			store := &scriptedStore{inner: r.meter.Store}
			r.meter.Store = store
			var sends atomic.Int32
			r.h.cfg.LLM = testAnthropicPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
				sends.Add(1)
				body, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if err := assertReservedBeforeSend(t, r, store, body, payer == "free"); err != nil {
					t.Error(err)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
						"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")), Request: req}, nil
			})
			_ = r.chat(call{text: "unknown usage", id: idOne})
			if sends.Load() != 1 || len(store.admits) != 1 || len(store.gives) != 0 {
				t.Fatalf("sends=%d admits=%d givebacks=%d", sends.Load(), len(store.admits), len(store.gives))
			}
			if payer == "paid" {
				month := &dbo4aicloud.PaidMoneyMonthDbo{}
				if err := r.db.Get(r.ctx, record.NewRecordWithData(store.admits[0].PaidMoney.CounterKey, month)); err != nil || month.OutstandingMicroEUR != maximum {
					t.Fatalf("paid liability released: %+v err=%v", month, err)
				}
			} else {
				for _, key := range []*record.Key{store.admits[0].FreeMoney.PersonCounterKey, store.admits[0].FreeMoney.GlobalCounterKey} {
					month := &dbo4aicloud.FreeMoneyMonthDbo{}
					if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil || month.OutstandingMicroEUR != maximum {
						t.Fatalf("free liability released: %+v err=%v", month, err)
					}
				}
			}
			account := "acct-pro"
			if payer == "free" {
				account = "acct-free"
			}
			if r.used(account) != 1 {
				t.Fatalf("question count released: %d", r.used(account))
			}
		})
	}
}

func TestAnthropicGuardedRefusalsDoNotSend(t *testing.T) {
	for _, refusal := range []string{"unknown bound", "store failure"} {
		t.Run(refusal, func(t *testing.T) {
			maximum := int64(10)
			r := newPaidMeterRig(t, aicloud.MeterEnforce, &maximum)
			useAnthropicMeterModel(r)
			store := &scriptedStore{inner: r.meter.Store}
			r.meter.Store = store
			var sends atomic.Int32
			r.h.cfg.LLM = testAnthropicPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
				sends.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(anthropicTestSSE)), Request: req}, nil
			})
			if refusal == "unknown bound" {
				r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(context.Context, aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
					return nil, aicloud.ErrPaidBasisUnresolved
				})
			} else {
				store.admit = func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
					return aicloud.AdmitResult{}, errors.New("failed fake commit")
				}
			}
			rr := r.chat(call{text: "refused question", id: idOne})
			if rr.Code == http.StatusOK || sends.Load() != 0 || r.used("acct-pro") != 0 {
				t.Fatalf("refusal status=%d sends=%d count=%d", rr.Code, sends.Load(), r.used("acct-pro"))
			}
		})
	}
}

func TestGuardedPostInvocationFailuresRetainMoneyAndCount(t *testing.T) {
	for _, payer := range []string{"paid", "free"} {
		for _, outcome := range []string{"429", "500", "timeout", "canceled", "silent EOF"} {
			t.Run(payer+"/"+outcome, func(t *testing.T) {
				maximum := int64(40)
				var r *meterRig
				if payer == "paid" {
					r = newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
				} else {
					r = newFreeMoneyRig(t, aicloud.MeterObserve, &maximum)
				}
				store := &scriptedStore{inner: r.meter.Store}
				r.meter.Store = store
				var sends atomic.Int32
				r.h.cfg.LLM = testPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
					sends.Add(1)
					body, err := io.ReadAll(req.Body)
					if err != nil {
						return nil, err
					}
					if err := assertReservedBeforeSend(t, r, store, body, payer == "free"); err != nil {
						t.Error(err)
					}
					switch outcome {
					case "timeout":
						return nil, context.DeadlineExceeded
					case "canceled":
						return nil, context.Canceled
					case "429", "500":
						code := http.StatusTooManyRequests
						if outcome == "500" {
							code = http.StatusInternalServerError
						}
						return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("failed")), Request: req}, nil
					default:
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
					}
				})
				_ = r.chat(call{text: "ambiguous attempted call", id: idOne})
				if sends.Load() != 1 || len(store.gives) != 0 || len(store.admits) != 1 {
					t.Fatalf("after %s sends=%d givebacks=%d admissions=%d", outcome, sends.Load(), len(store.gives), len(store.admits))
				}
				account := "acct-pro"
				if payer == "free" {
					account = "acct-free"
					for _, key := range []*record.Key{store.admits[0].FreeMoney.PersonCounterKey, store.admits[0].FreeMoney.GlobalCounterKey} {
						month := &dbo4aicloud.FreeMoneyMonthDbo{}
						if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil || month.OutstandingMicroEUR != maximum {
							t.Fatalf("free liability released after %s: %+v, %v", outcome, month, err)
						}
					}
				} else {
					month := &dbo4aicloud.PaidMoneyMonthDbo{}
					if err := r.db.Get(r.ctx, record.NewRecordWithData(store.admits[0].PaidMoney.CounterKey, month)); err != nil || month.OutstandingMicroEUR != maximum {
						t.Fatalf("paid liability released after %s: %+v, %v", outcome, month, err)
					}
				}
				if r.used(account) != 1 {
					t.Fatalf("count released after %s: %d", outcome, r.used(account))
				}
			})
		}
	}
}

func TestGuardOwnedMoneyKeysCannotRedirectHandlerAdmission(t *testing.T) {
	for _, payer := range []string{"paid", "free"} {
		t.Run(payer, func(t *testing.T) {
			maximum := int64(40)
			var r *meterRig
			if payer == "paid" {
				r = newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
			} else {
				r = newFreeMoneyRig(t, aicloud.MeterObserve, &maximum)
			}
			store := &scriptedStore{inner: r.meter.Store}
			r.meter.Store = store
			var mutateGuardKeys func()
			if payer == "paid" {
				r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(_ context.Context, input aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
					fence := record.NewKeyWithID("testMoneyFences", "acct-pro")
					month := record.NewKeyWithParentAndID(fence, "months", input.PeriodID)
					mutateGuardKeys = func() { fence.ID = "redirected-account"; month.ID = "redirected-period" }
					return &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: input.ModelID, BoundID: "bound",
						FenceKey: fence, CounterKey: month, BasisRevision: 1, MaxMicroEUR: maximum, Proven: true, Prepared: *input.Prepared}, nil
				})
			} else {
				r.meter.FreeMoneyGuard = aicloud.FreeMoneyGuardFunc(func(_ context.Context, input aicloud.MoneyGuardInput) (*aicloud.FreeMoneyRequest, error) {
					settings := record.NewKeyWithID("fakeFreeSettings", "datatug")
					parent := record.NewKeyWithID("fakeFreePeople", input.UserID)
					person := record.NewKeyWithParentAndID(parent, "months", input.PeriodID)
					global := record.NewKeyWithID("fakeFreeGlobal", input.PeriodID)
					mutateGuardKeys = func() {
						settings.ID = "redirected-settings"
						parent.ID = "redirected-user"
						person.ID = "redirected-period"
						global.ID = "redirected-global"
					}
					return &aicloud.FreeMoneyRequest{Product: input.Product, UserID: input.UserID, AccountID: input.AccountID,
						PeriodID: input.PeriodID, ModelID: input.ModelID, BoundID: "bound", MaxMicroEUR: maximum,
						Proven: true, Prepared: *input.Prepared, SettingsKey: settings, PersonCounterKey: person, GlobalCounterKey: global}, nil
				})
			}
			store.admit = func(ctx context.Context, req aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				mutateGuardKeys() // before the concrete store can take its own snapshot
				if payer == "paid" {
					if req.PaidMoney.FenceKey.ID != "acct-pro" || req.PaidMoney.CounterKey.ID != "2026-10" ||
						req.PaidMoney.CounterKey.Parent().ID != "acct-pro" || req.MoneyCounterKeys[0].ID != "2026-10" {
						return aicloud.AdmitResult{}, fmt.Errorf("handler admitted guard-owned paid keys: %+v", req.PaidMoney)
					}
				} else if req.FreeMoney.SettingsKey.ID != "datatug" || req.FreeMoney.PersonCounterKey.ID != "2026-10" ||
					req.FreeMoney.PersonCounterKey.Parent().ID != "u1" || req.FreeMoney.GlobalCounterKey.ID != "2026-10" ||
					req.MoneyCounterKeys[0].ID != "2026-10" || req.MoneyCounterKeys[1].ID != "2026-10" {
					return aicloud.AdmitResult{}, fmt.Errorf("handler admitted guard-owned free keys: %+v", req.FreeMoney)
				}
				return store.inner.Admit(ctx, req)
			}
			rr := r.chat(call{text: "immutable keys", id: idOne})
			if rr.Code != http.StatusOK || r.modelCalls() != 1 {
				t.Fatalf("admission failed after guard mutated original keys: %d %s", rr.Code, rr.Body.String())
			}
			if payer == "paid" {
				month := &dbo4aicloud.PaidMoneyMonthDbo{}
				key := record.NewKeyWithParentAndID(record.NewKeyWithID("testMoneyFences", "acct-pro"), "months", "2026-10")
				if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil || month.OutstandingMicroEUR != maximum {
					t.Fatalf("paid reservation moved: %+v, %v", month, err)
				}
			} else {
				for _, key := range []*record.Key{
					record.NewKeyWithParentAndID(record.NewKeyWithID("fakeFreePeople", "u1"), "months", "2026-10"),
					record.NewKeyWithID("fakeFreeGlobal", "2026-10"),
				} {
					month := &dbo4aicloud.FreeMoneyMonthDbo{}
					if err := r.db.Get(r.ctx, record.NewRecordWithData(key, month)); err != nil || month.OutstandingMicroEUR != maximum {
						t.Fatalf("free reservation moved: %+v, %v", month, err)
					}
				}
			}
		})
	}
}

func TestCloneGuardKeyRejectsUnsupportedComponents(t *testing.T) {
	for _, key := range []*record.Key{nil, record.NewKeyWithID("money", 42), record.NewKeyWithID("money", "bad%2Fid"),
		record.NewKeyWithParentAndID(record.NewKeyWithID("money", 42), "months", "2026-10")} {
		if cloned, err := cloneGuardKey(key); err == nil || cloned != nil {
			t.Fatalf("unsupported money key accepted: %+v", key)
		}
	}
}

func TestGuardedUnknownPriceAndModelMismatchDoNotSend(t *testing.T) {
	maximum := int64(10)
	r := newPaidMeterRig(t, aicloud.MeterObserve, &maximum)
	store := &scriptedStore{inner: r.meter.Store}
	r.meter.Store = store
	var sends atomic.Int32
	r.h.cfg.LLM = testPreparedRouter(t, func(req *http.Request) (*http.Response, error) {
		sends.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})
	r.meter.MoneyGuard = aicloud.MoneyGuardFunc(func(context.Context, aicloud.MoneyGuardInput) (*aicloud.PaidMoneyRequest, error) {
		return nil, aicloud.ErrPaidBasisUnresolved
	})
	if rr := r.chat(call{text: "unpriced", id: idOne}); rr.Code != http.StatusServiceUnavailable || sends.Load() != 0 || len(store.admits) != 0 {
		t.Fatalf("unknown price status=%d sends=%d admits=%d", rr.Code, sends.Load(), len(store.admits))
	}
	r.meter.DefaultModel = "other"
	r.meter.Models["other"] = aicloud.ModelWeight{Class: "fast", Weight: 1}
	if rr := r.chat(call{text: "mismatch", id: idTwo}); rr.Code != http.StatusServiceUnavailable || sends.Load() != 0 || len(store.admits) != 0 {
		t.Fatalf("model mismatch status=%d sends=%d admits=%d", rr.Code, sends.Load(), len(store.admits))
	}
}
