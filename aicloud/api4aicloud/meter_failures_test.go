// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// waitFor waits for a channel to close, failing the test instead of hanging.
func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// ---- give-back ----

func TestMeter_aQuestionWhoseOnlyCallFailsBeforeOutputIsGivenBack(t *testing.T) {
	down := errors.New("upstream down")
	started := ai.Event{Type: ai.EventStarted, Provider: "fake", Model: "m-fast"}
	delta := ai.Event{Type: ai.EventTextDelta, Text: "partial"}
	for name, tc := range map[string]struct {
		llm      *fakeLLM
		wantUsed int64
	}{
		"fails before the stream starts":        {&fakeLLM{err: down}, 0},
		"the upstream closes with nothing":      {&fakeLLM{}, 0},
		"fails after starting, no output":       {&fakeLLM{events: []ai.Event{started}, err: down}, 0},
		"closes after starting, no output":      {&fakeLLM{events: []ai.Event{started}}, 0},
		"fails in the middle of an answer":      {&fakeLLM{events: []ai.Event{started, delta}, err: down}, 1},
		"closes in the middle of an answer":     {&fakeLLM{events: []ai.Event{started, delta}}, 1},
		"a mid-answer warning is not a failure": {&fakeLLM{events: []ai.Event{started, delta, {Type: ai.EventError, Error: &ai.Error{Code: "x"}}, {Type: ai.EventCompleted}}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, nil)
			r.llm.inner = tc.llm
			r.chat(call{text: "q"})
			if got := r.used("acct-pro"); got != tc.wantUsed {
				t.Fatalf("used = %d, want %d", got, tc.wantUsed)
			}
			q, ok := r.readQuestion("u1", aicloud.QuestionKey("u1", "datatug", "", "q"))
			if !ok || q.GivenBack != (tc.wantUsed == 0) {
				t.Errorf("question = %+v", q)
			}
			// The day's count keeps the admission either way.
			if r.readDay("u1") != 1 {
				t.Errorf("day = %d, want 1", r.readDay("u1"))
			}
		})
	}
}

func TestMeter_aCallAdmittedAfterAGiveBackCountsTheQuestionAgain(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.chain = decision.Chain{Providers: []decision.Provider{fakeDecider{name: "jev", err: errors.New("engine down")}}}
	})
	// The decision call fails with nothing else admitted: back to zero.
	if rr := r.decide(call{text: "q", id: idOne}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d", rr.Code)
	}
	if r.used("acct-pro") != 0 {
		t.Fatalf("used = %d, want 0", r.used("acct-pro"))
	}
	// The chat call of the same question is then counted again.
	if got := r.answer(r.chat(call{text: "q", id: idOne})); got.Used != 1 {
		t.Fatalf("allowance = %+v", got)
	}
	if r.readDay("u1") != 2 {
		t.Errorf("the day counts both admissions: %d", r.readDay("u1"))
	}
}

// hookDecider runs something inside the decision call, then fails.
type hookDecider struct {
	run func()
	err error
}

func (hookDecider) Name() string { return "jev" }
func (h hookDecider) Decide(context.Context, decision.Request) (decision.Decision, bool, error) {
	h.run()
	return decision.Decision{}, false, h.err
}

// A decision call fails while the chat call of the same question is admitted: the
// question ends at 1, never at 0.
func TestMeter_aDecisionThatFailsWhileTheChatCallIsAdmittedLeavesTheQuestionAtOne(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.chain = decision.Chain{Providers: []decision.Provider{hookDecider{
			err: errors.New("engine down"),
			run: func() { r.answer(r.chat(call{text: "q", id: idOne})) },
		}}}
	})
	if rr := r.decide(call{text: "q", id: idOne}); rr.Code != http.StatusOK {
		t.Fatalf("decision: %d", rr.Code)
	}
	if got := r.used("acct-pro"); got != 1 {
		t.Fatalf("used = %d, want 1: the question ends at 1, never at 0", got)
	}
	if q, _ := r.readQuestion("u1", "i-"+idOne); q.GivenBack || q.OpenCalls != 2 {
		t.Errorf("question = %+v", q)
	}
}

func TestMeter_aDecisionThatAbstainsIsAnAnswerNotAFailure(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.chain = decision.Chain{Providers: []decision.Provider{fakeDecider{name: "rules", ok: false}}}
	})
	r.decide(call{text: "q"})
	if r.used("acct-pro") != 1 {
		t.Errorf("used = %d, want 1", r.used("acct-pro"))
	}
}

// A question the person walks away from is counted, whether or not the model had started.
// The client goes away when the request's context is cancelled, as the server's does when a
// connection drops.
func TestMeter_aClientThatDisconnectsBeforeTheFirstOutputIsCounted(t *testing.T) {
	for name, silent := range map[string]bool{"after the model started": false, "before the model said anything": true} {
		t.Run(name, func(t *testing.T) {
			blocking := &blockingLLM{started: make(chan struct{}), silent: silent}
			r := newMeterRig(t, func(r *meterRig) { r.cfg = func(c *Config) { c.LLM = blocking } })
			ctx, cancel := context.WithCancel(r.ctx)
			defer cancel()
			body := []byte(`{"product":"datatug","messages":[{"role":"user","text":"q"}]}`)
			req := r.request(http.MethodPost, "/v0/ai/chat", body, call{requestCtx: ctx})

			done := make(chan struct{})
			go func() {
				defer close(done)
				r.h.Chat(httptest.NewRecorder(), req)
			}()
			waitFor(t, blocking.started, "the model to start")
			cancel()
			waitFor(t, done, "the handler to finish")
			if got := r.used("acct-pro"); got != 1 {
				t.Fatalf("a question the person walked away from is counted: used = %d", got)
			}
		})
	}
}

// Only the call that counted a question can give it back: a later call of the same
// question that fails leaves it counted, and does not even ask the store.
func TestMeter_aLaterCallThatFailsLeavesTheQuestionCounted(t *testing.T) {
	spy := &scriptedStore{}
	r := newMeterRig(t, func(r *meterRig) { spy.inner = r.store; r.store = spy })
	r.answer(r.chat(call{text: "q", id: idOne}))
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	if rr := r.chat(call{text: "q", id: idOne}); rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rr.Code)
	}
	if r.used("acct-pro") != 1 || len(spy.gives) != 0 {
		t.Errorf("used = %d, give-backs asked = %d", r.used("acct-pro"), len(spy.gives))
	}
}

func TestMeter_aRequestWithNoUserMessageIsStillOneQuestion(t *testing.T) {
	r := newMeterRig(t, nil)
	only := []ai.Message{{Role: ai.RoleAssistant, Text: "continuing"}}
	r.answer(r.chat(call{messages: only}))
	r.answer(r.chat(call{messages: only}))
	if r.used("acct-pro") != 1 {
		t.Errorf("used = %d, want 1", r.used("acct-pro"))
	}
}

func TestMeter_theDayCeilingCountsGivenBackAdmissions(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.meter.DailyQuestions = 2 })
	r.llm.inner = &fakeLLM{err: errors.New("down")}
	r.chat(call{text: "q1"})
	r.chat(call{text: "q2"})
	if r.used("acct-pro") != 0 {
		t.Fatalf("used = %d, want 0", r.used("acct-pro"))
	}
	ref := r.refusal(r.chat(call{text: "q3"}), http.StatusTooManyRequests)
	if ref.Limit.Reason != aicloud.ReasonDaily || *ref.Limit.Used != 0 || *ref.Limit.Left != 7 {
		t.Errorf("limit = %+v", ref.Limit)
	}
}

// ---- plan unreadable, count unreadable ----

func TestMeter_whenNothingCanBeCountedNothingIsServed(t *testing.T) {
	boom := errors.New("store down: secret-detail")
	for name, mutate := range map[string]func(*meterRig){
		"the payer cannot be told": func(r *meterRig) { r.resolver.err = errors.New("plan unreadable: secret-detail") },
		"the count cannot be written": func(r *meterRig) {
			r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
				return aicloud.AdmitResult{}, boom
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, mutate)
			for what, rr := range map[string]*httptest.ResponseRecorder{
				"chat":     r.chat(call{text: "q"}),
				"decision": r.decide(call{text: "q"}),
			} {
				if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) {
					t.Errorf("%s: %d %s", what, rr.Code, rr.Body.String())
				}
				if strings.Contains(rr.Body.String(), "secret-detail") {
					t.Errorf("%s: a detail of the failure reached the client: %s", what, rr.Body.String())
				}
			}
			if r.modelCalls() != 0 || len(r.tokens.calls) != 0 {
				t.Errorf("model calls %d, token writes %v: nothing may be served uncounted", r.modelCalls(), r.tokens.calls)
			}
		})
	}
}

// A payer with no account, or a host that gives no key, leaves nowhere to count: fail
// closed when enforcing, serve as before when observing.
func TestMeter_withNowhereToCountNothingIsServed(t *testing.T) {
	for name, mutate := range map[string]func(*meterRig){
		"the payer has no account": func(r *meterRig) { r.resolver.def.AccountID = "" },
		"the host gives no key":    func(r *meterRig) { r.meter.CountKey = func(string, string) *record.Key { return nil } },
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, mutate)
			for what, rr := range map[string]*httptest.ResponseRecorder{"chat": r.chat(call{text: "q"}), "decision": r.decide(call{text: "q"}), "usage": r.usage(call{})} {
				if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) {
					t.Errorf("%s: %d %s", what, rr.Code, rr.Body.String())
				}
			}
			if r.modelCalls() != 0 {
				t.Error("nothing is served uncounted")
			}

			obs := newMeterRig(t, func(r *meterRig) {
				mutate(r)
				r.meter.Mode = aicloud.MeterObserve
			})
			if rr := obs.chat(call{text: "q"}); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unit":"tokens"`) {
				t.Errorf("observing: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestMeter_aLostRaceIsToldToRetry(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{}, fmt.Errorf("lost: %w", aicloud.ErrContended)
		}}
	})
	for what, rr := range map[string]*httptest.ResponseRecorder{"chat": r.chat(call{text: "q"}), "decision": r.decide(call{text: "q"})} {
		if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), `"code":"rate_limited"`) || rr.Header().Get("Retry-After") != "2" {
			t.Errorf("%s: %d %q retry-after %q", what, rr.Code, rr.Body.String(), rr.Header().Get("Retry-After"))
		}
	}
	if r.modelCalls() != 0 {
		t.Error("an uncounted call must not reach the model")
	}
}

func TestMeter_aGiveBackThatFailsIsLoggedAndTheAnswerStands(t *testing.T) {
	logs := capturedLogs(t)
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{inner: r.store, giveBack: func(context.Context, aicloud.GiveBackRequest) error { return errors.New("give-back down") }}
	})
	r.llm.inner = &fakeLLM{err: errors.New("upstream down")}
	if rr := r.chat(call{text: "q"}); rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rr.Code)
	}
	if !strings.Contains(logs(), "give-back down") {
		t.Errorf("the failed give-back must be logged: %q", logs())
	}
}

func TestMeter_aLaterCallWithAnUnknownCountStillAnswers(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.store = &scriptedStore{admit: func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
			return aicloud.AdmitResult{Admitted: true, Generation: 1}, nil // the count could not be read
		}}
	})
	rr := r.chat(call{text: "q"})
	if got := r.answer(rr); got != nil {
		t.Errorf("no figure is better than a wrong one: %+v", got)
	}
	events := decodeSSE(t, rr.Body.String())
	if u := events[len(events)-1].Usage; u == nil || u.InputTokens != 10 {
		t.Errorf("the provider's usage still arrives: %+v", u)
	}
}

func TestMeter_theAllowanceArrivesEvenWhenTheProviderReportedNoUsage(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) {
		r.llm.inner = &fakeLLM{events: []ai.Event{{Type: ai.EventStarted, Provider: "fake"}, {Type: ai.EventTextDelta, Text: "x"}, {Type: ai.EventCompleted}}}
	})
	got := r.answer(r.chat(call{text: "q"}))
	if got == nil || got.Used != 1 || got.Unit != "questions" {
		t.Errorf("allowance = %+v", got)
	}
}

// ---- usage ----

func TestMeter_usageSpeaksInQuestions(t *testing.T) {
	r := newMeterRig(t, nil)
	r.answer(r.chat(call{text: "q1"}))
	r.answer(r.chat(call{text: "q2"}))
	rr := r.usage(call{})
	var resp cloudproto.UsageResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if want := (ai.Allowance{Unit: "questions", Used: 2, Limit: 7, ResetsAt: nov1}); resp.Allowance == nil || *resp.Allowance != want || resp.Product != "datatug" {
		t.Errorf("usage = %+v", resp)
	}
	if len(r.tokens.calls) != 0 {
		t.Errorf("token store used: %v", r.tokens.calls)
	}
}

func TestMeter_usageFailsClosed(t *testing.T) {
	for name, mutate := range map[string]func(*meterRig){
		"the payer cannot be told": func(r *meterRig) { r.resolver.err = errors.New("down") },
		"the count cannot be read": func(r *meterRig) {
			r.store = &scriptedStore{count: func(context.Context, *record.Key) (aicloud.QuestionCount, error) {
				return aicloud.QuestionCount{}, errors.New("down")
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, mutate)
			rr := r.usage(call{})
			if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), `"code":"upstream"`) {
				t.Errorf("%d %s", rr.Code, rr.Body.String())
			}
		})
	}
}

// ---- the decision endpoint ----

func TestMeter_theDecisionEndpointAdmitsAccountCallers(t *testing.T) {
	r := newMeterRig(t, func(r *meterRig) { r.resolver.def.MonthlyLimit = 1 })
	if rr := r.decide(call{text: "q1"}); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if r.used("acct-pro") != 1 || len(r.tokens.calls) != 0 {
		t.Errorf("used %d, token writes %v", r.used("acct-pro"), r.tokens.calls)
	}
	ref := r.refusal(r.decide(call{text: "q2"}), http.StatusTooManyRequests)
	if ref.Limit.Reason != aicloud.ReasonMonthly || ref.Error.Code != ai.ErrCodeQuota {
		t.Errorf("refusal = %+v", ref)
	}
	// The input ceiling is about what the request carries.
	r2 := newMeterRig(t, nil)
	r2.refusal(r2.decide(call{text: strings.Repeat("z", 2600)}), http.StatusRequestEntityTooLarge)
	if rr := r2.decide(call{text: "short"}); rr.Code != http.StatusOK {
		t.Errorf("%d", rr.Code)
	}
}

// A global ceiling on the product refuses a decision after the question was admitted:
// the question is given back.
func TestMeter_aDecisionTheGlobalCeilingRefusesIsGivenBack(t *testing.T) {
	for name, chain := range map[string]decision.Chain{
		"reserved before the chain": {Providers: []decision.Provider{fakeDecider{name: "jev", ok: true}}},
		"reserved at the engine":    {Providers: []decision.Provider{engineProvider{fakeDecider{name: "jev", ok: true}}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMeterRig(t, func(r *meterRig) {
				r.chain = chain
				r.cfg = func(c *Config) {
					c.Usage = newReservingStore()
					c.Limits.PerProductGlobalDailyTokens = map[string]int64{"datatug": 1}
				}
			})
			rr := r.decide(call{text: "q"})
			if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), `"code":"quota"`) {
				t.Fatalf("%d %s", rr.Code, rr.Body.String())
			}
			if r.used("acct-pro") != 0 {
				t.Errorf("a refused decision is not a counted question: used = %d", r.used("acct-pro"))
			}
		})
	}
}

// engineProvider reserves at the moment it runs its engine, as the decision cache does.
type engineProvider struct{ fakeDecider }

func (engineProvider) ReservesSpend() bool { return true }

func (e engineProvider) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	if err := aicloud.ReserveSpend(ctx); err != nil {
		return decision.Decision{}, false, err
	}
	return e.fakeDecider.Decide(ctx, req)
}

// A caller that is not an account has no plan: it stays on the token allowance.
func TestMeter_aPrincipalIsNotMetered(t *testing.T) {
	asked := false
	rig := newDemoRig(t, func(cfg *Config, _ *demoRig) {
		cfg.Meters = map[string]*aicloud.Meter{"datatug-demo": {
			Mode: aicloud.MeterEnforce, CountKey: rigCountKey, Store: &scriptedStore{},
			Resolver: aicloud.PayerResolverFunc(func(context.Context, aicloud.PayerRequest) (aicloud.Payer, error) {
				asked = true
				return aicloud.Payer{}, errors.New("not for a principal")
			}),
		}}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure is the total?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if asked {
		t.Error("a principal has no plan: the meter must not be asked who pays")
	}
	if got := rig.usage.used[rig.usage.key("demo-session-s1", "datatug-demo")]; got != 60 {
		t.Errorf("the principal's tokens = %d, want 60", got)
	}
}

// ---- no text stored ----

func TestMeter_noQuestionTextIsStoredSentOrLogged(t *testing.T) {
	const secret = "SECRET-ORDERS-OF-ACME-CORP"
	logs := capturedLogs(t)
	spy := &scriptedStore{}
	r := newMeterRig(t, func(r *meterRig) {
		spy.inner = r.store
		r.store = spy
		r.resolver.def.MonthlyLimit = 3
		r.meter.RefusalMessage = nil
	})

	var bodies []string
	add := func(rr *httptest.ResponseRecorder) { bodies = append(bodies, rr.Body.String()) }
	add(r.chat(call{text: secret + " one"}))                 // counted
	add(r.decide(call{text: secret + " one"}))               // a later call of it
	r.llm.inner = &fakeLLM{err: errors.New("upstream down")} // a question that fails and is given back
	add(r.chat(call{text: secret + " two"}))
	r.llm.inner = simpleLLM("hello", "m-fast")
	add(r.chat(call{text: secret + " three"}))
	add(r.chat(call{text: secret + " four"}))
	add(r.chat(call{text: secret + " five", id: idOne})) // refused at the limit
	r.resolver.err = errors.New("plan unreadable")       // and a failure that is logged
	add(r.chat(call{text: secret + " six"}))
	r.resolver.err = nil

	haystacks := map[string]string{
		"a response":     strings.Join(bodies, "\n"),
		"stored records": r.everythingStored("acct-pro"),
		"store requests": fmt.Sprintf("%+v %+v", spy.admits, spy.gives),
		"resolver":       fmt.Sprintf("%+v", r.resolver.asked()),
		"logs":           logs(),
	}
	for where, text := range haystacks {
		if strings.Contains(text, secret) || strings.Contains(strings.ToLower(text), strings.ToLower("ORDERS-OF-ACME")) {
			t.Errorf("the text of a question is in %s:\n%s", where, text)
		}
	}
	// Positive controls: there was something to find it in.
	if !strings.Contains(haystacks["stored records"], "datatug_u1_") || !strings.Contains(haystacks["logs"], "user=u1") || len(spy.admits) < 4 || len(spy.gives) != 1 {
		t.Errorf("the search was vacuous: records %q logs %q admits %d gives %d", haystacks["stored records"], haystacks["logs"], len(spy.admits), len(spy.gives))
	}
}
