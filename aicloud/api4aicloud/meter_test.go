// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/strongo/aichat/ai"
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

func TestMeter_aQuestionCountsForItsWeight(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.meter.Weight = 4 })
	if got := r.answer(r.chat(call{text: "q"})); got.Used != 4 {
		t.Fatalf("allowance = %+v", got)
	}
	// 4 + 4 does not fit in 7.
	ref := r.refusal(r.chat(call{text: "q2"}), http.StatusTooManyRequests)
	if ref.Limit.Reason != aicloud.ReasonMonthly {
		t.Errorf("refusal = %+v", ref)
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
	member := aicloud.Payer{AccountID: "team-1", AccountTitle: "Example Org", Kind: "organisation", Plan: "team", MonthlyLimit: 0, Trusted: true, CanUpgrade: false}
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def = member })
	rr := r.chat(call{text: "q"})
	ref := r.refusal(rr, http.StatusTooManyRequests)
	if ref.Limit.CanUpgrade || ref.Limit.UpgradeURL != "" || !ref.Limit.OwnKeyWorks || ref.Limit.Payer != "organisation" || ref.Limit.AccountTitle != "Example Org" {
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
	var resp struct{ Allowance ai.Allowance }
	_ = json.Unmarshal(r.usage(call{}).Body.Bytes(), &resp)
	if resp.Allowance.Used != 7 || resp.Allowance.Limit != 7 || resp.Allowance.Unit != "questions" {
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
		name       string
		mutate     func(*meterRig)
		c          call
		status     int
		code       string
		reason     string
		hasFigures bool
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
			_, hasResets := raw["limit"]["resetsAt"]
			if hasUsed != tc.hasFigures || hasResets != tc.hasFigures {
				t.Errorf("figures present = %v/%v, want %v: %s", hasUsed, hasResets, tc.hasFigures, rr.Body.String())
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
	// A plan that lists no model serves the default and nothing named.
	r2 := newMeterRig(t, func(r *meterRig) { r.resolver.def.Models = nil })
	r2.answer(r2.chat(call{text: "q"}))
	r2.refusal(r2.chat(call{text: "q2", model: "m-fast"}), http.StatusForbidden)
}

func TestMeter_theInputCeilingIsAboutTheEstimateOfOneCall(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: strings.Repeat("x", 2400)})) // exactly 600 estimated tokens
	r.refusal(r.chat(call{text: strings.Repeat("y", 2404)}), http.StatusRequestEntityTooLarge)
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
	freeNone.MonthlyLimit, proNone.MonthlyLimit = 0, 0
	for name, tc := range map[string]struct {
		mutate func(*meterRig)
		status int
		reason string
	}{
		"the free number is zero": {func(r *meterRig) { r.resolver.def = freeNone }, 429, aicloud.ReasonMonthly},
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
		rr := r.chat(call{text: "q"})
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		if r.modelCalls() != 0 || r.used("acct-pro") != 0 {
			t.Error("a misconfigured meter admits nothing")
		}
		// A decision call has no output ceiling to be missing.
		if rr := r.decide(call{text: "q"}); rr.Code != http.StatusOK {
			t.Errorf("decision: %d %s", rr.Code, rr.Body.String())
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
		latencyOf.ReplaceAllString(r.decide(call{text: "q1"}).Body.String(), `"latency":0,`),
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
	for _, c := range []call{{text: "q1"}, {text: "q2", model: "m-slow"}} {
		rr := r.chat(c)
		if rr.Code != http.StatusOK {
			t.Fatalf("observing must serve: %d %s", rr.Code, rr.Body.String())
		}
	}
	if rr := r.decide(call{text: "q1"}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d", rr.Code)
	}
	if got := r.used("acct-free"); got != 11 {
		t.Errorf("used = %d, want 9 + 2 observed", got)
	}
	// The max-tokens ceiling is not applied while observing: a client sees today's answers.
	if got := r.llm.last.Load().MaxTokens; got <= 300 {
		t.Errorf("max tokens = %d", got)
	}
	// Observing records a give-back like enforcing does.
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q3"})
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
	for name, mode := range map[string]aicloud.MeterMode{"observing": aicloud.MeterObserve, "enforcing": aicloud.MeterEnforce, "off": aicloud.MeterOff, "unset": ""} {
		t.Run(name, func(t *testing.T) {
			neverAsked := aicloud.PayerResolverFunc(func(context.Context, aicloud.PayerRequest) (aicloud.Payer, error) {
				t.Error("the meter of another product must not be consulted")
				return aicloud.Payer{}, errors.New("not asked")
			})
			got := sneatTranscripts(t, func(cfg *Config) {
				cfg.Meters = map[string]*aicloud.Meter{"datatug": {
					Mode: mode, Resolver: neverAsked, Store: &scriptedStore{}, CountKey: rigCountKey,
				}}
			})
			for i := range sneatGolden {
				if got[i] != sneatGolden[i] {
					t.Errorf("transcript %d differs.\n--- got ---\n%s\n--- want ---\n%s", i, got[i], sneatGolden[i])
				}
			}
		})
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
	err := (Config{Meters: map[string]*aicloud.Meter{"datatug": {Mode: aicloud.MeterEnforce}}}).Validate()
	if err == nil || !strings.Contains(err.Error(), `"datatug"`) {
		t.Errorf("err = %v", err)
	}
}
