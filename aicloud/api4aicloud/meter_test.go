// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
)

const (
	idOne   = "11111111-1111-4111-8111-111111111111"
	idTwo   = "22222222-2222-4222-8222-222222222222"
	idThree = "33333333-3333-4333-8333-333333333333"
)

var nov1 = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

// seedCount writes an account's count for October.
func (r *meterRig) seedCount(account string, d *dbo4aicloud.QuestionCountDbo) {
	r.t.Helper()
	err := r.db.RunReadwriteTransaction(r.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(rigCountKey(account, "2026-10"), d))
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// ---- the count ----

func TestMeter_aQuestionIsCountedOnceAcrossItsCalls(t *testing.T) {
	r := newMeterRig(t, nil)

	// The first answer says one question is used.
	rr := r.chat(call{text: "how many orders?", id: idOne})
	got := r.answer(rr)
	if want := (ai.Allowance{Unit: "questions", Used: 1, Limit: 7, ResetsAt: nov1}); got == nil || *got != want {
		t.Fatalf("allowance on the last event = %+v, want %+v", got, want)
	}
	// The provider's own usage still reaches the client, beside the allowance.
	events := decodeSSE(t, rr.Body.String())
	if u := events[len(events)-1].Usage; u.InputTokens != 10 || u.OutputTokens != 20 {
		t.Errorf("usage = %+v", u)
	}
	c, ok := r.readCount("acct-pro", "2026-10")
	if !ok || c.V != 1 || c.PeriodID != "2026-10" || c.Used != 1 || c.Questions != 1 || c.ByMember["u1"] != 1 || !c.ResetsAt.Equal(nov1) {
		t.Fatalf("count = %+v", c)
	}

	// The model is called twice more to answer the same question (an agent loop), and
	// the decision call of the same question comes too: still one question.
	for i := 0; i < 2; i++ {
		if got := r.answer(r.chat(call{text: "how many orders?", id: idOne})); got.Used != 1 {
			t.Fatalf("a later call of the question: %+v", got)
		}
	}
	if rr := r.decide(call{text: "how many orders?", id: idOne}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d %s", rr.Code, rr.Body.String())
	}
	if used := r.used("acct-pro"); used != 1 {
		t.Fatalf("used = %d, want 1 for one question", used)
	}
	q, _ := r.readQuestion("u1", "i-"+idOne)
	if q.ChatCalls != 3 || q.DecisionCalls != 1 || q.OpenCalls != 4 || q.Generation != 1 {
		t.Errorf("question = %+v", q)
	}

	// The next question, from anywhere, is the second.
	if got := r.answer(r.chat(call{text: "and last month?", id: idTwo})); got.Used != 2 {
		t.Fatalf("second question: %+v", got)
	}
	if c, _ := r.readCount("acct-pro", "2026-10"); c.Used != 2 || c.Questions != 2 || c.ByMember["u1"] != 2 {
		t.Errorf("count = %+v", c)
	}
	if r.readDay("u1") != 2 {
		t.Errorf("the person's day = %d, want 2", r.readDay("u1"))
	}
	// The token allowance is replaced, not added to: it was neither read nor written.
	if len(r.tokens.calls) != 0 {
		t.Errorf("the token allowance was used: %v", r.tokens.calls)
	}
}

func TestMeter_liveUUIDRefusesReboundPayerAndRevokedMembership(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: "q", id: idOne}))
	r.resolver.mu.Lock()
	r.resolver.def = aicloud.Payer{AccountID: "team-1", Kind: "organisation", Plan: "team", MonthlyLimit: 7, Models: []string{"m-fast"}, Trusted: true}
	r.resolver.mu.Unlock()
	rr := r.chat(call{text: "q", id: idOne, account: "team-1"})
	ref := r.refusal(rr, http.StatusConflict)
	if ref.Error.Code != aicloud.ReasonQuestionContextChanged || !strings.Contains(ref.Error.Message, "fresh UUID") || strings.Contains(rr.Body.String(), "\"limit\"") {
		t.Fatalf("changed payer refusal = %s", rr.Body.String())
	}
	if r.modelCalls() != 1 || r.used("acct-pro") != 1 {
		t.Fatal("changed payer reached model or changed original count")
	}
	if _, found := r.readCount("team-1", "2026-10"); found {
		t.Fatal("changed payer got a count")
	}
	// A revoked membership can resolve back to personal, but cannot resume the
	// Team-bound live generation either.
	r.answer(r.chat(call{text: "new", id: idTwo, account: "team-1"}))
	r.resolver.mu.Lock()
	r.resolver.def = proPayer
	r.resolver.mu.Unlock()
	rr = r.chat(call{text: "new", id: idTwo})
	ref = r.refusal(rr, http.StatusConflict)
	if ref.Error.Code != aicloud.ReasonQuestionContextChanged || r.modelCalls() != 2 {
		t.Fatalf("revoked membership = %s", rr.Body.String())
	}
	if c, _ := r.readCount("team-1", "2026-10"); c.Used != 1 {
		t.Fatalf("Team count changed: %+v", c)
	}
}

func TestMeter_liveUUIDContextChangePrecedesModelClassRefusal(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: "q", id: idOne}))
	r.resolver.mu.Lock()
	r.resolver.def = aicloud.Payer{
		AccountID: "team-1", Kind: "organisation", Plan: "team", MonthlyLimit: 7,
		Models: []string{"m-dear"}, Trusted: true,
	}
	r.resolver.mu.Unlock()
	rr := r.chat(call{text: "q", id: idOne, account: "team-1"})
	ref := r.refusal(rr, http.StatusConflict)
	if ref.Error.Code != aicloud.ReasonQuestionContextChanged || strings.Contains(rr.Body.String(), `"limit"`) {
		t.Fatalf("changed payer must precede model_class: %s", rr.Body.String())
	}
	if r.modelCalls() != 1 || r.used("acct-pro") != 1 {
		t.Fatal("changed payer reached the model or changed the original count")
	}
	if _, found := r.readCount("team-1", "2026-10"); found {
		t.Fatal("changed payer got a count")
	}
}

func TestMeter_legacyDigestPayerChangeHasAnActionable409(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: "same message"}))
	r.resolver.mu.Lock()
	r.resolver.def = aicloud.Payer{
		AccountID: "team-1", Kind: "organisation", Plan: "team", MonthlyLimit: 7,
		Models: []string{"m-fast"}, Trusted: true,
	}
	r.resolver.mu.Unlock()
	rr := r.chat(call{text: "same message", account: "team-1"})
	ref := r.refusal(rr, http.StatusConflict)
	message := ref.Error.Message
	for _, action := range []string{"fresh UUID", "own AI key", "new message", "wait"} {
		if !strings.Contains(message, action) {
			t.Fatalf("legacy recovery missing %q: %s", action, message)
		}
	}
	if strings.Contains(rr.Body.String(), `"limit"`) || r.modelCalls() != 1 || r.used("acct-pro") != 1 {
		t.Fatalf("legacy changed payer refusal changed state: %s", rr.Body.String())
	}
	if _, found := r.readCount("team-1", "2026-10"); found {
		t.Fatal("changed payer got a count")
	}
	r.answer(r.chat(call{text: "genuinely new message", account: "team-1"}))
	if r.modelCalls() != 2 || r.used("team-1") != 1 {
		t.Fatal("a new legacy digest did not start a counted question")
	}
}

func TestMeter_unreadableLiveContextFailsClosedBeforeModel(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{contextChanged: func(context.Context, aicloud.AdmitRequest) (bool, error) {
			return false, errors.New("question history unreadable")
		}}
	})
	rr := r.chat(call{text: "q", id: idOne})
	if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 || r.used("acct-pro") != 0 {
		t.Fatalf("unreadable live context = %d %s", rr.Code, rr.Body.String())
	}
}

func TestMeter_transactionalContextCheckCatchesAConcurrentRebind(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{Refusal: aicloud.ReasonQuestionContextChanged}, nil
		}}
	})
	rr := r.chat(call{text: "q", id: idOne})
	ref := r.refusal(rr, http.StatusConflict)
	if ref.Error.Code != aicloud.ReasonQuestionContextChanged || strings.Contains(rr.Body.String(), `"limit"`) || r.modelCalls() != 0 {
		t.Fatalf("racing payer binding = %s", rr.Body.String())
	}
}

func TestMeter_liveUUIDRefusesProductSwitch(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.cfg = func(c *Config) { c.Meters["sneat"] = r.meter }
	})
	r.answer(r.chat(call{text: "q", id: idOne}))
	rr := r.chat(call{text: "q", id: idOne, product: "sneat"})
	if ref := r.refusal(rr, http.StatusConflict); ref.Error.Code != aicloud.ReasonQuestionContextChanged || r.modelCalls() != 1 {
		t.Fatalf("product switch = %s", rr.Body.String())
	}
	// A legacy digest intentionally includes the product. It has a separate key.
	r.answer(r.chat(call{text: "legacy", product: "sneat"}))
}

// What a question counts for is the weight of the model it runs on, from the meter's table;
// the number of questions asked is not weighted.
func TestMeter_aQuestionCountsForTheWeightOfItsModel(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = []string{"m-fast", "m-dear"} })
	if got := r.answer(r.chat(call{text: "q1", model: "m-fast"})); got.Used != 1 {
		t.Fatalf("a fast model counts one: %+v", got)
	}
	if got := r.answer(r.chat(call{text: "q2", model: "m-dear"})); got.Used != 5 {
		t.Fatalf("a dear model counts its own weight on top: %+v", got)
	}
	c, _ := r.readCount("acct-pro", "2026-10")
	if c.Used != 5 || c.Questions != 2 || c.ByMember["u1"] != 5 {
		t.Errorf("count = %+v: used is weighted, questions are not", c)
	}
	if q, _ := r.readQuestion("u1", aicloud.QuestionKey("u1", "datatug", "", "q2")); q.Weight != 4 {
		t.Errorf("the question keeps the weight it counted: %+v", q)
	}
	// Another dear question does not fit in 7: 5 + 4 > 7. A fast one still does.
	ref := r.refusal(r.chat(call{text: "q3", model: "m-dear"}), http.StatusTooManyRequests)
	if ref.Limit.Reason != aicloud.ReasonMonthly || *ref.Limit.Used != 5 {
		t.Errorf("refusal = %+v", ref)
	}
	if got := r.answer(r.chat(call{text: "q4", model: "m-fast"})); got.Used != 6 {
		t.Fatalf("allowance = %+v", got)
	}
	// A fast question that fails is given back.
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q5", model: "m-fast"})
	if r.used("acct-pro") != 6 {
		t.Errorf("used = %d", r.used("acct-pro"))
	}
}

func TestMeter_aLaterHeavierModelAddsOnlyItsWeightDifference(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = []string{"m-fast", "m-dear"} })
	id := "00000000-0000-4000-8000-000000000061"
	if rr := r.decide(call{id: id, text: "q"}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d %s", rr.Code, rr.Body.String())
	}
	if got := r.answer(r.chat(call{id: id, text: "q", model: "m-dear"})); got.Used != 4 {
		t.Fatalf("a heavier call raises the question's weight to four: %+v", got)
	}
	if c, _ := r.readCount("acct-pro", "2026-10"); c.Used != 4 || c.Questions != 1 {
		t.Errorf("count = %+v", c)
	}
}

func TestMeter_aHeavierCallThatCannotFitLeavesTheQuestionAvailableToALighterModel(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def.Models = []string{"m-fast", "m-dear"}
		r.resolver.def.MonthlyLimit = 2
	})
	id := "00000000-0000-4000-8000-000000000062"
	r.decide(call{id: id, text: "q"})
	ref := r.refusal(r.chat(call{id: id, text: "q", model: "m-dear"}), http.StatusTooManyRequests)
	if ref.Limit.Reason != aicloud.ReasonMonthly || *ref.Limit.Used != 1 || *ref.Limit.Left != 1 || r.modelCalls() != 0 {
		t.Fatalf("heavier call must be refused before the model runs: %+v", ref)
	}
	if got := r.answer(r.chat(call{id: id, text: "q", model: "m-fast"})); got.Used != 1 {
		t.Errorf("lighter call still fits: %+v", got)
	}
}

func TestMeter_aHeavierCallAcrossMonthsChargesCurrentCount(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = []string{"m-fast", "m-dear"} })
	id := "00000000-0000-4000-8000-000000000063"
	r.clock = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	r.decide(call{id: id, text: "q"})
	r.clock = r.clock.Add(15 * time.Second)
	if got := r.answer(r.chat(call{id: id, text: "q", model: "m-dear"})); got.Used != 3 || got.Limit != 7 {
		t.Fatalf("the answer shows the current month: %+v", got)
	}
	if c, _ := r.readCount("acct-pro", "2026-10"); c.Used != 1 || c.Questions != 1 {
		t.Errorf("original count = %+v", c)
	}
	if c, _ := r.readCount("acct-pro", "2026-11"); c.Used != 3 || c.Questions != 0 {
		t.Errorf("admission count = %+v", c)
	}
}

func TestMeter_aPreAdmissionRefusalFailsClosedWhenItsFiguresCannotBeRead(t *testing.T) {
	boom := errors.New("counter unavailable")
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{count: func(context.Context, *record.Key) (aicloud.QuestionCount, error) {
			return aicloud.QuestionCount{}, boom
		}}
	})
	rr := r.chat(call{text: "q", model: "unknown"})
	if rr.Code != http.StatusServiceUnavailable || r.modelCalls() != 0 {
		t.Fatalf("an unreadable allowance fails closed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestRefusalFiguresRequiresTheSettingsAndCount(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	call := questionCall{product: "datatug", userID: "u1", now: now}
	boom := errors.New("down")
	for name, tc := range map[string]struct {
		payer aicloud.Payer
		key   func(string, string) *record.Key
		free  aicloud.FreeAllowanceSettings
		store *scriptedStore
		fail  bool
	}{
		"no account":                {payer: aicloud.Payer{}, key: rigCountKey, store: &scriptedStore{}, fail: true},
		"free settings unavailable": {payer: freePayer, key: rigCountKey, free: aicloud.FreeAllowanceSettingsFunc(func(context.Context, string) (aicloud.FreeAllowances, error) { return aicloud.FreeAllowances{}, boom }), store: &scriptedStore{}, fail: true},
		"first month unavailable":   {payer: freePayer, key: rigCountKey, free: &freeSettings{allowances: aicloud.FreeAllowances{FirstMonth: 3}}, store: &scriptedStore{first: func(context.Context, string, string) (string, error) { return "", boom }}, fail: true},
		"count unavailable": {payer: proPayer, key: rigCountKey, store: &scriptedStore{count: func(context.Context, *record.Key) (aicloud.QuestionCount, error) {
			return aicloud.QuestionCount{}, boom
		}}, fail: true},
		"free figures": {payer: freePayer, key: rigCountKey, free: &freeSettings{allowances: aicloud.FreeAllowances{FirstMonth: 3, LaterMonths: 2}}, store: &scriptedStore{first: func(context.Context, string, string) (string, error) { return "2026-09", nil }, count: func(context.Context, *record.Key) (aicloud.QuestionCount, error) {
			return aicloud.QuestionCount{Used: 1}, nil
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			m := &aicloud.Meter{CountKey: tc.key, FreeAllowances: tc.free, Store: tc.store}
			got, err := refusalFigures(ctx, m, tc.payer, call)
			if tc.fail {
				if err == nil {
					t.Fatalf("expected refusal figures to fail: %+v", got)
				}
				return
			}
			if err != nil || got.Limit != 2 || got.Used != 1 {
				t.Fatalf("figures = %+v, %v", got, err)
			}
		})
	}
}

func TestMeter_aGivenBackQuestionReturnsItsWeight(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = []string{"m-dear"} })
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q", model: "m-dear"})
	if r.used("acct-pro") != 0 {
		t.Errorf("used = %d, want 0 after the weight is given back", r.used("acct-pro"))
	}
}

// A request that names no model counts at the weight of the product's default model.
func TestMeter_aRequestThatNamesNoModelCountsTheDefaultModelsWeight(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.meter.Models["m-fast"] = aicloud.ModelWeight{Class: "fast", Weight: 2}
	})
	for i, model := range []string{"", ai.ModelAuto} {
		if got := r.answer(r.chat(call{text: "q" + model, model: model})); got.Used != int64(2*(i+1)) {
			t.Fatalf("model %q: %+v", model, got)
		}
	}
	// A decision call runs on no model the client names: it counts the default's weight too.
	r.decide(call{text: "a decision"})
	if r.used("acct-pro") != 6 {
		t.Errorf("used = %d, want 6", r.used("acct-pro"))
	}
}

// A model the table does not know is refused and nothing is counted, whatever the plan
// lists: there is never a default weight.
func TestMeter_aModelTheTableDoesNotKnowIsRefusedAndNothingIsCounted(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def.Models = []string{"m-fast", "m-unlisted"}
		r.resolver.def.ModelClasses = []string{"fast", "dear"}
	})
	ref := r.refusal(r.chat(call{text: "q", model: "m-unlisted"}), http.StatusForbidden)
	if ref.Limit.Reason != aicloud.ReasonModelClass || ref.Error.Code != ai.ErrCodeInvalid {
		t.Errorf("refusal = %+v", ref)
	}
	if r.modelCalls() != 0 || r.used("acct-pro") != 0 || r.readDay("u1") != 0 {
		t.Error("nothing is sent to a model and nothing is counted")
	}
}

// A model of the table that the plan does not include is refused; the plan names its
// models by name or by class.
func TestMeter_aModelOutsideThePayersSetIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		payer  func(*aicloud.Payer)
		status int
	}{
		"no models listed":                {func(p *aicloud.Payer) { p.Models = nil }, http.StatusForbidden},
		"another model listed":            {func(p *aicloud.Payer) { p.Models = []string{"m-fast"} }, http.StatusForbidden},
		"another class listed":            {func(p *aicloud.Payer) { p.Models, p.ModelClasses = nil, []string{"fast"} }, http.StatusForbidden},
		"the model listed by name":        {func(p *aicloud.Payer) { p.Models = []string{"m-dear"} }, http.StatusOK},
		"the model listed by its class":   {func(p *aicloud.Payer) { p.Models, p.ModelClasses = nil, []string{"dear"} }, http.StatusOK},
		"the model's name in the classes": {func(p *aicloud.Payer) { p.Models, p.ModelClasses = nil, []string{"m-dear"} }, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, func(r *meterRig) { tc.payer(&r.resolver.def) })
			rr := r.chat(call{text: "q", model: "m-dear"})
			if rr.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rr.Code, tc.status, rr.Body.String())
			}
			if tc.status == http.StatusForbidden && (r.modelCalls() != 0 || r.used("acct-pro") != 0) {
				t.Error("a refusal sends nothing to a model and counts nothing")
			}
		})
	}
}

// Observing refuses nothing, and never counts a made-up weight: a call whose model is not
// in the table or not in the plan is served and left uncounted, with a line in the log.
func TestMeter_observingServesAModelItCannotWeighAndCountsNothing(t *testing.T) {
	logs := capturedLogs(t)
	r := newMeterRig(t, func(r *meterRig) { r.meter.Mode = aicloud.MeterObserve })
	for _, model := range []string{"m-unlisted", "m-dear"} { // unknown; known but not in the plan
		if rr := r.chat(call{text: "q " + model, model: model}); rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", model, rr.Code, rr.Body.String())
		}
	}
	if r.used("acct-pro") != 0 {
		t.Errorf("nothing is counted at a made-up weight: used = %d", r.used("acct-pro"))
	}
	if r.modelCalls() != 2 {
		t.Errorf("model calls = %d", r.modelCalls())
	}
	if got := logs(); !strings.Contains(got, "not counted") || strings.Contains(got, "m-unlisted") {
		t.Errorf("one line says why, without the client's words: %q", got)
	}
}

func TestMeter_theSecondPersonOfAnAccountCountsAgainstTheSamePool(t *testing.T) {
	pool := aicloud.Payer{AccountID: "team-1", AccountTitle: "Team", Kind: "organisation", Plan: "team", MonthlyLimit: 5, Models: []string{"m-fast"}, Trusted: true}
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = pool })
	r.answer(r.chat(call{user: "ann", text: "q1"}))
	if got := r.answer(r.chat(call{user: "bob", text: "q2"})); got.Used != 2 {
		t.Fatalf("allowance = %+v", got)
	}
	c, _ := r.readCount("team-1", "2026-10")
	if c.ByMember["ann"] != 1 || c.ByMember["bob"] != 1 || c.Used != 2 {
		t.Errorf("count = %+v", c)
	}
}

// ---- a sign-in that is not trusted ----

func TestMeter_aCrowdOfUnverifiedSignInsIsRefusedBeforeAnythingIsSpent(t *testing.T) {
	// Many different callers, each with an email sign-in that was never confirmed (made-up count).
	const crowd = 120
	unverified := freePayer
	unverified.Trusted = false
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def = unverified
		r.resolver.byUser["federated"] = freePayer // a federated sign-in
		r.resolver.byUser["confirmed"] = freePayer // an email that was confirmed
	})
	for i := 0; i < crowd; i++ {
		ref := r.refusal(r.chat(call{user: fmt.Sprintf("throwaway-%d", i), text: "hi"}), http.StatusForbidden)
		if ref.Error.Code != ai.ErrCodeInvalid || ref.Limit.Reason != aicloud.ReasonUnverified {
			t.Fatalf("refusal %d = %+v", i, ref)
		}
	}
	if r.modelCalls() != 0 || len(r.tokens.calls) != 0 {
		t.Errorf("model calls %d, token writes %v", r.modelCalls(), r.tokens.calls)
	}
	if _, ok := r.readCount("acct-free", "2026-10"); ok {
		t.Error("the free budget (the account's count) must be untouched")
	}
	if n := len(r.resolver.asked()); n != crowd {
		t.Errorf("resolver asked %d times", n)
	}

	for _, user := range []string{"federated", "confirmed"} {
		if got := r.answer(r.chat(call{user: user, text: "hi"})); got == nil || got.Limit != 3 {
			t.Errorf("%s: %+v", user, got)
		}
	}
	if r.modelCalls() != 2 {
		t.Errorf("model calls = %d", r.modelCalls())
	}
}

// ---- a free person's two allowances ----

func TestMeter_aFreePersonHasOneAllowanceForTheFirstMonthAndAnotherAfterIt(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def = freePayer
		r.free.allowances = aicloud.FreeAllowances{FirstMonth: 3, LaterMonths: 2}
	})
	if r.firstMonth("u1") != "" {
		t.Fatal("nothing is recorded before the first question")
	}
	// The first month: three, then the body says what is used up.
	for i := 1; i <= 3; i++ {
		got := r.answer(r.chat(call{text: fmt.Sprintf("q%d", i)}))
		if got.Used != int64(i) || got.Limit != 3 {
			t.Fatalf("question %d of the first month: %+v", i, got)
		}
	}
	if r.firstMonth("u1") != "2026-10" {
		t.Errorf("first month = %q", r.firstMonth("u1"))
	}
	ref := r.refusal(r.chat(call{text: "q4"}), http.StatusTooManyRequests)
	if l := ref.Limit; l.Reason != aicloud.ReasonMonthly || *l.Limit != 3 || *l.Used != 3 || *l.Left != 0 || l.Plan != "free" {
		t.Errorf("limit = %+v", l)
	}
	// The usage endpoint and the refusal say the same number.
	if got := usageLimit(t, r.usage(call{})); got != 3 {
		t.Errorf("usage limit in the first month = %d", got)
	}

	// The next month: the later number, whatever was used.
	r.clock = nov1.Add(time.Hour)
	if got := usageLimit(t, r.usage(call{})); got != 2 {
		t.Errorf("usage limit in a later month = %d", got)
	}
	for i := 1; i <= 2; i++ {
		got := r.answer(r.chat(call{text: fmt.Sprintf("n%d", i)}))
		if got.Used != int64(i) || got.Limit != 2 {
			t.Fatalf("question %d of the later month: %+v", i, got)
		}
	}
	ref = r.refusal(r.chat(call{text: "n3"}), http.StatusTooManyRequests)
	if *ref.Limit.Limit != 2 || *ref.Limit.Used != 2 {
		t.Errorf("limit = %+v", ref.Limit)
	}
	// The first month was written once, with the first question, and not again.
	if r.firstMonth("u1") != "2026-10" {
		t.Errorf("first month = %q", r.firstMonth("u1"))
	}
	// Another person's first month is their own: this month is theirs.
	if got := r.answer(r.chat(call{user: "u2", text: "q"})); got.Limit != 3 {
		t.Errorf("a new person in a later month has a first month of their own: %+v", got)
	}
	if r.firstMonth("u2") != "2026-11" {
		t.Errorf("u2 first month = %q", r.firstMonth("u2"))
	}
}

// usageLimit is the limit on the allowance of GET /v0/ai/usage.
func usageLimit(t *testing.T, rr *httptest.ResponseRecorder) int64 {
	t.Helper()
	var resp cloudproto.UsageResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || rr.Code != http.StatusOK || resp.Allowance == nil {
		t.Fatalf("usage: %d %s", rr.Code, rr.Body.String())
	}
	return resp.Allowance.Limit
}

// A later call of a free person's question reports the limit that applies, as the first did.
func TestMeter_aLaterCallOfAFreeQuestionReportsTheSameLimit(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = freePayer })
	r.answer(r.chat(call{text: "q", id: idOne}))
	if got := r.answer(r.chat(call{text: "q", id: idOne})); got.Limit != 3 || got.Used != 1 {
		t.Errorf("allowance = %+v", got)
	}
}

func TestMeter_theFreeNumbersAreNeverANoCeiling(t *testing.T) {
	for name, allowances := range map[string]aicloud.FreeAllowances{
		"both unset":         {},
		"the first is zero":  {FirstMonth: 0, LaterMonths: 5},
		"the first negative": {FirstMonth: -1, LaterMonths: 5},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, func(r *meterRig) { r.resolver.def = freePayer; r.free.allowances = allowances })
			ref := r.refusal(r.chat(call{text: "q"}), http.StatusTooManyRequests)
			if ref.Limit.Reason != aicloud.ReasonMonthly || *ref.Limit.Limit > 0 {
				t.Errorf("refusal = %+v", ref)
			}
			if r.modelCalls() != 0 || r.firstMonth("u1") != "" {
				t.Error("nothing is served, counted or recorded")
			}
		})
	}
	// Zero in a later month admits nothing either, though the first month had room.
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def = freePayer
		r.free.allowances = aicloud.FreeAllowances{FirstMonth: 2, LaterMonths: 0}
	})
	r.answer(r.chat(call{text: "q"}))
	r.clock = nov1
	r.refusal(r.chat(call{text: "q2"}), http.StatusTooManyRequests)
}

func TestMeter_aFreeAllowanceThatCannotBeReadAdmitsNothing(t *testing.T) {
	logs := capturedLogs(t)
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = freePayer; r.free.err = errors.New("settings down") })
	for what, rr := range map[string]*httptest.ResponseRecorder{"chat": r.chat(call{text: "q"}), "decision": r.decide(call{text: "q"}), "usage": r.usage(call{})} {
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) || strings.Contains(rr.Body.String(), "settings down") {
			t.Errorf("%s: %d %s", what, rr.Code, rr.Body.String())
		}
	}
	if r.modelCalls() != 0 || r.used("acct-free") != 0 || r.firstMonth("u1") != "" {
		t.Error("nothing is served, counted or recorded")
	}
	if !strings.Contains(logs(), "settings down") {
		t.Errorf("the failure is logged: %q", logs())
	}
}

func TestMeter_aFirstMonthThatCannotBeReadAnswers503(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def = freePayer
		r.store = &scriptedStore{inner: r.store, first: func(context.Context, string, string) (string, error) { return "", errors.New("down") }}
	})
	if rr := r.usage(call{}); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("usage: %d %s", rr.Code, rr.Body.String())
	}
}

// Only a free payer's numbers come from the port. Every refusal carries the monthly
// figures, so even a pre-admission refusal reads the free settings.
func TestMeter_theFreeAllowancesAreReadForFreeRefusalFigures(t *testing.T) {
	r := newMeterRig(t, nil) // a Pro payer
	r.answer(r.chat(call{text: "q"}))
	r.decide(call{text: "q2"})
	r.usage(call{})
	if r.free.read() != 0 {
		t.Errorf("a paying account read the free allowances %d times", r.free.read())
	}

	unverified := freePayer
	unverified.Trusted = false
	for name, c := range map[string]struct {
		payer  aicloud.Payer
		call   call
		status int
	}{
		"unverified":    {unverified, call{text: "q"}, http.StatusForbidden},
		"a model":       {freePayer, call{text: "q", model: "m-unlisted"}, http.StatusForbidden},
		"a large input": {freePayer, call{text: strings.Repeat("x", 4000)}, http.StatusRequestEntityTooLarge},
	} {
		r2 := newMeterRig(t, func(r *meterRig) { r.resolver.def = c.payer })
		r2.refusal(r2.chat(c.call), c.status)
		if r2.free.read() != 1 {
			t.Errorf("%s: a free refusal read the allowances %d times, want 1", name, r2.free.read())
		}
	}
}

// Observing refuses nothing, so it has no use for the free numbers, and it does not start a
// person's first month: that starts with the first question admitted under enforcing.
func TestMeter_observingDoesNotStartAFirstMonth(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.meter.Mode = aicloud.MeterObserve
		r.resolver.def = freePayer
		r.free.err = errors.New("not asked")
	})
	if rr := r.chat(call{text: "q"}); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if r.firstMonth("u1") != "" || r.free.read() != 0 {
		t.Errorf("first month %q, reads %d", r.firstMonth("u1"), r.free.read())
	}
	if r.used("acct-free") != 1 {
		t.Errorf("the observed question is counted: %d", r.used("acct-free"))
	}
}

// A question given back leaves the first month it started: the question was admitted.
func TestMeter_aGivenBackFirstQuestionLeavesTheFirstMonth(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = freePayer })
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q"})
	if r.used("acct-free") != 0 || r.firstMonth("u1") != "2026-10" {
		t.Errorf("used %d, first month %q", r.used("acct-free"), r.firstMonth("u1"))
	}
}

// ---- the limit ----

func TestMeter_atTheLimitTheBodyTellsWhatToDo(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.MonthlyLimit = 2 })
	r.answer(r.chat(call{text: "q1"}))
	r.answer(r.chat(call{text: "q2"}))

	rr := r.chat(call{text: "q3"})
	want := `{"error":{"code":"quota","message":"Your included AI questions are used up. They reset on 1 November (UTC). Your own AI key works now. To get more, see https://upgrade.test/plans."},` +
		`"limit":{"v":1,"reason":"monthly","capped":false,"unit":"questions","payer":"personal","accountId":"acct-pro","accountTitle":"Pro Person","plan":"pro","used":2,"limit":2,"left":0,"resetsAt":"2026-11-01T00:00:00Z","ownKeyWorks":true,"canUpgrade":true,"upgradeUrl":"https://upgrade.test/plans"}}`
	if rr.Code != http.StatusTooManyRequests || strings.TrimSpace(rr.Body.String()) != want {
		t.Fatalf("status %d, body:\n%s\nwant:\n%s", rr.Code, rr.Body.String(), want)
	}
	if rr.Header().Get("Content-Type") != "application/json" {
		t.Errorf("content type = %q", rr.Header().Get("Content-Type"))
	}
	if r.modelCalls() != 2 {
		t.Errorf("nothing may be sent to a model at the limit: %d calls", r.modelCalls())
	}
	if r.used("acct-pro") != 2 {
		t.Error("nothing is counted at the limit")
	}
	if _, ok := r.readQuestion("u1", aicloud.QuestionKey("u1", "datatug", "", "q3")); ok {
		t.Error("a refused question leaves no record")
	}
}

func TestMeter_aMemberWhoCannotUpgradeIsToldWhoCan(t *testing.T) {
	member := aicloud.Payer{AccountID: "team-1", AccountTitle: "Example Org", Kind: "organisation", Plan: "team", MonthlyLimit: 0, Models: []string{"m-fast"}, Trusted: true, CanUpgrade: false}
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = member })
	rr := r.chat(call{text: "q"})
	ref := r.refusal(rr, http.StatusTooManyRequests)
	if ref.Limit.CanUpgrade || ref.Limit.UpgradeURL != r.meter.UpgradeURL || !ref.Limit.OwnKeyWorks || ref.Limit.Payer != "organisation" || ref.Limit.AccountTitle != "Example Org" {
		t.Errorf("limit = %+v", ref.Limit)
	}
	if !strings.Contains(ref.Error.Message, "administrator") || strings.Contains(ref.Error.Message, "upgrade.test") {
		t.Errorf("message = %q", ref.Error.Message)
	}
}

func TestMeter_aNewMonthStartsAtZeroWithNoWrite(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.MonthlyLimit = 1 })
	r.answer(r.chat(call{text: "q1"}))
	r.refusal(r.chat(call{text: "q2"}), http.StatusTooManyRequests)

	r.clock = nov1
	rr := r.usage(call{})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unit":"questions","used":0,"limit":1`) {
		t.Fatalf("usage = %d %s", rr.Code, rr.Body.String())
	}
	if _, ok := r.readCount("acct-pro", "2026-11"); ok {
		t.Error("reading the allowance of a new month must not write")
	}
	if got := r.answer(r.chat(call{text: "q3"})); got.Used != 1 || !got.ResetsAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("allowance = %+v", got)
	}
	if c, ok := r.readCount("acct-pro", "2026-11"); !ok || c.Used != 1 {
		t.Errorf("november count = %+v", c)
	}
	if c, _ := r.readCount("acct-pro", "2026-10"); c.Used != 1 {
		t.Errorf("october count must stand: %+v", c)
	}
}

func TestMeter_aCappedAccountIsRefusedWhateverIsLeft(t *testing.T) {
	r := newMeterRig(t, nil)
	r.seedCount("acct-pro", &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-10", Used: 2, Questions: 2, Capped: true, ResetsAt: nov1})
	ref := r.refusal(r.chat(call{text: "q"}), http.StatusTooManyRequests)
	l := ref.Limit
	if l.Reason != aicloud.ReasonMonthly || !l.Capped || l.Used == nil || *l.Used != 7 || l.Left == nil || *l.Left != 0 || l.Limit == nil || *l.Limit != 7 {
		t.Errorf("limit = %+v", l)
	}
	if !strings.Contains(ref.Error.Message, "early") {
		t.Errorf("message = %q", ref.Error.Message)
	}
	if r.modelCalls() != 0 {
		t.Error("a capped account reaches no model")
	}
	// A reader of the usage endpoint sees nothing left.
	var resp cloudproto.UsageResponse
	_ = json.Unmarshal(r.usage(call{}).Body.Bytes(), &resp)
	if resp.Allowance == nil || resp.Allowance.Used != 7 || resp.Allowance.Limit != 7 || resp.Allowance.Unit != "questions" {
		t.Errorf("usage allowance = %+v", resp.Allowance)
	}
}

func TestMeter_theRefusalSentenceCanBeTheHostsOwn(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.resolver.def.MonthlyLimit = 0
		r.meter.RefusalMessage = func(ref aicloud.Refusal) string {
			return fmt.Sprintf("host says %s for %s until %s", ref.Reason, ref.Payer.AccountID, ref.ResetsAt.Format("2006-01-02"))
		}
	})
	ref := r.refusal(r.chat(call{text: "q"}), http.StatusTooManyRequests)
	if ref.Error.Message != "host says monthly for acct-pro until 2026-11-01" {
		t.Errorf("message = %q", ref.Error.Message)
	}
}

// ---- the other refusals ----

func TestMeter_everyRefusalHasItsStatusAndCode(t *testing.T) {
	long := strings.Repeat("x", 2404) // about 601 tokens against a ceiling of 600
	unverified := freePayer
	unverified.Trusted = false
	type tc struct {
		name     string
		mutate   func(*meterRig)
		c        call
		status   int
		code     string
		reason   string
		hasReset bool
	}
	for _, tc := range []tc{
		{"month used up", func(r *meterRig) { r.resolver.def.MonthlyLimit = 0 }, call{text: "q"}, 429, "quota", aicloud.ReasonMonthly, true},
		{"day used up", func(r *meterRig) { r.meter.DailyQuestions = 0 }, call{text: "q"}, 429, "quota", aicloud.ReasonDaily, true},
		{"unverified", func(r *meterRig) { r.resolver.def = unverified }, call{text: "q"}, 403, "invalid", aicloud.ReasonUnverified, false},
		{"model not included", nil, call{text: "q", model: "m-slow"}, 403, "invalid", aicloud.ReasonModelClass, false},
		{"too large", nil, call{text: long}, 413, "invalid", aicloud.ReasonTooLarge, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMeterRig(t, tc.mutate)
			rr := r.chat(tc.c)
			ref := r.refusal(rr, tc.status)
			if ref.Error.Code != tc.code || ref.Limit.Reason != tc.reason || ref.Limit.V != 1 || ref.Limit.Unit != "questions" || ref.Error.Message == "" {
				t.Errorf("refusal = %+v", ref)
			}
			var raw map[string]map[string]any
			_ = json.Unmarshal(rr.Body.Bytes(), &raw)
			_, hasUsed := raw["limit"]["used"]
			_, hasLimit := raw["limit"]["limit"]
			_, hasLeft := raw["limit"]["left"]
			_, hasResets := raw["limit"]["resetsAt"]
			if !hasUsed || !hasLimit || !hasLeft || hasResets != tc.hasReset {
				t.Errorf("figures present = %v/%v/%v, reset = %v: %s", hasUsed, hasLimit, hasLeft, hasResets, rr.Body.String())
			}
			if r.modelCalls() != 0 || r.used("acct-pro")+r.used("acct-free") != 0 {
				t.Error("a refusal sends nothing to a model and counts nothing")
			}
		})
	}
}

func TestMeter_theDayCeilingTellsTheDay(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.meter.DailyQuestions = 1 })
	r.answer(r.chat(call{text: "q1"}))
	ref := r.refusal(r.chat(call{text: "q2"}), http.StatusTooManyRequests)
	l := ref.Limit
	// The figures are the account's month; the date is when the day's limit lifts.
	if l.Reason != aicloud.ReasonDaily || l.Used == nil || *l.Used != 1 || *l.Limit != 7 || *l.Left != 6 ||
		l.ResetsAt == nil || !l.ResetsAt.Equal(time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("limit = %+v", l)
	}
	if !strings.Contains(ref.Error.Message, "6 October (UTC)") {
		t.Errorf("message = %q", ref.Error.Message)
	}
}

func TestMeter_theModelAPlanIncludes(t *testing.T) {
	r := newMeterRig(t, nil)
	for _, model := range []string{"", ai.ModelAuto, "m-fast"} {
		r.answer(r.chat(call{text: "q " + model, model: model}))
	}
	if r.modelCalls() != 3 {
		t.Errorf("model calls = %d", r.modelCalls())
	}
	// A plan that lists no model cannot serve even the implicit default.
	r2 := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = nil })
	r2.refusal(r2.chat(call{text: "q"}), http.StatusForbidden)
	r2.refusal(r2.chat(call{text: "q-auto", model: ai.ModelAuto}), http.StatusForbidden)
	r2.refusal(r2.chat(call{text: "q2", model: "m-fast"}), http.StatusForbidden)
	if r2.modelCalls() != 0 {
		t.Fatal("disallowed default reached provider")
	}
}

func TestMeter_theInputCeilingIsAboutTheEstimateOfOneCall(t *testing.T) {
	r := newMeterRig(t, nil)
	// The call carries its product ("datatug") and the role of its message ("user") besides
	// the text: 11 characters, counted with all the rest.
	const envelope = len("datatug") + len("user")
	r.answer(r.chat(call{text: strings.Repeat("x", 2400-envelope)})) // exactly 600 estimated tokens
	r.refusal(r.chat(call{text: strings.Repeat("y", 2404-envelope)}), http.StatusRequestEntityTooLarge)
	// The system prompt and every message count, not only the last.
	r.refusal(r.chat(call{messages: []ai.Message{
		{Role: ai.RoleUser, Text: strings.Repeat("a", 2000)},
		{Role: ai.RoleAssistant, Text: strings.Repeat("b", 400)},
		{Role: ai.RoleUser, Text: strings.Repeat("c", 40)},
	}}), http.StatusRequestEntityTooLarge)
}

func TestMeter_theOutputCeilingCapsWhatTheModelIsAsked(t *testing.T) {
	r := newMeterRig(t, nil)
	for requested, want := range map[int]int{0: 300, 5000: 300, 100: 100, 300: 300} {
		r.answer(r.chat(call{text: fmt.Sprintf("q%d", requested), maxTokens: requested}))
		if got := r.llm.last.Load().MaxTokens; got != want {
			t.Errorf("max tokens asked for %d: model got %d, want %d", requested, got, want)
		}
	}
}

// ---- limit 0 admits nothing ----

func TestMeter_aLimitOfZeroAdmitsNothing(t *testing.T) {
	freeNone, proNone := freePayer, proPayer
	proNone.MonthlyLimit = 0
	for name, tc := range map[string]struct {
		mutate func(*meterRig)
		status int
		reason string
	}{
		"the free number is zero": {func(r *meterRig) { r.resolver.def = freeNone; r.free.allowances = aicloud.FreeAllowances{} }, 429, aicloud.ReasonMonthly},
		"a paid record says zero": {func(r *meterRig) { r.resolver.def = proNone }, 429, aicloud.ReasonMonthly},
		"no questions a day":      {func(r *meterRig) { r.meter.DailyQuestions = 0 }, 429, aicloud.ReasonDaily},
		"no input accepted":       {func(r *meterRig) { r.meter.MaxInputTokens = 0 }, 413, aicloud.ReasonTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, tc.mutate)
			ref := r.refusal(r.chat(call{text: "q"}), tc.status)
			if ref.Limit.Reason != tc.reason {
				t.Errorf("reason = %q, want %q", ref.Limit.Reason, tc.reason)
			}
			// The decision endpoint admits the same way.
			ref = r.refusal(r.decide(call{text: "q"}), tc.status)
			if ref.Limit.Reason != tc.reason {
				t.Errorf("decision reason = %q, want %q", ref.Limit.Reason, tc.reason)
			}
			if r.modelCalls() != 0 {
				t.Error("nothing is sent to a model")
			}
		})
	}

	t.Run("no output ceiling", func(t *testing.T) {
		r := newMeterRig(t, func(r *meterRig) { r.meter.MaxOutputTokens = 0 })
		for what, rr := range map[string]*httptest.ResponseRecorder{"chat": r.chat(call{text: "q"}), "decision": r.decide(call{text: "q"})} {
			if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) {
				t.Fatalf("%s: %d %s", what, rr.Code, rr.Body.String())
			}
		}
		if r.modelCalls() != 0 || r.used("acct-pro") != 0 {
			t.Error("a misconfigured meter admits nothing")
		}
	})
}

// ---- one question, no ID ----

func TestMeter_oneQuestionWithNoID(t *testing.T) {
	const retryPrompt = "The previous attempt returned nothing. Please answer again."

	t.Run("a decision and a chat with the same text are one question", func(t *testing.T) {
		r := newMeterRig(t, nil)
		r.decide(call{text: "how many orders?"})
		r.answer(r.chat(call{text: "how many orders?"}))
		if r.used("acct-pro") != 1 {
			t.Fatalf("used = %d, want 1", r.used("acct-pro"))
		}
		q, ok := r.readQuestion("u1", aicloud.QuestionKey("u1", "datatug", "", "how many orders?"))
		if !ok || q.ChatCalls != 1 || q.DecisionCalls != 1 {
			t.Errorf("question = %+v", q)
		}
	})

	t.Run("the retry of an empty turn, with another text, is a second question", func(t *testing.T) {
		r := newMeterRig(t, nil)
		r.answer(r.chat(call{text: "how many orders?"}))
		r.answer(r.chat(call{text: retryPrompt}))
		if r.used("acct-pro") != 2 {
			t.Fatalf("used = %d, want 2, as written", r.used("acct-pro"))
		}
	})

	t.Run("with an ID on all three it is one question", func(t *testing.T) {
		r := newMeterRig(t, nil)
		r.decide(call{text: "how many orders?", id: idThree})
		r.answer(r.chat(call{text: "how many orders?", id: idThree}))
		r.answer(r.chat(call{text: retryPrompt, id: idThree}))
		if r.used("acct-pro") != 1 {
			t.Fatalf("used = %d, want 1", r.used("acct-pro"))
		}
	})

	t.Run("an ID that is not a UUID is not a key", func(t *testing.T) {
		r := newMeterRig(t, nil)
		r.answer(r.chat(call{text: "q1", id: "same"}))
		r.answer(r.chat(call{text: "q2", id: "same"}))
		if r.used("acct-pro") != 2 {
			t.Fatalf("used = %d, want 2", r.used("acct-pro"))
		}
	})

	t.Run("the last user message is the question, not the first or a tool result", func(t *testing.T) {
		r := newMeterRig(t, nil)
		msgs := func(final string) []ai.Message {
			return []ai.Message{
				{Role: ai.RoleUser, Text: "earlier question"},
				{Role: ai.RoleAssistant, Text: "an answer"},
				{Role: ai.RoleUser, Text: final},
				{Role: ai.RoleTool, ToolResults: []ai.ToolResult{{Content: "rows"}}},
			}
		}
		r.answer(r.chat(call{messages: msgs("final")}))
		r.answer(r.chat(call{messages: msgs("final")}))
		if r.used("acct-pro") != 1 {
			t.Fatalf("used = %d, want 1", r.used("acct-pro"))
		}
	})
}

func TestMeter_aKeyIsNotAnUnlimitedNumberOfCalls(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.meter.MaxChatCalls, r.meter.MaxDecisionCalls = 2, 1 })
	for i := 0; i < 5; i++ {
		r.answer(r.chat(call{text: "same", id: idOne}))
	}
	// 2 calls, 2 calls, 1 call: three questions.
	if r.used("acct-pro") != 3 {
		t.Errorf("used = %d, want 3", r.used("acct-pro"))
	}
	r.decide(call{text: "same", id: idOne})
	r.decide(call{text: "same", id: idOne})
	if r.used("acct-pro") != 4 { // the third question's key had its chat calls open; its decision cap is 1
		t.Errorf("used = %d, want 4", r.used("acct-pro"))
	}
}

// ---- hints ----

func TestMeter_hintsGoToTheResolverAsHints(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: "q", project: "  proj-1 ", account: "team-9"}))
	r.answer(r.chat(call{text: "q2"}))
	r.answer(r.chat(call{text: "q3", project: strings.Repeat("p", 129), account: strings.Repeat("a", 129)}))
	asked := r.resolver.asked()
	if len(asked) != 3 {
		t.Fatalf("asked %d times", len(asked))
	}
	if a := asked[0]; a.UserID != "u1" || a.Product != "datatug" || a.ProjectHint != "proj-1" || a.AccountHint != "team-9" || !a.Now.Equal(r.clock) {
		t.Errorf("request 1 = %+v", a)
	}
	if a := asked[1]; a.ProjectHint != "" || a.AccountHint != "" {
		t.Errorf("no hint is no hint: %+v", a)
	}
	if a := asked[2]; a.ProjectHint != "" || a.AccountHint != "" {
		t.Errorf("a hint that is not an identifier is ignored: %+v", a)
	}
	// The usage endpoint reads the same hints.
	r.usage(call{account: "team-9"})
	if got := r.resolver.asked(); got[len(got)-1].AccountHint != "team-9" {
		t.Errorf("usage request = %+v", got[len(got)-1])
	}
}

func TestMeter_aHintThatIsNotAnIdentifierIsIgnored(t *testing.T) {
	for hint, want := range map[string]string{
		"proj-1":                 "proj-1",
		"Team_9-b":               "Team_9-b",
		"  padded  ":             "padded",
		"a/b":                    "",
		"has space":              "",
		"../up":                  "",
		"a.b":                    "",
		"caf\u00e9":              "",
		"":                       "",
		strings.Repeat("a", 128): strings.Repeat("a", 128),
		strings.Repeat("a", 129): "",
	} {
		r := newMeterRig(t, nil)
		r.answer(r.chat(call{text: "q", project: hint, account: hint}))
		a := r.resolver.asked()[0]
		if a.ProjectHint != want || a.AccountHint != want {
			t.Errorf("hint %q reached the resolver as %q and %q, want %q", hint, a.ProjectHint, a.AccountHint, want)
		}
	}
}

func TestRequestChars(t *testing.T) {
	type inner struct {
		S string
		B jsonv1.RawMessage
	}
	type sample struct {
		Str    string
		Bytes  []byte
		Arr    [2]byte
		Strs   []string
		Map    map[string]string
		Ptr    *inner
		NilPtr *inner
		Any    any
		NilAny any
		Num    int
		Flag   bool
		Nested []inner
	}
	v := sample{
		Str: "abc", Bytes: []byte("de"), Arr: [2]byte{1, 2}, Strs: []string{"f", "gh"},
		Map: map[string]string{"ij": "klm"}, Ptr: &inner{S: "n", B: jsonv1.RawMessage("op")}, Any: "qrs",
		Num: 99999, Flag: true, Nested: []inner{{S: "t"}, {B: jsonv1.RawMessage("uv")}},
	}
	// 3 + 2 + 2 + 3 + 5 + 3 + 3 + 3: strings, bytes, array bytes, slices, a map's keys and
	// values, a pointer, an interface and a slice of structs; numbers and flags carry nothing.
	if got := requestChars(reflect.ValueOf(v)); got != 24 {
		t.Errorf("requestChars = %d, want 24", got)
	}
	if got := requestChars(reflect.ValueOf(inner{})); got != 0 {
		t.Errorf("an empty value is 0: %d", got)
	}
}

func TestMeterInputTokens(t *testing.T) {
	req := ai.ChatRequest{Product: "p", System: strings.Repeat("s", 40), Messages: []ai.Message{{Role: ai.RoleUser, Text: strings.Repeat("m", 35)}}, ResponseSchema: jsonv1.RawMessage(strings.Repeat("x", 100))}
	// 1 + 40 + 4 + 35 + 100 = 180 characters, 4 to a token.
	if got := meterInputTokens(req); got != 45 {
		t.Errorf("meterInputTokens = %d, want 45", got)
	}
	// It is not the estimate that serves the token allowance, which leaves the schema out.
	if got := int64(estimatedInputChars(req) / estimatedCharsPerToken); got != 18 {
		t.Errorf("the estimate of the token allowance changed: %d", got)
	}
}

func TestMeter_theRateLimiterStillComesFirst(t *testing.T) {
	limiter := aicloud.NewRateLimiter(1, 0)
	r := newMeterRig(t, func(r *meterRig) {
		r.cfg = func(c *Config) { c.RateLimiter = limiter }
	})
	release, ok := limiter.Acquire("u1", r.clock)
	if !ok {
		t.Fatal("setup")
	}
	defer release()
	rr := r.chat(call{text: "q"})
	if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), `"code":"rate_limited"`) {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if len(r.resolver.asked()) != 0 {
		t.Error("a rate-limited request must not reach the meter")
	}
}

// ---- observe ----

// observeTranscript is what the client of product "datatug" sees for a chat, a
// decision and a usage request.
func observeTranscript(r *meterRig) string {
	out := []string{
		r.chat(call{text: "q1"}).Body.String(),
		r.chat(call{text: "q2"}).Body.String(),
		normalizeMeasuredLatency(r.decide(call{text: "q1"}).Body.String()),
		r.usage(call{}).Body.String(),
		strings.Join(r.tokens.calls, "; "),
	}
	return strings.Join(out, "\n--\n")
}

func TestMeter_observingChangesNothingTheClientSees(t *testing.T) {
	control := newMeterRig(t, func(r *meterRig) { r.cfg = func(c *Config) { c.Meters = nil } })
	want := observeTranscript(control)

	r := newMeterRig(t, func(r *meterRig) { r.meter.Mode = aicloud.MeterObserve })
	if got := observeTranscript(r); got != want {
		t.Fatalf("observing changed what the client sees.\n--- observing ---\n%s\n--- not metered ---\n%s", got, want)
	}
	if !strings.Contains(want, `"unit":"tokens"`) {
		t.Fatal("the control must be answered in tokens")
	}
	// What was observed: the questions, counted against the payer.
	if c, _ := r.readCount("acct-pro", "2026-10"); c.Used != 2 || c.Questions != 2 || c.ByMember["u1"] != 2 {
		t.Errorf("count = %+v", c)
	}
	if _, ok := r.readQuestion("u1", aicloud.QuestionKey("u1", "datatug", "", "q1")); !ok {
		t.Error("the question record is written when observing")
	}
}

func TestMeter_observingRefusesNothing(t *testing.T) {
	unverified := freePayer
	unverified.Trusted = false
	unverified.MonthlyLimit = 0
	r := newMeterRig(t, func(r *meterRig) {
		r.meter.Mode = aicloud.MeterObserve
		r.resolver.def = unverified
		r.meter.DailyQuestions = 0
		r.meter.MaxInputTokens = 0
		r.meter.MaxOutputTokens = 0
	})
	r.seedCount("acct-free", &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-10", Used: 9, Questions: 9, Capped: true, ResetsAt: nov1})
	for _, c := range []call{{text: "q1"}, {text: "q2", model: "m-slow"}, {text: "q3"}} {
		rr := r.chat(c)
		if rr.Code != http.StatusOK {
			t.Fatalf("observing must serve: %d %s", rr.Code, rr.Body.String())
		}
	}
	if rr := r.decide(call{text: "q1"}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d", rr.Code)
	}
	if got := r.used("acct-free"); got != 11 {
		t.Errorf("used = %d, want 9 + 2 observed (the one on a model the table does not know is served uncounted)", got)
	}
	// The max-tokens ceiling is not applied while observing: a client sees today's answers.
	if got := r.llm.last.Load().MaxTokens; got <= 300 {
		t.Errorf("max tokens = %d", got)
	}
	// Observing records a give-back like enforcing does.
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q4"})
	if got := r.used("acct-free"); got != 11 {
		t.Errorf("a failed question observed is given back: used = %d", got)
	}
}

func TestMeter_observingNeverFailsACall(t *testing.T) {
	for name, mutate := range map[string]func(*meterRig){
		"the payer cannot be told": func(r *meterRig) { r.resolver.err = errors.New("plan unreadable") },
		"the store fails": func(r *meterRig) {
			r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, errors.New("store down")
			}}
		},
		"the store is contended": func(r *meterRig) {
			r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, aicloud.ErrContended
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, func(r *meterRig) {
				r.meter.Mode = aicloud.MeterObserve
				mutate(r)
			})
			rr := r.chat(call{text: "q"})
			if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unit":"tokens"`) {
				t.Fatalf("observing must serve exactly as before: %d %s", rr.Code, rr.Body.String())
			}
			if rr := r.decide(call{text: "q"}); rr.Code != http.StatusOK {
				t.Fatalf("decision: %d", rr.Code)
			}
			if r.modelCalls() != 1 {
				t.Errorf("model calls = %d", r.modelCalls())
			}
		})
	}
}

// The switch is a date: at the instant, the same request is answered in questions.
func TestMeter_theSwitchToEnforceIsADate(t *testing.T) {
	var switchAt time.Time
	r := newMeterRig(t, func(r *meterRig) {
		r.meter.Mode = aicloud.MeterObserve
		switchAt = r.clock.Add(48 * time.Hour)
		r.meter.EnforceFrom = switchAt
	})
	before := r.chat(call{text: "q1"})
	if !strings.Contains(before.Body.String(), `"unit":"tokens"`) {
		t.Fatalf("before the instant: %s", before.Body.String())
	}

	r.clock = switchAt.Add(-time.Nanosecond)
	if rr := r.chat(call{text: "q2"}); !strings.Contains(rr.Body.String(), `"unit":"tokens"`) {
		t.Fatalf("an instant before: %s", rr.Body.String())
	}
	tokenCalls := len(r.tokens.calls)

	r.clock = switchAt
	got := r.answer(r.chat(call{text: "q3"}))
	if got == nil || got.Unit != "questions" || got.Used != 3 {
		t.Fatalf("at the instant: %+v (the two observed questions count)", got)
	}
	if len(r.tokens.calls) != tokenCalls {
		t.Errorf("after the instant the token allowance is not used: %v", r.tokens.calls[tokenCalls:])
	}
}

// ---- a product without the question meter ----

func TestMeter_aProductWithNoMeterOrAnOffMeterIsUntouched(t *testing.T) {
	neverAsked := aicloud.PayerResolverFunc(func(context.Context, aicloud.PayerRequest) (aicloud.Payer, error) {
		t.Error("the meter of another product, or one that is off, must not be consulted")
		return aicloud.Payer{}, errors.New("not asked")
	})
	check := func(t *testing.T, product string, mode aicloud.MeterMode) {
		got := sneatTranscripts(t, func(cfg *Config) {
			cfg.Meters = map[string]*aicloud.Meter{product: testMeter(mode, neverAsked, &scriptedStore{})}
		})
		for i := range sneatGolden {
			if got[i] != sneatGolden[i] {
				t.Errorf("transcript %d differs.\n--- got ---\n%s\n--- want ---\n%s", i, got[i], sneatGolden[i])
			}
		}
	}
	// A meter on another product, in every mode, changes nothing about the product driven.
	for name, mode := range map[string]aicloud.MeterMode{"observing": aicloud.MeterObserve, "enforcing": aicloud.MeterEnforce, "off": aicloud.MeterOff, "unset": ""} {
		t.Run("another product "+name, func(t *testing.T) { check(t, "datatug", mode) })
	}
	// And a meter that is off, or has no mode, on the product that is driven itself, changes
	// nothing either: the same answers and the same counter writes.
	for name, mode := range map[string]aicloud.MeterMode{"off": aicloud.MeterOff, "unset": ""} {
		t.Run("the product itself "+name, func(t *testing.T) { check(t, "sneat", mode) })
	}
}

func TestMeter_aMeterThatCannotRunStopsTheHost(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewHandler must refuse a meter that is on and has no resolver")
		}
	}()
	NewHandler(Config{Meters: map[string]*aicloud.Meter{"datatug": {Mode: aicloud.MeterObserve}}})
}

func TestConfig_Validate_meters(t *testing.T) {
	ok := &aicloud.Meter{Mode: aicloud.MeterOff}
	if err := (Config{Meters: map[string]*aicloud.Meter{"datatug": ok}}).Validate(); err != nil {
		t.Errorf("an off meter is valid: %v", err)
	}
	// The records of a metered product are named "<product>_<user>_...": a product with a '_'
	// could name another's. An off meter does not write them.
	underscore := func(mode aicloud.MeterMode) error {
		return (Config{Meters: map[string]*aicloud.Meter{"data_tug": testMeter(mode, &recordingResolver{}, &scriptedStore{})}}).Validate()
	}
	for _, mode := range []aicloud.MeterMode{aicloud.MeterObserve, aicloud.MeterEnforce} {
		if err := underscore(mode); err == nil || !strings.Contains(err.Error(), `"data_tug"`) {
			t.Errorf("a %s meter on a product with a '_': %v", mode, err)
		}
	}
	if err := underscore(aicloud.MeterOff); err != nil {
		t.Errorf("an off meter on a product with a '_' is fine: %v", err)
	}
	err := (Config{Meters: map[string]*aicloud.Meter{"datatug": {Mode: aicloud.MeterEnforce}}}).Validate()
	if err == nil || !strings.Contains(err.Error(), `"datatug"`) {
		t.Errorf("err = %v", err)
	}
}

// ---- the input ceiling holds for every field a call sends to the model ----

func TestMeter_theInputCeilingCountsEveryFieldTheModelIsSent(t *testing.T) {
	big := strings.Repeat("x", 2600) // about 650 estimated tokens against a ceiling of 600
	short := ai.Message{Role: ai.RoleUser, Text: "short"}
	for name, edit := range map[string]func(*ai.ChatRequest){
		"a response schema":      func(req *ai.ChatRequest) { req.ResponseSchema = jsonv1.RawMessage(`"` + big + `"`) },
		"the name of a context":  func(req *ai.ChatRequest) { req.Context = []ai.ContextBlock{{Name: big}} },
		"the scope of a context": func(req *ai.ChatRequest) { req.Context = []ai.ContextBlock{{Scope: big}} },
		"the id of a tool call": func(req *ai.ChatRequest) {
			req.Messages = []ai.Message{{Role: ai.RoleAssistant, ToolCalls: []ai.ToolCall{{ID: big}}}, short}
		},
		"the id of a tool result": func(req *ai.ChatRequest) {
			req.Messages = []ai.Message{{Role: ai.RoleTool, ToolResults: []ai.ToolResult{{CallID: big}}}, short}
		},
		"metadata":                  func(req *ai.ChatRequest) { req.Metadata = map[string]string{"k": big} },
		"a part of the client info": func(req *ai.ChatRequest) { req.ClientContext = &ai.ClientContext{Locale: big} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, nil)
			ref := r.refusal(r.chat(call{messages: []ai.Message{short}, edit: edit}), http.StatusRequestEntityTooLarge)
			if ref.Limit.Reason != aicloud.ReasonTooLarge {
				t.Errorf("refusal = %+v", ref)
			}
			if r.modelCalls() != 0 || r.used("acct-pro") != 0 {
				t.Error("a refusal sends nothing to a model and counts nothing")
			}
		})
	}
}
