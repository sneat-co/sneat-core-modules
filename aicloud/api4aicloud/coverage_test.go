// Copyright 2026 Sneat.app

// coverage_test.go closes the statement-coverage gaps left after the r4
// fix round, per the founder's "100% statement coverage, everything
// mockable or seamed" directive for all of aicloud/** and
// pkg/modules/aicloud (not just what r4 itself touched). It reuses the
// existing fakeLLM/fakeUsageStore/fakeDecider seams already in
// handler_test.go rather than adding new production seams — every path
// below was already reachable through the Handler's existing dependency
// injection (Config fields), just not yet exercised by a test.
package api4aicloud

import (
	"bufio"
	"bytes"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// errReader is an io.Reader that always fails — used to exercise the
// readLimitedBody error branch in Chat/Decision, which io.ReadAll surfaces
// whenever the underlying request body errors mid-read.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("simulated read failure") }

// ---- handler.go ----

func TestRegisterHttpRoutes(t *testing.T) {
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	var registered []string
	RegisterHttpRoutes(h, func(method, path string, _ http.HandlerFunc) {
		registered = append(registered, method+" "+path)
	})
	want := []string{
		http.MethodPost + " /v0/" + cloudproto.PathChat,
		http.MethodPost + " /v0/" + cloudproto.PathDecision,
		http.MethodGet + " /v0/" + cloudproto.PathUsage,
		http.MethodPost + " /v0/" + cloudproto.PathInteraction,
	}
	if len(registered) != len(want) {
		t.Fatalf("registered %v, want %v", registered, want)
	}
	for i, w := range want {
		if registered[i] != w {
			t.Errorf("registered[%d] = %q, want %q", i, registered[i], w)
		}
	}
}

func TestProductOf_headerWins(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", nil)
	req.Header.Set(cloudproto.HeaderProduct, "datatug")
	if got := productOf(req, "sneat"); got != "datatug" {
		t.Errorf("productOf = %q, want the header value %q", got, "datatug")
	}
}

// ---- chat.go: Chat() HTTP-level branches ----

func TestChat_readBodyError(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", errReader{})
	// A plausible declared length (within chatVerify's min/max) so the
	// request clears content-length verification and actually reaches
	// readLimitedBody, where the real Read failure occurs.
	req.ContentLength = 40
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}

func TestChat_invalidJSON(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{not json`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}

func TestChat_emptyMessagesRejected(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}

func TestChat_rateLimiterSuccessPath(t *testing.T) {
	withAuth(t, "u1")
	h := NewHandler(Config{
		LLM:         simpleLLM("hi", "m1"),
		Usage:       newFakeUsageStore(),
		Limits:      aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:    []string{"sneat"},
		RateLimiter: aicloud.NewRateLimiter(2, 0),
		Now:         func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (rate limiter has capacity): %s", rr.Code, rr.Body.String())
	}
}

func TestChat_allowanceReadError(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.allowanceErr = errors.New("firestore unavailable")
	h := newTestHandler(t, simpleLLM("hi", "m1"), decision.Chain{}, usage)
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (fail closed on an allowance-read error): %s", rr.Code, rr.Body.String())
	}
}

func TestChat_llmNilAfterValidation(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (nil LLM): %s", rr.Code, rr.Body.String())
	}
}

// ---- chat.go: cappedMaxTokens ----

func TestCappedMaxTokens_passesThroughValidRequestedValue(t *testing.T) {
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore()) // MaxOutputTokens defaults
	const requested = 500
	if got := h.cappedMaxTokens(requested, 100000); got != requested {
		t.Errorf("cappedMaxTokens(%d, 100000) = %d, want the requested value passed through unchanged", requested, got)
	}
}

// ---- chat.go: streamChat / forwardChatEvent branches ----

// ignoresCtxLLM never checks ctx itself: it yields a first event immediately,
// then (after delay, deliberately not looking at ctx at all) tries to yield
// a second. This is what's needed to exercise streamChat's OWN producer
// goroutine select picking its <-ctx.Done() case while blocked trying to
// send to the (by-then unread) channel — every other fake LLM in this
// package checks ctx itself and stops cleanly before ever reaching that
// blocked send, which structurally cannot exercise that specific line.
type ignoresCtxLLM struct{ delay time.Duration }

func (l *ignoresCtxLLM) Name() string { return "ignores-ctx" }
func (l *ignoresCtxLLM) Stream(_ context.Context, _ ai.ChatRequest) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		if !yield(ai.Event{Type: ai.EventStarted, Provider: "fake"}, nil) {
			return
		}
		time.Sleep(l.delay)
		yield(ai.Event{Type: ai.EventTextDelta, Text: "late, after the client already disconnected"}, nil)
	}
}

func TestStreamChat_producerObservesCtxDoneWhileBlockedSending(t *testing.T) {
	withAuth(t, "u1")
	llm := &ignoresCtxLLM{delay: 300 * time.Millisecond}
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
	if !readUntil(t, reader, "response.started", 3*time.Second) {
		t.Fatal("did not observe the started event")
	}
	// The main read loop is not yet blocked on ch when we cancel — give it a
	// moment to reach its select and exit via <-ctx.Done(), stopping
	// consumption of ch, before the producer's delayed second event arrives
	// and finds nobody reading.
	cancel()
	_ = resp.Body.Close()
	time.Sleep(500 * time.Millisecond) // let the producer's blocked send hit ctx.Done() (line under test)
}

// TestStreamChat_firstItemIsAlreadyTheCompletion pins the "return
// immediately after forwarding the first item" branch: when the very first
// item off the upstream is itself EventCompleted (a one-shot response with
// no separate started/delta events), forwardChatEvent(first) already
// reports done=true and streamChat must return without ever entering its
// main pump loop.
func TestStreamChat_firstItemIsAlreadyTheCompletion(t *testing.T) {
	withAuth(t, "u1")
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 5, OutputTokens: 5}},
	}}
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	events := decodeSSE(t, rr.Body.String())
	if len(events) != 1 || events[0].Type != ai.EventCompleted {
		t.Fatalf("events = %+v, want exactly one EventCompleted", events)
	}
}

// TestStreamChat_pingWrittenOnIdleTicker pins the ": ping" comment branch:
// a stream held open with no upstream events for longer than PingInterval
// must still write ping comments to keep the connection alive.
func TestStreamChat_pingWrittenOnIdleTicker(t *testing.T) {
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
	h := NewHandler(Config{
		LLM:          llm,
		Usage:        newFakeUsageStore(),
		Limits:       aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products:     []string{"sneat"},
		PingInterval: 20 * time.Millisecond,
		Now:          func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
	})
	server := httptest.NewServer(http.HandlerFunc(h.Chat))
	t.Cleanup(server.Close)

	httpReq, _ := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	reader := bufio.NewReader(resp.Body)
	// A single readUntil call across the whole wait: the events before the
	// gate (started, chunk-1) flush first, then the stream sits idle past
	// PingInterval (with completion still held back by the gate) until a
	// ": ping" comment appears. readUntil's internal reader goroutine must
	// not be started twice against the same connection (it never stops
	// reading once started), so this waits for the ping directly rather
	// than chaining two calls.
	if !readUntil(t, reader, ": ping", 3*time.Second) {
		t.Fatal("did not observe a ping comment while the stream sat idle")
	}
	close(gate)
}

func TestChat_upstreamClosesWithNoItemsAtAll(t *testing.T) {
	withAuth(t, "u1")
	llm := &fakeLLM{events: nil} // closes the channel immediately, no first item
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (upstream produced nothing at all): %s", rr.Code, rr.Body.String())
	}
}

func TestChat_firstItemNonFatalShapedErrorStillTreatedFatal(t *testing.T) {
	withAuth(t, "u1")
	// The very first item is an EventError with a NIL Go error — the
	// "non-fatal mid-stream warning" shape, but as the FIRST item there is
	// nothing to "keep listening" past (firstItemErrorOf's doc).
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeInvalid, Message: "bad request"}},
	}}
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (ErrCodeInvalid): %s", rr.Code, rr.Body.String())
	}
}

func TestChat_midStreamFatalGoError(t *testing.T) {
	withAuth(t, "u1")
	llm := &fakeLLM{
		events: []ai.Event{
			{Type: ai.EventStarted, Provider: "fake"},
			{Type: ai.EventTextDelta, Text: "partial"},
		},
		err: errors.New("upstream connection reset"), // yielded after the events, as a fatal (zero-Event, err) pair
	}
	usage := newFakeUsageStore()
	h := newTestHandler(t, llm, decision.Chain{}, usage)
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (headers already committed by the first good item): %s", rr.Code, rr.Body.String())
	}
	events := decodeSSE(t, rr.Body.String())
	last := events[len(events)-1]
	if last.Type != ai.EventError || last.Error == nil || last.Error.Code != ai.ErrCodeUpstream {
		t.Fatalf("last event = %+v, want a terminal ErrCodeUpstream error frame", last)
	}
	// The estimate-fallback metering path must still have run (M1).
	if usage.consumeCalls == 0 {
		t.Error("expected metering to run on the mid-stream fatal-error exit path")
	}
}

func TestChat_midStreamNonFatalWarningIsDroppedNotForwarded(t *testing.T) {
	withAuth(t, "u1")
	llm := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Provider: "fake"},
		{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeUpstream, Message: "transient upstream hiccup"}}, // non-fatal: err is nil
		{Type: ai.EventTextDelta, Text: "still going"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 1, OutputTokens: 1}},
	}}
	h := newTestHandler(t, llm, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(`{"product":"sneat","messages":[{"role":"user","text":"hi"}]}`))
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	events := decodeSSE(t, rr.Body.String())
	for _, ev := range events {
		if ev.Type == ai.EventError {
			t.Fatalf("the non-fatal warning event must never be forwarded to the client: %+v", events)
		}
	}
	if events[len(events)-1].Type != ai.EventCompleted {
		t.Fatalf("stream must still complete normally after dropping the warning: %+v", events)
	}
}

// ---- chat.go: estimatedInputChars — Context/ToolCalls/ToolResults loops ----

func TestEstimatedInputChars_context_toolCalls_toolResults(t *testing.T) {
	req := ai.ChatRequest{
		Context: []ai.ContextBlock{{Text: "background info"}},
		Messages: []ai.Message{
			{Role: ai.RoleAssistant, ToolCalls: []ai.ToolCall{{ID: "1", Name: "search", Arguments: jsonv1.RawMessage(`{"q":"x"}`)}}},
			{Role: ai.RoleTool, ToolResults: []ai.ToolResult{{CallID: "1", Content: "result text"}}},
		},
	}
	want := len("background info") + len("search") + len(`{"q":"x"}`) + len("result text")
	if got := estimatedInputChars(req); got != want {
		t.Errorf("estimatedInputChars = %d, want %d", got, want)
	}
}

// ---- chat.go: meterCompletion / meterExit / consumeBestEffort (direct, same-package seam) ----

func TestMeterCompletion_usesLastUsageWhenCompletedUsageNil(t *testing.T) {
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	acc := &usageAccumulator{lastUsage: &ai.Usage{InputTokens: 10, OutputTokens: 5}, provider: "anthropic"}
	out := h.meterCompletion(context.Background(), "u1", "sneat", testDailyTokens, time.Now(), nil, acc)
	if out == nil || out.Allowance == nil {
		t.Fatalf("expected real usage (from acc.lastUsage) to be metered with an Allowance attached, got %+v", out)
	}
}

func TestMeterCompletion_estimatesWhenNoUsageAnywhere(t *testing.T) {
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	acc := &usageAccumulator{inputChars: 400, outputChars: 40}
	out := h.meterCompletion(context.Background(), "u1", "sneat", testDailyTokens, time.Now(), nil, acc)
	if out != nil {
		t.Errorf("an estimate must never be presented as real usage on the response, got %+v", out)
	}
	if usage.consumeCalls == 0 {
		t.Error("the estimate must still be recorded against the allowance")
	}
}

func TestMeterCompletion_nilUsageStoreSkipsMetering(t *testing.T) {
	h := newTestHandler(t, nil, decision.Chain{}, nil) // Config.Usage nil
	acc := &usageAccumulator{}
	completed := &ai.Usage{InputTokens: 1, OutputTokens: 1}
	out := h.meterCompletion(context.Background(), "u1", "sneat", testDailyTokens, time.Now(), completed, acc)
	if out != completed {
		t.Errorf("with no Usage store, meterCompletion must return completedUsage unchanged, got %+v", out)
	}
}

func TestMeterCompletion_consumeFailureReturnsCompletedUsageUnchanged(t *testing.T) {
	usage := newFakeUsageStore()
	usage.consumeErr = errors.New("firestore write failed")
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	acc := &usageAccumulator{}
	completed := &ai.Usage{InputTokens: 1, OutputTokens: 1}
	out := h.meterCompletion(context.Background(), "u1", "sneat", testDailyTokens, time.Now(), completed, acc)
	if out != completed {
		t.Errorf("a Consume failure must not attach a (nil) Allowance or otherwise alter completedUsage, got %+v", out)
	}
}

func TestMeterExit_nilUsageStoreIsNoOp(t *testing.T) {
	h := newTestHandler(t, nil, decision.Chain{}, nil) // Config.Usage nil
	acc := &usageAccumulator{inputChars: 100}
	h.meterExit(context.Background(), "u1", "sneat", testDailyTokens, time.Now(), acc) // must not panic
}

func TestConsumeBestEffort_zeroTokensSkipsWrite(t *testing.T) {
	usage := newFakeUsageStore()
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	if got := h.consumeBestEffort(context.Background(), "u1", "sneat", 0, testDailyTokens, time.Now()); got != nil {
		t.Errorf("consumeBestEffort(tokens=0) = %+v, want nil", got)
	}
	if usage.consumeCalls != 0 {
		t.Errorf("Consume was called %d times, want 0 for a zero-token amount", usage.consumeCalls)
	}
}

func TestConsumeBestEffort_consumeErrorReturnsNil(t *testing.T) {
	usage := newFakeUsageStore()
	usage.consumeErr = errors.New("firestore write failed")
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	if got := h.consumeBestEffort(context.Background(), "u1", "sneat", 100, testDailyTokens, time.Now()); got != nil {
		t.Errorf("consumeBestEffort on a Consume error = %+v, want nil", got)
	}
}

// ---- chat.go: fatalErrorOf / firstItemErrorOf / statusForPreStreamError / clientMessageForCode ----

func TestFatalErrorOf_nonEventErrorShapedGoError(t *testing.T) {
	item := evOrErr{ev: ai.Event{Type: ai.EventTextDelta}, err: errors.New("boom")}
	got := fatalErrorOf(item)
	if got == nil || got.Code != ai.ErrCodeUpstream || got.Message != "boom" || !got.Retryable {
		t.Errorf("fatalErrorOf(non-EventError, err) = %+v, want a generic retryable ErrCodeUpstream wrapping the Go error", got)
	}
}

func TestFirstItemErrorOf_nonFatalShapedEventErrorIsStillFatal(t *testing.T) {
	item := evOrErr{ev: ai.Event{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeQuota}}, err: nil}
	got := firstItemErrorOf(item)
	if got == nil || got.Code != ai.ErrCodeQuota {
		t.Errorf("firstItemErrorOf = %+v, want the wrapped ErrCodeQuota error", got)
	}
}

func TestStatusForPreStreamError_allCodes(t *testing.T) {
	tests := []struct {
		code       string
		wantStatus int
	}{
		{ai.ErrCodeInvalid, http.StatusBadRequest},
		{ai.ErrCodeRateLimited, http.StatusTooManyRequests},
		{ai.ErrCodeQuota, http.StatusTooManyRequests},
		{ai.ErrCodeUpstream, http.StatusBadGateway},
		{"something-unknown", http.StatusBadGateway},
	}
	for _, tt := range tests {
		status, code := statusForPreStreamError(&ai.Error{Code: tt.code})
		if status != tt.wantStatus {
			t.Errorf("statusForPreStreamError(%q) status = %d, want %d", tt.code, status, tt.wantStatus)
		}
		if tt.code == ai.ErrCodeInvalid || tt.code == ai.ErrCodeRateLimited || tt.code == ai.ErrCodeQuota {
			if code != tt.code {
				t.Errorf("statusForPreStreamError(%q) code = %q, want it preserved", tt.code, code)
			}
		} else if code != ai.ErrCodeUpstream {
			t.Errorf("statusForPreStreamError(%q) code = %q, want collapsed to ErrCodeUpstream", tt.code, code)
		}
	}
}

func TestClientMessageForCode_allCodes(t *testing.T) {
	tests := map[string]string{
		ai.ErrCodeInvalid:     "the requested model is not available",
		ai.ErrCodeRateLimited: "the AI service is rate limited, please retry shortly",
		ai.ErrCodeQuota:       "daily AI allowance exhausted",
		ai.ErrCodeUpstream:    "the AI service is temporarily unavailable",
		"something-unknown":   "the AI service is temporarily unavailable",
	}
	for code, want := range tests {
		if got := clientMessageForCode(code); got != want {
			t.Errorf("clientMessageForCode(%q) = %q, want %q", code, got, want)
		}
	}
}

// ---- decision.go ----

func TestDecision_authRequired(t *testing.T) {
	withAuth(t, "")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewBufferString(`{"product":"sneat"}`))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code == http.StatusOK {
		t.Fatalf("expected auth failure, got 200: %s", rr.Body.String())
	}
}

func TestDecision_readBodyError(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", errReader{})
	req.ContentLength = 40
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}

func TestDecision_invalidJSON(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewBufferString(`{not json`))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rr.Code, rr.Body.String())
	}
}

func TestDecision_unknownProductRejected(t *testing.T) {
	withAuth(t, "u1")
	h := newTestHandler(t, nil, decision.Chain{}, newFakeUsageStore())
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewBufferString(`{"product":"unknown","text":"hi","taxonomy":{}}`))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rr.Code, rr.Body.String())
	}
}

func TestDecision_allowanceReadError(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.allowanceErr = errors.New("firestore unavailable")
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rr.Code, rr.Body.String())
	}
}

func TestDecision_quotaExceeded(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.used["u1/sneat"] = testDailyTokens
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rr.Code, rr.Body.String())
	}
}

// TestDecision_serverSideTimeoutLogged pins the decideCtx.Err()!=nil logging
// branch (decision.go's "exceeded its server-side timeout" line): rather
// than actually waiting out decisionTimeout, the request's own context is
// handed in already cancelled — context.WithTimeout on an already-done
// parent yields an already-done child immediately, so the chain sees a dead
// ctx exactly as it would after a real timeout, without a real 3.5s wait.
func TestDecision_serverSideTimeoutLogged(t *testing.T) {
	withAuth(t, "u1")
	decider := fakeDecider{name: "jev", ok: false, err: nil} // simulates "gave up because ctx died"
	chain := decision.Chain{Providers: []decision.Provider{decider}}
	h := newTestHandler(t, nil, chain, newFakeUsageStore())

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already done before Decision even runs
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body)).WithContext(ctx)
	// withAuth stubs apicore's token lookup independent of ctx, so auth still
	// succeeds even though the request context is already cancelled.
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (Decision never 500s on a chain timeout/abstention): %s", rr.Code, rr.Body.String())
	}
	var got cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Decided {
		t.Errorf("expected Decided=false for an abstained/timed-out chain, got %+v", got)
	}
}

func TestDecision_consumeFailureIsLoggedNotFatal(t *testing.T) {
	withAuth(t, "u1")
	inner := &fakeLLM{events: []ai.Event{
		{Type: ai.EventStarted, Model: "m1"},
		{Type: ai.EventCompleted, Usage: &ai.Usage{InputTokens: 10, OutputTokens: 5}},
	}}
	wrapped := &aicloud.MeteringLLMProvider{Upstream: inner}
	chain := decision.Chain{Providers: []decision.Provider{
		fakeLLMBackedDecider{llm: wrapped, ok: true, d: decision.Decision{
			Module:      decision.Scored{Value: "calendar", Confidence: 0.9},
			Interaction: decision.InteractionCommand,
		}},
	}}
	usage := newFakeUsageStore()
	usage.consumeErr = errors.New("firestore write failed")
	h := newTestHandler(t, nil, chain, usage)
	body, _ := json.Marshal(decision.Request{Product: "sneat", Text: "book a haircut", Taxonomy: taxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.Decision(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("a metering failure must never turn into an HTTP error: status = %d: %s", rr.Code, rr.Body.String())
	}
}

// ---- usage.go ----

func TestUsage_allowanceReadError(t *testing.T) {
	withAuth(t, "u1")
	usage := newFakeUsageStore()
	usage.allowanceErr = errors.New("firestore unavailable")
	h := newTestHandler(t, nil, decision.Chain{}, usage)
	req := httptest.NewRequest(http.MethodGet, "/v0/ai/usage?product=sneat", nil)
	rr := httptest.NewRecorder()
	h.Usage(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rr.Code, rr.Body.String())
	}
}
