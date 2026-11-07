// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// fakeJev stands in for the real Jev engine: a traced provider that reports the
// usage of its call on its attempt (it is not an LLM, so nothing is observed
// through the metering provider).
type fakeJev struct {
	calls int
	d     decision.Decision
	usage *decision.Usage
}

func (f *fakeJev) Name() string { return aicloud.ProviderJev }
func (f *fakeJev) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	d, ok, _, err := f.DecideTraced(ctx, req)
	return d, ok, err
}
func (f *fakeJev) DecideTraced(context.Context, decision.Request) (decision.Decision, bool, decision.Report, error) {
	f.calls++
	return f.d, true, decision.Report{
		Engine: aicloud.ProviderJev, Model: "jev-1.13.0",
		Attempts: []decision.Attempt{{Provider: aicloud.ProviderJev, Outcome: decision.AttemptDecided, Role: "primary", Usage: f.usage}},
	}, nil
}

func measureTaxonomy() decision.Taxonomy {
	return decision.Taxonomy{Modules: []decision.ModuleSpec{{Name: "choose:measure", Intents: []string{"Invoice.Total", "Invoice.Tax"}}}}
}

func jevAnswer() decision.Decision {
	return decision.Decision{
		Module:      decision.Scored{Value: "choose:measure", Confidence: 0.95},
		Intent:      decision.Scored{Value: "Invoice.Total", Confidence: 0.95},
		Interaction: decision.InteractionQuestion,
		Scores:      map[string]float64{"Invoice.Total": 0.9, "Invoice.Tax": 0.1},
		Calibrated:  true,
		Model:       "jev-1.13.0",
	}
}

// cachedChain is the chain the host builds: the decision cache around the engine.
func cachedChain(t *testing.T, engine decision.Provider) decision.Chain {
	t.Helper()
	cache, err := aicloud.NewCachingProvider(aicloud.DecisionCacheConfig{
		Inner: engine, Store: facade4aicloud.NewDecisionCacheStore(), Engine: aicloud.ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug", "datatug-demo"},
		Now: func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := decision.NarrowingPolicy()
	return decision.Chain{Providers: []decision.Provider{cache}, Policy: &pol}
}

func postDecision(t *testing.T, ctx context.Context, h *Handler, product, text string) cloudproto.DecisionResponse {
	t.Helper()
	body, _ := json.Marshal(decision.Request{Product: product, Text: text, Taxonomy: measureTaxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body)).WithContext(ctx)
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return got
}

func TestDecision_cacheMissThenHit(t *testing.T) {
	withAuth(t, "u1")
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	jev := &fakeJev{d: jevAnswer(), usage: &decision.Usage{InputTokens: 100, OutputTokens: 5}}
	usage := newFakeUsageStore()
	sink := &captureTelemetry{}
	h := newTestHandler(t, nil, cachedChain(t, jev), usage)
	h.cfg.Telemetry = sink

	// Miss: Jev answers; the response carries Jev's model id and usage, and the
	// tokens are metered against the caller.
	first := postDecision(t, ctx, h, "datatug", "Which measure is the total?")
	if !first.Decided || first.Decision.Intent.Value != "Invoice.Total" {
		t.Fatalf("miss: %+v", first)
	}
	if first.Model != "jev-1.13.0" {
		t.Errorf("miss model = %q, want the engine's model id and not the cache's name", first.Model)
	}
	if first.Usage == nil || first.Usage.InputTokens != 100 || first.Usage.OutputTokens != 5 {
		t.Errorf("miss usage = %+v", first.Usage)
	}
	if usage.used[usage.key("u1", "datatug")] != 105 {
		t.Errorf("metered = %d, want 105", usage.used[usage.key("u1", "datatug")])
	}

	// Hit: another wording of the same question. No model runs.
	second := postDecision(t, ctx, h, "datatug", "  WHICH measure is the total? ")
	if !second.Decided || second.Decision.Intent.Value != "Invoice.Total" {
		t.Fatalf("hit: %+v", second)
	}
	if second.Model != aicloud.DecisionCacheName {
		t.Errorf("hit model = %q, want decision-cache", second.Model)
	}
	if second.Usage != nil {
		t.Errorf("hit usage = %+v, want none", second.Usage)
	}
	if jev.calls != 1 {
		t.Errorf("Jev was called %d times, want 1", jev.calls)
	}
	if usage.consumeCalls != 1 || usage.used[usage.key("u1", "datatug")] != 105 {
		t.Errorf("a hit must not be metered: consumeCalls=%d used=%d", usage.consumeCalls, usage.used[usage.key("u1", "datatug")])
	}

	// Telemetry names each method explicitly.
	methods := detectionMethodsOf(t, sink)
	if len(methods) != 2 || methods[0][0] != "jev" || methods[1][0] != "decision-cache" {
		t.Errorf("detection methods = %v, want [[jev] [decision-cache]]", methods)
	}
	payloads := detectionPayloads(t, sink)
	if len(payloads) != 2 || payloads[0]["cache_hit"] != false || payloads[1]["cache_hit"] != true {
		t.Errorf("cache_hit per request = %v, want [false true]", payloads)
	}
}

// detectionMethodsOf returns, per detection event, the methods of its steps.
func detectionMethodsOf(t *testing.T, sink *captureTelemetry) [][]string {
	t.Helper()
	var out [][]string
	for _, e := range sink.events {
		if e.EventType != "detection" {
			continue
		}
		var p struct {
			Steps []cloudproto.DetectionStep `json:"steps"`
		}
		if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
			t.Fatal(err)
		}
		var methods []string
		for _, s := range p.Steps {
			methods = append(methods, s.Method)
		}
		out = append(out, methods)
	}
	return out
}

func TestDetectionMethod_isExplicit(t *testing.T) {
	tests := map[string]string{
		"jev":            "jev",
		"llm-decider":    "llm-decider",
		"decision-cache": "decision-cache",
		// A name that merely contains "jev" is not Jev any more.
		"jev-shadow":    "unknown",
		"my-jev-clone":  "unknown",
		"rules":         "unknown",
		"JEV":           "unknown",
		"":              "unknown",
		"hedged(jev,x)": "unknown",
	}
	for provider, want := range tests {
		if got := detectionMethod(provider); got != want {
			t.Errorf("detectionMethod(%q) = %q, want %q", provider, got, want)
		}
	}
}

func TestResponseModel(t *testing.T) {
	tests := []struct {
		name     string
		captured string
		trace    decision.Trace
		decided  bool
		want     string
	}{
		{"an observed LLM inference wins", "claude-haiku", decision.Trace{Engine: "decision-cache", DecidedBy: "decision-cache"}, true, "claude-haiku"},
		{"not decided and nothing observed", "", decision.Trace{DecidedBy: "x", Model: "m"}, false, ""},
		{"a cache hit", "", decision.Trace{Engine: aicloud.DecisionCacheName, DecidedBy: aicloud.DecisionCacheName, Model: "jev-1.13.0"}, true, "decision-cache"},
		{"a miss answered by an engine that reports a model", "", decision.Trace{Engine: "jev", DecidedBy: "decision-cache", Model: "jev-1.13.0"}, true, "jev-1.13.0"},
		{"no model reported falls back to the provider that decided", "", decision.Trace{DecidedBy: "rules"}, true, "rules"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := responseModel(tt.captured, tt.trace, tt.decided); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEngineSpend(t *testing.T) {
	const est = 1000
	llm := func() *capturedDecisionInference {
		return &capturedDecisionInference{usage: &ai.Usage{InputTokens: 10, OutputTokens: 20}, provider: "anthropic", calls: []aiCallObservation{{}}}
	}
	jevUsed := decision.Attempt{Provider: "jev", Outcome: decision.AttemptDecided, Usage: &decision.Usage{InputTokens: 400, OutputTokens: 20}}
	jevSilent := func(outcome string) decision.Attempt { return decision.Attempt{Provider: "jev", Outcome: outcome} }
	tests := []struct {
		name       string
		captured   *capturedDecisionInference
		attempts   []decision.Attempt
		asked      bool
		wantTokens int64
		wantUsage  *ai.Usage
	}{
		{"nothing ran", &capturedDecisionInference{}, nil, false, 0, nil},
		{"rules answered, no engine", &capturedDecisionInference{}, []decision.Attempt{{Provider: "rules", Outcome: decision.AttemptDecided}}, false, 0, nil},
		{"an observed LLM inference only", llm(), []decision.Attempt{{Provider: "llm-decider", Outcome: decision.AttemptDecided}}, false, 30, &ai.Usage{InputTokens: 10, OutputTokens: 20}},
		{"Jev reporting usage", &capturedDecisionInference{}, []decision.Attempt{jevUsed}, true, 420, &ai.Usage{InputTokens: 400, OutputTokens: 20}},
		{"a hedged call: an observed LLM and a reporting Jev are both metered", llm(), []decision.Attempt{jevUsed, {Provider: "llm-decider", Outcome: decision.AttemptDecided}}, true, 450, &ai.Usage{InputTokens: 410, OutputTokens: 40}},
		{"an llm-decider attempt that carries usage is not counted twice", llm(), []decision.Attempt{{Provider: "llm-decider", Outcome: decision.AttemptDecided, Usage: &decision.Usage{InputTokens: 10, OutputTokens: 20}}}, false, 30, &ai.Usage{InputTokens: 10, OutputTokens: 20}},
		{"the cache's own attempt is free", &capturedDecisionInference{}, []decision.Attempt{{Provider: "decision-cache", Outcome: decision.AttemptDecided}}, false, 0, nil},
		{"a silent engine is charged whatever it is called: typesafe", &capturedDecisionInference{}, []decision.Attempt{{Provider: "typesafe", Outcome: decision.AttemptDecided}}, true, est, nil},
		{"a silent engine is charged whatever it is called: jev-eu", &capturedDecisionInference{}, []decision.Attempt{{Provider: "jev-eu", Outcome: decision.AttemptAbstained}}, true, est, nil},
		{"two silent engines, one of them the observed LLM call: one estimate", llm(), []decision.Attempt{{Provider: "emulator", Outcome: decision.AttemptDecided}, {Provider: "typesafe", Outcome: decision.AttemptCancelled}}, true, 30 + est, &ai.Usage{InputTokens: 10, OutputTokens: 20}},
		{"a silent Jev that decided is charged the estimate", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptDecided)}, true, est, nil},
		{"a silent Jev that abstained", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptAbstained)}, true, est, nil},
		{"a silent Jev that failed", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptError)}, true, est, nil},
		{"a silent Jev that timed out", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptTimeout)}, true, est, nil},
		{"a silent hedge loser that was cancelled", &capturedDecisionInference{}, []decision.Attempt{jevUsed, jevSilent(decision.AttemptCancelled)}, true, 420 + est, &ai.Usage{InputTokens: 400, OutputTokens: 20}},
		{"a Jev that was never called costs nothing", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptUnavailable)}, false, 0, nil},
		{"a Jev refused by its budget costs nothing", &capturedDecisionInference{}, []decision.Attempt{jevSilent(decision.AttemptBudget)}, false, 0, nil},
		{"a silent attempt that is the observed LLM call is not charged twice", llm(), []decision.Attempt{jevSilent(decision.AttemptAbstained)}, true, 30, &ai.Usage{InputTokens: 10, OutputTokens: 20}},
		{"an engine was asked for but no attempt names it", &capturedDecisionInference{}, nil, true, est, nil},
		{"an engine was asked for, an LLM was observed", llm(), nil, true, 30, &ai.Usage{InputTokens: 10, OutputTokens: 20}},
		{"an engine was asked for and a reporting engine ran", &capturedDecisionInference{}, []decision.Attempt{{Provider: "other", Outcome: decision.AttemptDecided, Usage: &decision.Usage{InputTokens: 5}}}, true, 5, &ai.Usage{InputTokens: 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.captured.usage
			usage, tokens := engineSpend(tt.captured, decision.Trace{Attempts: tt.attempts}, tt.asked, est, func(p string) bool { return p == "rules" || p == aicloud.DecisionCacheName })
			if tokens != tt.wantTokens {
				t.Errorf("tokens = %d, want %d", tokens, tt.wantTokens)
			}
			if (usage == nil) != (tt.wantUsage == nil) || (usage != nil && *usage != *tt.wantUsage) {
				t.Errorf("usage = %+v, want %+v", usage, tt.wantUsage)
			}
			if tt.captured.usage != before || (before != nil && *before != (ai.Usage{InputTokens: 10, OutputTokens: 20})) {
				t.Errorf("the observed usage must not be mutated: %+v", tt.captured.usage)
			}
		})
	}
}

func TestBilledAttempt(t *testing.T) {
	for _, o := range []string{decision.AttemptDecided, decision.AttemptAbstained, decision.AttemptUncertain, decision.AttemptLowConfidence, decision.AttemptInvalid, decision.AttemptError, decision.AttemptTimeout, decision.AttemptCancelled} {
		if !billedAttempt(o) {
			t.Errorf("%q: the call was made, so it may have been billed", o)
		}
	}
	for _, o := range []string{decision.AttemptUnavailable, decision.AttemptUnsupported, decision.AttemptRejected, decision.AttemptAuth, decision.AttemptQuota, decision.AttemptBudget, decision.AttemptMisconfigured, ""} {
		if billedAttempt(o) {
			t.Errorf("%q: not called, so not billed", o)
		}
	}
}

// An LLM decider's inference is observed through the metering provider, and the
// same call is not counted a second time from the attempts.
func TestDecision_capturedLLMUsageIsNotDoubleCounted(t *testing.T) {
	withAuth(t, "u1")
	wrapped := &aicloud.MeteringLLMProvider{Upstream: simpleLLM("{}", "claude-haiku")}
	chain := decision.Chain{Providers: []decision.Provider{
		fakeLLMBackedDecider{llm: wrapped, ok: true, d: decision.Decision{
			Module: decision.Scored{Value: "calendar", Confidence: 0.9}, Intent: decision.Scored{Value: "create", Confidence: 0.9}, Interaction: decision.InteractionCommand,
		}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, chain, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book", Taxonomy: taxonomy()})
	rr := httptest.NewRecorder()
	h.Decision(rr, httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body)))
	var got cloudproto.DecisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if got.Model != "claude-haiku" || got.Usage == nil || got.Usage.InputTokens != 10 || usage.used[usage.key("u1", "sneat")] != 30 {
		t.Errorf("model=%q usage=%+v metered=%d", got.Model, got.Usage, usage.used[usage.key("u1", "sneat")])
	}
}
