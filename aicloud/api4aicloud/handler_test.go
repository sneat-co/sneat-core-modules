// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bufio"
	"bytes"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// ---- test auth helper ----

// withAuth stubs apicore.GetAuthTokenFromHttpRequest for the duration of one
// test. userID == "" makes every request unauthenticated.
func withAuth(t *testing.T, userID string) {
	t.Helper()
	prev := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = prev })
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		if userID == "" {
			if authRequired {
				return nil, errors.New("no credentials")
			}
			return nil, nil
		}
		return &sneatauth.Token{UID: userID}, nil
	}
}

// ---- fake ai.LLMProvider ----

// fakeLLM streams a fixed sequence of events. When gate is non-nil, it waits
// on gate before yielding any event from index 2 onward — i.e. events[0] and
// events[1] (typically "started" and the first delta) are always yielded
// immediately, and only the rest (typically "completed") wait for the test
// to release the gate. This is what lets a test prove a client sees the
// first delta before the stream completes.
type fakeLLM struct {
	events []ai.Event
	err    error // yielded as the terminal error instead of the last event
	gate   chan struct{}
	// stopped is closed if Stream observed ctx.Done() before finishing —
	// evidence a client disconnect really cancels the upstream call.
	stopped chan struct{}

	mu      sync.Mutex
	lastReq *ai.ChatRequest // the request this fake was actually called with (r4 Major)
}

func (f *fakeLLM) Name() string { return "fake" }

// request returns the ai.ChatRequest the most recent Stream call received,
// or nil if Stream was never called. Tests use it to assert on what this
// service actually sends upstream (MaxTokens, Tools, ToolChoice, Reasoning,
// ...) rather than only on what comes back.
func (f *fakeLLM) request() *ai.ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastReq
}

func (f *fakeLLM) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	f.mu.Lock()
	reqCopy := req
	f.lastReq = &reqCopy
	f.mu.Unlock()
	return func(yield func(ai.Event, error) bool) {
		for i, ev := range f.events {
			if i > 1 && f.gate != nil {
				select {
				case <-f.gate:
				case <-ctx.Done():
					if f.stopped != nil {
						close(f.stopped)
					}
					return
				}
			}
			if ctx.Err() != nil {
				if f.stopped != nil {
					close(f.stopped)
				}
				return
			}
			if !yield(ev, nil) {
				return
			}
		}
		if f.err != nil {
			yield(ai.Event{}, f.err)
		}
	}
}

func simpleLLM(text, model string) *fakeLLM {
	return &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "fake", Model: model},
		{Type: ai.EventTextDelta, Text: text},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 10, OutputTokens: 20}},
	}}
}

// TestChat_toolCallRoundTrip pins item 5: EventToolCall / StopReason /
// ProviderState pass through the SSE handler unchanged (they are already
// forwarded generically by forwardChatEvent's default path, but nothing else
// exercised that path end to end before this).
func TestChat_toolCallRoundTrip(t *testing.T) {
	withAuth(t, "u1")
	toolCall := &ai.ToolCall{ID: "call_1", Name: "search", Arguments: jsonv1.RawMessage(`{"q":"weather"}`)}
	providerState := jsonv1.RawMessage(`{"thinking":"redacted","signature":"sig"}`)
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "fake", Model: "m1"},
		{Type: ai.EventToolCall, ToolCall: toolCall},
		{Type: ai.EventCompleted, StopReason: ai.StopReasonToolCalls, ProviderState: providerState, Usage: &ai.Usage{InputTokens: 5, OutputTokens: 5}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, llm, decision.Chain{}, usage)

	body, _ := json.Marshal(ai.ChatRequest{
		Product: "sneat",
		Tools:   []ai.Tool{{Name: "search", Description: "web search", Schema: jsonv1.RawMessage(`{"type":"object"}`)}},
		Messages: []ai.Message{
			{Role: ai.RoleUser, Text: "what's the weather"},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	events := decodeSSE(t, rr.Body.String())
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3: %+v", len(events), events)
	}
	toolEv := events[1]
	if toolEv.Type != ai.EventToolCall || toolEv.ToolCall == nil || toolEv.ToolCall.Name != "search" || string(toolEv.ToolCall.Arguments) != `{"q":"weather"}` {
		t.Fatalf("tool call event not forwarded unchanged: %+v", toolEv)
	}
	completed := events[2]
	if completed.Type != ai.EventCompleted || completed.StopReason != ai.StopReasonToolCalls {
		t.Fatalf("StopReason not forwarded: %+v", completed)
	}
	if string(completed.ProviderState) != string(providerState) {
		t.Fatalf("ProviderState not forwarded unchanged: got %q, want %q", completed.ProviderState, providerState)
	}
	if completed.Usage == nil || completed.Usage.Allowance == nil {
		t.Fatal("expected the completed event to still carry a metered Allowance")
	}
}

// ---- fake aicloud.UsageStore ----

type fakeUsageStore struct {
	mu             sync.Mutex
	used           map[string]int64 // key: userID+"/"+product
	consumeErr     error
	consumeCalls   int
	allowanceCalls int   // r4/m5: how many times Allowance was called, to prove rate-limiting runs first
	allowanceErr   error // coverage: forces the fail-closed Allowance-read-error branch
}

func newFakeUsageStore() *fakeUsageStore { return &fakeUsageStore{used: map[string]int64{}} }

func (f *fakeUsageStore) key(userID, product string) string { return userID + "/" + product }

func (f *fakeUsageStore) Allowance(_ context.Context, userID, product string, limit int64, now time.Time) (ai.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowanceCalls++
	if f.allowanceErr != nil {
		return ai.Allowance{}, f.allowanceErr
	}
	return ai.Allowance{Unit: "tokens", Used: f.used[f.key(userID, product)], Limit: limit}, nil
}

func (f *fakeUsageStore) Consume(_ context.Context, userID, product string, tokens, limit int64, now time.Time) (ai.Allowance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consumeCalls++
	if f.consumeErr != nil {
		return ai.Allowance{}, f.consumeErr
	}
	f.used[f.key(userID, product)] += tokens
	return ai.Allowance{Unit: "tokens", Used: f.used[f.key(userID, product)], Limit: limit}, nil
}

// ---- fake decision.Provider ----

type fakeDecider struct {
	name string
	d    decision.Decision
	ok   bool
	err  error
}

func (f fakeDecider) Name() string { return f.name }
func (f fakeDecider) Decide(context.Context, decision.Request) (decision.Decision, bool, error) {
	return f.d, f.ok, f.err
}

func taxonomy() decision.Taxonomy {
	return decision.Taxonomy{Modules: []decision.ModuleSpec{{Name: "calendar", Intents: []string{"create"}}}}
}

// ---- helpers ----

func newTestHandler(t *testing.T, llm ai.LLMProvider, decisions decision.Chain, usage aicloud.UsageStore) *Handler {
	t.Helper()
	return NewHandler(Config{
		LLM:       llm,
		Decisions: decisions,
		Usage:     usage,
		Limits:    aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:  []string{"sneat", "datatug"},
		Now:       func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})
}

// testDailyTokens is well above allowanceFloor so ordinary tests don't trip
// the M5 floor check; tests that exercise quota exhaustion set usage.used
// explicitly to land inside the floor or at the limit.
const testDailyTokens = 1_000_000

// decodeSSE decodes every frame in body. The new cloudproto.ReadEvents
// contract treats ANY EventError frame as the terminal (ev, err) pair — not
// just a malformed one — so an error here is not necessarily a test bug: it
// is exactly what a real client sees when the server sends a terminal error
// event. The event is kept (callers assert on it, e.g. last.Type ==
// EventError) and decoding stops there, matching what ReadEvents itself
// does.
func decodeSSE(t *testing.T, body string) []ai.Event {
	t.Helper()
	var out []ai.Event
	for ev, err := range cloudproto.ReadEvents(strings.NewReader(body)) {
		out = append(out, ev)
		if err != nil {
			break
		}
	}
	return out
}

// ---- chat tests ----

func TestChat_authRequired(t *testing.T) {
	withAuth(t, "")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code == http.StatusOK {
		t.Fatalf("expected auth failure, got 200: %s", rr.Body.String())
	}
}

func TestChat_unknownProductRejected(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	body := `{"product":"unknown","messages":[{"role":"user","text":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rr.Code, rr.Body.String())
	}
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if er.Error.Code != ai.ErrCodeInvalid {
		t.Errorf("error code = %q, want %q", er.Error.Code, ai.ErrCodeInvalid)
	}
}

func TestChat_quotaExceeded(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.used["u1/sneat"] = testDailyTokens // == limit, well inside the floor too
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, usage)
	body := `{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rr.Code, rr.Body.String())
	}
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if er.Error.Code != ai.ErrCodeQuota {
		t.Errorf("error code = %q, want %q", er.Error.Code, ai.ErrCodeQuota)
	}
}

func TestChat_streamsAndMetersUsage(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	h := newTestHandler(t, simpleLLM("hello", "claude-haiku-4-5"), decision.Chain{}, usage)

	server := httptest.NewServer(http.HandlerFunc(h.Chat))
	t.Cleanup(server.Close)

	resp, err := http.Post(server.URL, "application/json", strings.NewReader(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != cloudproto.ContentTypeSSE {
		t.Errorf("Content-Type = %q, want %q", ct, cloudproto.ContentTypeSSE)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	events := decodeSSE(t, string(raw))
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3: %+v", len(events), events)
	}
	last := events[len(events)-1]
	if last.Type != ai.EventCompleted {
		t.Fatalf("last event type = %q, want %q", last.Type, ai.EventCompleted)
	}
	if last.Usage == nil || last.Usage.Allowance == nil {
		t.Fatalf("completed event missing Usage.Allowance: %+v", last)
	}
	if last.Usage.Allowance.Used != 30 {
		t.Errorf("allowance.Used = %d, want 30 (10+20 tokens)", last.Usage.Allowance.Used)
	}
	if usage.consumeCalls != 1 {
		t.Errorf("Consume called %d times, want 1", usage.consumeCalls)
	}
}

// TestChat_unexpectedCloseSendsErrorFrameAndMetersEstimate pins m6 (a
// channel close with neither response.completed nor a fatal error sends a
// final error frame instead of a silent EOF a client could mistake for
// truncation) and M1 (usage is still metered on that exit, estimated from
// characters since the upstream never reported real usage).
func TestChat_unexpectedCloseSendsErrorFrameAndMetersEstimate(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	// No response.completed at the end — simulates a provider that closes
	// its stream without ever sending a terminal event.
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted},
		{Type: ai.EventTextDelta, Text: "1234"}, // 4 chars -> ~1 estimated token
	}}
	h := newTestHandler(t, llm, decision.Chain{}, usage)
	server := httptest.NewServer(http.HandlerFunc(h.Chat))
	t.Cleanup(server.Close)

	resp, err := http.Post(server.URL, "application/json", strings.NewReader(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	events := decodeSSE(t, string(raw))
	last := events[len(events)-1]
	if last.Type != ai.EventError || last.Error == nil || last.Error.Code != ai.ErrCodeUpstream {
		t.Fatalf("last event = %+v, want a final ErrCodeUpstream error frame", last)
	}
	if usage.consumeCalls != 1 {
		t.Errorf("Consume called %d times, want 1 (M1 estimate on an abnormal exit)", usage.consumeCalls)
	}
}

// TestChat_incrementalFlush proves the first delta is written and flushed
// before the upstream stream completes — i.e. the handler never buffers the
// whole response.
func TestChat_incrementalFlush(t *testing.T) {
	withAuth(t, "u1")
	gate := make(chan struct{})
	llm := &fakeLLM{
		gate: gate,
		events: []ai.Event{
			{Type: ai.EventStarted, Provider: "fake"},
			{Type: ai.EventTextDelta, Text: "chunk-1"},
			{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	server := httptest.NewServer(http.HandlerFunc(h.Chat))
	t.Cleanup(server.Close)

	resp, err := http.Post(server.URL, "application/json", strings.NewReader(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	reader := bufio.NewReader(resp.Body)
	got := readUntil(t, reader, "chunk-1", 3*time.Second)
	if !got {
		t.Fatal("did not observe the first text delta before releasing the gate")
	}
	close(gate) // let the stream finish
}

// readUntil polls reader for substr within timeout, returning true if found.
// r.ReadString blocks on the underlying connection with no way to interrupt
// it from here, so the read runs in its own goroutine and this function
// bounds only how long it waits for that goroutine's next line — a real
// wall-clock timeout even when the read itself never returns (e.g. the
// fakeLLM.gate in these tests is deliberately never closed).
func readUntil(t *testing.T, r *bufio.Reader, substr string, timeout time.Duration) bool {
	t.Helper()
	type lineOrErr struct {
		line string
		err  error
	}
	lines := make(chan lineOrErr, 1)
	go func() {
		for {
			line, err := r.ReadString('\n')
			lines <- lineOrErr{line, err}
			if err != nil {
				return
			}
		}
	}()
	deadline := time.After(timeout)
	var buf bytes.Buffer
	for {
		select {
		case le := <-lines:
			buf.WriteString(le.line)
			if strings.Contains(buf.String(), substr) {
				return true
			}
			if le.err != nil {
				return false
			}
		case <-deadline:
			return false
		}
	}
}

func TestChat_clientDisconnectCancelsUpstream(t *testing.T) {
	withAuth(t, "u1")
	gate := make(chan struct{}) // never closed: upstream would hang forever
	stopped := make(chan struct{})
	llm := &fakeLLM{
		gate:    gate,
		stopped: stopped,
		events: []ai.Event{
			{Type: ai.EventStarted},
			{Type: ai.EventTextDelta, Text: "chunk-1"},
			{Type: ai.EventCompleted},
		},
	}
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	server := httptest.NewServer(http.HandlerFunc(h.Chat))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	reader := bufio.NewReader(resp.Body)
	if !readUntil(t, reader, "chunk-1", 3*time.Second) {
		t.Fatal("did not observe the first text delta")
	}
	cancel() // simulate the client going away
	_ = resp.Body.Close()

	select {
	case <-stopped:
		// fakeLLM observed ctx cancellation — good.
	case <-time.After(3 * time.Second):
		t.Fatal("upstream Stream was not cancelled after client disconnect")
	}
}

func TestChat_rateLimited(t *testing.T) {
	withAuth(t, "u1")
	h := NewHandler(Config{
		LLM:         simpleLLM("hi", "m1"),
		Usage:       newFakeUsageStore(),
		Limits:      aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:    []string{"sneat"},
		RateLimiter: aicloud.NewRateLimiter(1, 0),
		Now:         func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})
	// Occupy the single concurrency slot directly.
	release, ok := h.cfg.RateLimiter.Acquire("u1", h.cfg.Now())
	if !ok {
		t.Fatal("setup: expected to acquire the slot")
	}
	defer release()

	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rr.Code, rr.Body.String())
	}
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if er.Error.Code != ai.ErrCodeRateLimited {
		t.Errorf("error code = %q, want %q (must be the rate limit, not the quota floor)", er.Error.Code, ai.ErrCodeRateLimited)
	}
}

// TestChat_upstreamNotConfigured exercises the production wiring shape (M3):
// a Router with no upstream, exactly what sneat-go's pkg/modules/aicloud
// wires when no API key is configured — not a bare nil LLM, which only
// exercises Chat's own early nil-check and never reaches Router.Stream's
// first-item error path this test is meant to pin.
func TestChat_upstreamNotConfigured(t *testing.T) {
	withAuth(t, "u1")
	router := aicloud.NewRouter(nil, "claude-haiku-4-5-20251001")
	h := newTestHandler(t, router, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (M3: a first-item upstream error before any header is committed): %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct == cloudproto.ContentTypeSSE {
		t.Error("must not commit SSE headers when the very first item is an error")
	}
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if er.Error.Code != ai.ErrCodeUpstream {
		t.Errorf("error code = %q, want %q", er.Error.Code, ai.ErrCodeUpstream)
	}
	if er.Error.Message == "" || strings.Contains(er.Error.Message, "no AI upstream is configured") {
		t.Errorf("message must be the generic client-safe text (M4), not Router's internal detail: %q", er.Error.Message)
	}
}

// ---- decision tests ----

func TestDecision_decides(t *testing.T) {
	withAuth(t, "u1")
	chain := decision.Chain{Providers: []decision.Provider{
		deterministicDecider{fakeDecider{name: "rules", ok: true, d: decision.Decision{
			Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
			Intent:      decision.Scored{Value: "create", Confidence: 0.9},
			Interaction: decision.InteractionCommand,
		}}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, chain, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Decided || got.Decision.Module.Value != "calendar" {
		t.Errorf("got %+v", got)
	}
	// M2 ruling: a decider that reports no usage (this fakeDecider never
	// calls an LLM) must not write a zero-token row to the allowance ledger.
	if usage.consumeCalls != 0 {
		t.Errorf("Consume called %d times, want 0 (no usage reported)", usage.consumeCalls)
	}
}

// TestDecision_metersUsageViaLLMSink pins M2's metering mechanism: since
// decision.Provider.Decide reports no usage at all, the host wraps its
// decision upstream with aicloud.MeteringLLMProvider, and the handler
// attaches a sink (aicloud.WithDecisionEventSink) to the Decide call's
// context to capture the actual model and token usage of the underlying
// inference. This fake decider drives an LLM the way ai/decision/llmdecider
// does, so it exercises the real capture path end-to-end.
func TestDecision_metersUsageViaLLMSink(t *testing.T) {
	withAuth(t, "u1")
	inner := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Model: "claude-haiku-4-5-20251001"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 50, OutputTokens: 10}},
	}}
	wrapped := &aicloud.MeteringLLMProvider{Upstream: inner}
	chain := decision.Chain{Providers: []decision.Provider{
		fakeLLMBackedDecider{llm: wrapped, ok: true, d: decision.Decision{
			Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
			Interaction: decision.InteractionCommand,
		}},
	}}
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, chain, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Model != "claude-haiku-4-5-20251001" {
		t.Errorf("Model = %q, want the actual model id, not the provider name", got.Model)
	}
	if got.Usage == nil || got.Usage.InputTokens != 50 || got.Usage.OutputTokens != 10 {
		t.Fatalf("Usage = %+v, want the captured 50/10 tokens", got.Usage)
	}
	if usage.consumeCalls != 1 {
		t.Errorf("Consume called %d times, want 1", usage.consumeCalls)
	}
	if got := usage.used["u1/sneat"]; got != 60 {
		t.Errorf("ledger recorded %d tokens, want 60", got)
	}
}

// fakeLLMBackedDecider drains llm the way ai/decision/llmdecider does, so a
// sink attached to Decide's context (via aicloud.WithDecisionEventSink)
// observes the same events a real Jev call would produce.
type fakeLLMBackedDecider struct {
	llm ai.LLMProvider
	d   decision.Decision
	ok  bool
}

func (f fakeLLMBackedDecider) Name() string { return "fake-llm-decider" }

func (f fakeLLMBackedDecider) Decide(ctx context.Context, _ decision.Request) (decision.Decision, bool, error) {
	for _, err := range f.llm.Stream(ctx, ai.ChatRequest{Messages: []ai.Message{{Text: "decide"}}}) {
		if err != nil {
			return decision.Decision{}, false, err
		}
	}
	return f.d, f.ok, nil
}

func TestDecision_abstainIsNotAnError(t *testing.T) {
	withAuth(t, "u1")
	chain := decision.Chain{Providers: []decision.Provider{
		fakeDecider{name: "rules", ok: false},
	}}
	h := newTestHandler(t, nil, chain, newFakeUsageStore())
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "hmm", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("abstention must be HTTP 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Decided {
		t.Errorf("expected Decided=false, got %+v", got)
	}
}

func TestDecision_providerErrorIsNotAnError(t *testing.T) {
	withAuth(t, "u1")
	chain := decision.Chain{Providers: []decision.Provider{
		fakeDecider{name: "jev", err: fmt.Errorf("model unavailable")},
	}}
	h := newTestHandler(t, nil, chain, newFakeUsageStore())
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "hmm", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("provider error must never be HTTP 500, got %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Decided {
		t.Errorf("expected Decided=false after a provider error, got %+v", got)
	}
}

// TestDecision_ownRateLimiterIndependentOfChat pins m2: decision uses its
// own RateLimiter, not chat's. Exhausting chat's RateLimiter must not touch
// decision, and vice versa.
func TestDecision_ownRateLimiterIndependentOfChat(t *testing.T) {
	withAuth(t, "u1")
	chatLimiter := aicloud.NewRateLimiter(1, 0)
	decisionLimiter := aicloud.NewRateLimiter(1, 0)
	h := NewHandler(Config{
		LLM: simpleLLM("hi", "m1"),
		Decisions: decision.Chain{Providers: []decision.Provider{
			fakeDecider{name: "rules", ok: true, d: decision.Decision{
				Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
				Interaction: decision.InteractionCommand,
			}},
		}},
		Usage:               newFakeUsageStore(),
		Limits:              aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:            []string{"sneat"},
		RateLimiter:         chatLimiter,
		DecisionRateLimiter: decisionLimiter,
		Now:                 func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})

	// Exhaust chat's limiter only.
	releaseChat, ok := chatLimiter.Acquire("u1", h.cfg.Now())
	if !ok {
		t.Fatal("setup: expected to acquire chat's slot")
	}
	defer releaseChat()

	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("decision must not be blocked by chat's exhausted limiter, got %d: %s", rr.Code, rr.Body.String())
	}

	// Now exhaust decision's own limiter and confirm IT does get refused.
	releaseDecision, ok := decisionLimiter.Acquire("u1", h.cfg.Now())
	if !ok {
		t.Fatal("setup: expected to acquire decision's slot")
	}
	defer releaseDecision()
	req2 := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr = httptest.NewRecorder()
	h.Decision(rr, req2)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 once decision's own limiter is exhausted: %s", rr.Code, rr.Body.String())
	}
}

// ---- usage tests ----

func TestUsage_returnsAllowance(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.used["u1/sneat"] = 42
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	req := httptest.NewRequest(http.MethodGet, "/v0/ai/usage?product=sneat", nil)
	rr := httptest.NewRecorder()
	h.Usage(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.UsageResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Allowance == nil || got.Allowance.Used != 42 {
		t.Errorf("got %+v", got)
	}
}

func TestUsage_authRequired(t *testing.T) {
	withAuth(t, "")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodGet, "/v0/ai/usage?product=sneat", nil)
	rr := httptest.NewRecorder()
	h.Usage(rr, req)
	if rr.Code == http.StatusOK {
		t.Fatal("expected auth failure")
	}
}

func TestUsage_unknownProductRejected(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodGet, "/v0/ai/usage?product=unknown", nil)
	rr := httptest.NewRecorder()
	h.Usage(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}
