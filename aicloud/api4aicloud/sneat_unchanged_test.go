// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
)

var latencyOf = regexp.MustCompile(`"latency(?:Ms)?":\d+`)

// normalizeMeasuredLatency keeps the field names and every semantic response
// value intact while removing the two wall-clock measurements from golden
// transcript comparisons.
func normalizeMeasuredLatency(body string) string {
	return latencyOf.ReplaceAllStringFunc(body, func(field string) string {
		name, _, _ := strings.Cut(field, ":")
		return name + ":0"
	})
}

func TestSneatTranscriptNormalizesMeasuredTimingsOnly(t *testing.T) {
	normalize := normalizeMeasuredLatency
	input := `{"trace":{"attempts":[{"latency":17,"latencyMs":11,"confidence":0.9,"outcome":"decided"},{"latency":31,"latencyMs":23}]},"usage":{"inputTokens":50},"counter":4}`
	want := `{"trace":{"attempts":[{"latency":0,"latencyMs":0,"confidence":0.9,"outcome":"decided"},{"latency":0,"latencyMs":0}]},"usage":{"inputTokens":50},"counter":4}`
	if got := normalize(input); got != want {
		t.Fatalf("measured timing normalization changed the transcript incorrectly:\ngot  %s\nwant %s", got, want)
	}
	otherTiming := strings.NewReplacer(`"latency":17`, `"latency":101`, `"latencyMs":11`, `"latencyMs":67`,
		`"latency":31`, `"latency":203`, `"latencyMs":23`, `"latencyMs":89`).Replace(input)
	if got := normalize(otherTiming); got != want {
		t.Fatalf("same transcript with different measured timings differs:\ngot  %s\nwant %s", got, want)
	}
	for _, semantic := range [][2]string{
		{`"confidence":0.9`, `"confidence":0.8`},
		{`"outcome":"decided"`, `"outcome":"refused"`},
		{`"inputTokens":50`, `"inputTokens":51`},
		{`"counter":4`, `"counter":5`},
	} {
		changed := strings.Replace(input, semantic[0], semantic[1], 1)
		if normalize(changed) == want {
			t.Fatalf("semantic change %s disappeared from the transcript", semantic[0])
		}
	}
}

// recordingUsage records every call the handler makes to the token allowance
// store, in order, so a test can pin counter writes exactly.
type recordingUsage struct {
	mu    sync.Mutex
	used  map[string]int64
	calls []string
}

func newRecordingUsage() *recordingUsage { return &recordingUsage{used: map[string]int64{}} }

func (r *recordingUsage) log(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fmt.Sprintf(format, args...))
}

func (r *recordingUsage) Allowance(_ context.Context, userID, product string, limit int64, _ time.Time) (ai.Allowance, error) {
	r.log("allowance %s/%s limit=%d", userID, product, limit)
	r.mu.Lock()
	defer r.mu.Unlock()
	return ai.Allowance{Unit: "tokens", Used: r.used[userID+"/"+product], Limit: limit}, nil
}

func (r *recordingUsage) Consume(_ context.Context, userID, product string, tokens, limit int64, _ time.Time) (ai.Allowance, error) {
	r.log("consume %s/%s tokens=%d limit=%d", userID, product, tokens, limit)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.used[userID+"/"+product] += tokens
	return ai.Allowance{Unit: "tokens", Used: r.used[userID+"/"+product], Limit: limit}, nil
}

// sneatTranscripts drives the "sneat" product through every endpoint and
// returns what a client sees (status and exact body) and every write the
// handler made to the counter, one transcript per scenario. tweak lets a test
// change the configuration (for example to add a meter for another product)
// without changing what these scenarios are.
func sneatTranscripts(t *testing.T, tweak func(*Config)) []string {
	t.Helper()
	withAuth(t, "u1")
	now := func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) }

	build := func(llm ai.LLMProvider, chain decision.Chain, usage aicloud.UsageStore) *Handler {
		cfg := Config{
			LLM: llm, Decisions: chain, Usage: usage,
			Limits:   aicloud.Limits{DefaultDailyTokens: testDailyTokens},
			Products: []string{"sneat", "datatug"},
			Now:      now,
		}
		if tweak != nil {
			tweak(&cfg)
		}
		return NewHandler(cfg)
	}
	run := func(h http.HandlerFunc, method, path, body string) string {
		var reader *bytes.Reader
		if body != "" {
			reader = bytes.NewReader([]byte(body))
		} else {
			reader = bytes.NewReader(nil)
		}
		rr := httptest.NewRecorder()
		h(rr, httptest.NewRequest(method, path, reader))
		// The trace carries each attempt's measured latency in two fields;
		// those measurements differ from run to run.
		return fmt.Sprintf("%d %s", rr.Code, normalizeMeasuredLatency(rr.Body.String()))
	}
	transcript := func(name, answer string, usage *recordingUsage) string {
		return fmt.Sprintf("%s\n%s\ncounter: %s", name, strings.TrimSpace(answer), strings.Join(usage.calls, "; "))
	}

	var out []string

	{ // chat: a normal streamed answer, metered on completion
		usage := newRecordingUsage()
		h := build(simpleLLM("hello", "m1"), decision.Chain{}, usage)
		answer := run(h.Chat, http.MethodPost, "/v0/ai/chat", `{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`)
		out = append(out, transcript("chat streamed", answer, usage))
	}
	{ // chat: the daily allowance is spent
		usage := newRecordingUsage()
		usage.used["u1/sneat"] = testDailyTokens
		h := build(simpleLLM("hello", "m1"), decision.Chain{}, usage)
		answer := run(h.Chat, http.MethodPost, "/v0/ai/chat", `{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`)
		out = append(out, transcript("chat refused at the allowance", answer, usage))
	}
	{ // chat: the upstream closes with no terminal event, usage is estimated
		usage := newRecordingUsage()
		llm := &fakeLLM{events: []ai.Event{{Type: ai.EventStarted}, {Type: ai.EventTextDelta, Text: "1234"}}}
		h := build(llm, decision.Chain{}, usage)
		answer := run(h.Chat, http.MethodPost, "/v0/ai/chat", `{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`)
		out = append(out, transcript("chat upstream closes early", answer, usage))
	}
	{ // chat: the very first item is an error, nothing streamed
		usage := newRecordingUsage()
		llm := &fakeLLM{err: fmt.Errorf("upstream down")}
		h := build(llm, decision.Chain{}, usage)
		answer := run(h.Chat, http.MethodPost, "/v0/ai/chat", `{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`)
		out = append(out, transcript("chat fails before it starts", answer, usage))
	}
	{ // decision: decided by a rule, no usage reported
		usage := newRecordingUsage()
		chain := decision.Chain{Providers: []decision.Provider{
			deterministicDecider{fakeDecider{name: "rules", ok: true, d: decision.Decision{
				Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
				Intent:      decision.Scored{Value: "create", Confidence: 0.9},
				Interaction: decision.InteractionCommand,
			}}},
		}}
		h := build(nil, chain, usage)
		body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
		answer := run(h.Decision, http.MethodPost, "/v0/ai/decision", string(body))
		out = append(out, transcript("decision by a rule", answer, usage))
	}
	{ // decision: an LLM-backed provider, usage metered through the sink
		usage := newRecordingUsage()
		inner := &fakeLLM{events: []ai.Event{
			{Type: ai.EventStarted, Model: "m-decider"},
			{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 50, OutputTokens: 10}},
		}}
		chain := decision.Chain{Providers: []decision.Provider{
			fakeLLMBackedDecider{llm: &aicloud.MeteringLLMProvider{Upstream: inner}, ok: true, d: decision.Decision{
				Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
				Interaction: decision.InteractionCommand,
			}},
		}}
		h := build(nil, chain, usage)
		body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
		answer := run(h.Decision, http.MethodPost, "/v0/ai/decision", string(body))
		out = append(out, transcript("decision through an LLM", answer, usage))
	}
	{ // decision: the daily allowance is spent
		usage := newRecordingUsage()
		usage.used["u1/sneat"] = testDailyTokens
		h := build(nil, decision.Chain{}, usage)
		body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
		answer := run(h.Decision, http.MethodPost, "/v0/ai/decision", string(body))
		out = append(out, transcript("decision refused at the allowance", answer, usage))
	}
	{ // usage: the allowance in tokens
		usage := newRecordingUsage()
		usage.used["u1/sneat"] = 42
		h := build(nil, decision.Chain{}, usage)
		answer := run(h.Usage, http.MethodGet, "/v0/ai/usage?product=sneat", "")
		out = append(out, transcript("usage", answer, usage))
	}
	return out
}

// sneatGolden is what the "sneat" product answered and wrote before the
// question meter existed. It must not change: a product with no meter, or one
// whose meter belongs to another product, runs the existing code path.
var sneatGolden = []string{
	`chat streamed
200 event: response.started
data: {"type":"response.started","provider":"fake","model":"m1"}

event: text.delta
data: {"type":"text.delta","text":"hello"}

event: response.completed
data: {"type":"response.completed","usage":{"inputTokens":10,"outputTokens":20,"allowance":{"unit":"tokens","used":30,"limit":1000000}}}
counter: allowance u1/sneat limit=1000000; consume u1/sneat tokens=30 limit=1000000`,
	`chat refused at the allowance
429 {"error":{"code":"quota","message":"daily AI allowance exhausted"}}
counter: allowance u1/sneat limit=1000000`,
	`chat upstream closes early
200 event: response.started
data: {"type":"response.started"}

event: text.delta
data: {"type":"text.delta","text":"1234"}

event: error
data: {"type":"error","error":{"code":"upstream","message":"stream ended unexpectedly"}}
counter: allowance u1/sneat limit=1000000; consume u1/sneat tokens=1 limit=1000000`,
	`chat fails before it starts
502 {"error":{"code":"upstream","message":"the AI service is temporarily unavailable"}}
counter: allowance u1/sneat limit=1000000`,
	`decision by a rule
200 {"decided":true,"decision":{"module":{"value":"calendar","confidence":0.9},"intent":{"value":"create","confidence":0.9},"interaction":"command","canHandleDeterministically":false,"needsLLM":false,"outcome":"floor"},"model":"rules","trace":{"decidedBy":"rules","engine":"rules","calibrated":false,"provenance":"self_reported","outcome":"floor","cacheHit":false,"attempts":[{"provider":"rules","outcome":"decided","latency":0,"latencyMs":0}]}}
counter: allowance u1/sneat limit=1000000`,
	`decision through an LLM
200 {"decided":true,"decision":{"module":{"value":"calendar","confidence":0.9},"intent":{"value":"","confidence":0},"interaction":"command","canHandleDeterministically":false,"needsLLM":false,"outcome":"floor"},"model":"m-decider","usage":{"inputTokens":50,"outputTokens":10},"trace":{"decidedBy":"fake-llm-decider","engine":"fake-llm-decider","calibrated":false,"provenance":"self_reported","outcome":"floor","cacheHit":false,"attempts":[{"provider":"fake-llm-decider","outcome":"decided","latency":0,"latencyMs":0}]}}
counter: allowance u1/sneat limit=1000000; consume u1/sneat tokens=60 limit=1000000`,
	`decision refused at the allowance
429 {"error":{"code":"quota","message":"daily AI allowance exhausted"}}
counter: allowance u1/sneat limit=1000000`,
	`usage
200 {"product":"sneat","allowance":{"unit":"tokens","used":42,"limit":1000000}}
counter: allowance u1/sneat limit=1000000`,
}

// TestSneat_pathIsUnchanged pins the "sneat" product's answers and counter
// writes on the existing code path.
func TestSneat_pathIsUnchanged(t *testing.T) {
	got := sneatTranscripts(t, nil)
	if len(got) != len(sneatGolden) {
		t.Fatalf("got %d transcripts, want %d", len(got), len(sneatGolden))
	}
	for i := range sneatGolden {
		if got[i] != sneatGolden[i] {
			t.Errorf("transcript %d differs.\n--- got ---\n%s\n--- want ---\n%s", i, got[i], sneatGolden[i])
		}
	}
}
