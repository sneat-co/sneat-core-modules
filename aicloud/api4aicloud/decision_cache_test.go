// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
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
		Inner: engine, Store: facade4aicloud.NewDecisionCacheStore(), Engine: aicloud.ProviderJev, Model: "jev-1.13.0",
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

func TestAttemptsUsage(t *testing.T) {
	if u, n := attemptsUsage(decision.Trace{Attempts: []decision.Attempt{{Provider: "rules"}, {Provider: "x", Usage: nil}}}); u != nil || n != 0 {
		t.Errorf("no reported usage: got %+v, %d", u, n)
	}
	u, n := attemptsUsage(decision.Trace{Attempts: []decision.Attempt{
		{Provider: "jev", Usage: &decision.Usage{InputTokens: 100, OutputTokens: 5}},
		{Provider: "llm-decider", Outcome: decision.AttemptCancelled},
		{Provider: "jev", Usage: &decision.Usage{InputTokens: 10, OutputTokens: 1}},
	}})
	if u == nil || u.InputTokens != 110 || u.OutputTokens != 6 || n != 116 {
		t.Errorf("sum: got %+v, %d", u, n)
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
