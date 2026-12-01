// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"fmt"
	"io"
	"iter"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/logus"
)

// defaultMaxOutputTokens is Config.MaxOutputTokens' default (see handler.go)
// — high enough that a default-thinking model isn't starved by a low
// ceiling the way the previous fixed 4096 did (that model family's adapter
// picks up to 16000 on its own when a caller leaves MaxTokens unset; this
// service now always sets MaxTokens explicitly, so its own ceiling has to be
// at least as generous or it would be the thing starving those models).
//
// m7: raised from 16000 to 20480 for headroom, not just parity. A
// Reasoning="high" request wants a large thinking budget on top of its
// visible-output budget; aichat's ai/anthropic adapter shrinks that thinking
// budget to fit under whatever MaxTokens ceiling it is given, and DISABLES
// thinking entirely rather than raise the ceiling on its own when the budget
// left under a small MaxTokens is too thin to be useful (see cappedMaxTokens:
// remaining daily allowance can push the effective ceiling for a given
// request well below this default). 16000 left a "high" reasoning request
// almost no headroom above its own thinking budget for visible output;
// 20480 keeps that headroom without changing behaviour for a request that
// never asks for reasoning at all.
const defaultMaxOutputTokens = 20480

// allowanceFloor is the minimum remaining daily allowance a request needs to
// proceed at all; below it the request is refused with ErrCodeQuota even
// though the caller is not yet fully exhausted, so a request is never
// admitted only to be truncated a few tokens in (M5).
const allowanceFloor = 2000

// estimatedCharsPerToken approximates a token as 4 characters for the
// output-estimate fallback (M1) when no provider ever reported real usage —
// a disconnect or upstream failure before any usage/completed event. It is
// intentionally crude: an estimate only has to bound the allowance, not bill
// precisely.
const estimatedCharsPerToken = 4

// Chat serves POST /v0/ai/chat: authenticated, allowance-checked, streamed
// chat completion. See package doc for the full behaviour contract.
func (h *Handler) Chat(w http.ResponseWriter, r *http.Request) {
	ctxWithUser, err := apicore.VerifyRequestAndCreateUserContext(w, r, chatVerify)
	if err != nil {
		return // response already written
	}

	// body/context size cap (M5): maxChatBodyBytes (256KB) bounds the whole
	// request — messages, system prompt and every context block together —
	// so there is no separate per-field limit to configure.
	body, err := readLimitedBody(r, maxChatBodyBytes)
	if err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "failed to read request body")
		return
	}
	var req ai.ChatRequest
	if err := json.Unmarshal(body, &req, jsonv1.DefaultOptionsV1()); err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "invalid JSON body")
		return
	}
	if len(req.Messages) == 0 {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "messages must not be empty")
		return
	}

	product := productOf(r, req.Product)
	if !h.allowedProduct(product) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, fmt.Sprintf("product %q is not allowed", product))
		return
	}
	req.Product = product

	// m1: drop stale ProviderState (e.g. Anthropic thinking-block replay
	// data) from any assistant turn before the conversation's most recent
	// user message, BEFORE validating or forwarding — a client is only
	// required to keep echoing that state for the turn(s) leading into its
	// current continuation (aichat's N2 replay-scope rule), and stripping it
	// here first is what makes maxProviderStateBytesTotal below a real,
	// reachable cap on what actually reaches upstream rather than one masked
	// by the (now much larger) wire body cap.
	req.Messages = stripStaleProviderState(req.Messages)

	// Tools/ToolChoice/Reasoning/ProviderState validation (strongo/aichat
	// PR #5 fields). The real reason is server-log-only (M4): the client
	// gets a fixed, generic "invalid request" message regardless of which
	// rule tripped.
	if reason, ok := h.validateChatFields(req, product); !ok {
		logf(r, "aicloud: chat request rejected (product=%s user=%s): %s", product, ctxWithUser.User().GetUserID(), reason)
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "the request is invalid")
		return
	}

	userID := ctxWithUser.User().GetUserID()
	now := h.cfg.Now()
	limit := h.cfg.Limits.DailyTokensFor(product)
	estimatedInputTokens := int64(estimatedInputChars(req) / estimatedCharsPerToken)
	meter, mode := h.meterAt(product, now)

	// m5: acquire the rate limiter BEFORE the Firestore allowance read, not
	// after — a user pinned against their concurrency/RPM ceiling should
	// never pay for a Firestore round trip (or contend for anyone else's)
	// only to be turned away by the rate limiter a moment later anyway.
	// release() is deferred immediately on a successful acquire so every
	// early return below (allowance-read failure, quota, nil LLM) releases
	// it.
	var release func()
	if h.cfg.RateLimiter != nil {
		rel, ok := h.cfg.RateLimiter.Acquire(userID, now)
		if !ok {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeRateLimited, "too many concurrent or per-minute AI requests")
			return
		}
		release = rel
	}
	if release != nil {
		defer release()
	}

	// M5 + ruling m2: an allowance read failure fails CLOSED. Silently
	// admitting a request we could not check the allowance for defeats the
	// allowance's purpose.
	remaining := limit
	if mode == aicloud.MeterEnforce {
		// The question meter replaces the token allowance: it is neither read nor written,
		// and no remaining allowance caps the answer (the meter's own ceiling does, below).
		remaining = 0
	} else if h.cfg.Usage != nil {
		allowance, aerr := h.cfg.Usage.Allowance(ctxWithUser, userID, product, limit, now)
		if aerr != nil {
			logf(r, "aicloud: chat allowance read failed for product=%s user=%s: %v", product, userID, aerr)
			writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, "the AI service is temporarily unavailable")
			return
		}
		remaining = limit - allowance.Used
		// m3: the floor must cover this request's own estimated input, not
		// just leave allowanceFloor of general headroom — otherwise a
		// request with a large estimated input can be admitted with
		// `remaining` sitting just above allowanceFloor and then blow
		// through it on input tokens alone before a single output token is
		// billed.
		if limit > 0 && remaining < estimatedInputTokens+allowanceFloor {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, "daily AI allowance exhausted")
			return
		}
	}
	req.MaxTokens = h.cappedMaxTokens(req.MaxTokens, remaining)

	if h.cfg.LLM == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, "AI is not configured")
		return
	}
	var prepared aicloud.PreparedChatCall
	var preparedRef *aicloud.PreparedCallRef
	callID := ""
	if meter != nil && meter.RequireMoney {
		if mode == aicloud.MeterOff || meter.MaxOutputTokens <= 0 {
			meterUnavailable(w, true)
			return
		}
		req.MaxTokens = min(req.MaxTokens, int(meter.MaxOutputTokens))
		preparer, supportsGuarded := h.cfg.LLM.(interface {
			PrepareGuardedChat(ai.ChatRequest) (aicloud.PreparedChatCall, error)
		})
		if !supportsGuarded {
			meterUnavailable(w, true)
			return
		}
		requestedModel := req.Model
		prepared, err = preparer.PrepareGuardedChat(req)
		if err != nil || prepared == nil {
			meterUnavailable(w, true)
			return
		}
		ref := prepared.Info()
		if ref.Validate() != nil || ref.MaxOutputTokens > req.MaxTokens || meter.ModelFor(requestedModel) != ref.ModelID {
			meterUnavailable(w, true)
			return
		}
		req.Model = ref.ModelID
		req.MaxTokens = ref.MaxOutputTokens
		preparedRef = &ref
		callID = uuid.NewString()
	}

	question, ok := h.admitQuestion(w, r, ctxWithUser, meter, mode, questionCall{
		product: product, userID: userID, kind: aicloud.CallChat,
		interactionID: req.InteractionID, text: lastUserText(req.Messages), model: req.Model,
		inputTokens: meterInputTokens(req), now: now, callID: callID, prepared: preparedRef,
	})
	if !ok {
		return // the meter refused, and the response is written
	}
	if prepared == nil && question.enforcing() {
		req.MaxTokens = min(req.MaxTokens, int(meter.MaxOutputTokens))
	}

	h.streamChat(w, r, ctxWithUser, req, userID, product, limit, now, question, prepared)
}

// cappedMaxTokens applies the M5/item-3 ceilings: never above
// Config.MaxOutputTokens, and never above the caller's remaining allowance
// (so a request cannot be admitted past the floor check and then billed past
// what remains). remaining<=0 (no configured limit) skips the allowance
// ceiling. It ALWAYS returns a positive value — the caller must assign the
// result to req.MaxTokens unconditionally, even when the request left it
// unset, so the adapter's own "MaxTokens==0" default-picking logic (e.g.
// ai/anthropic's up-to-16000 bump for default-thinking models) never runs:
// this service's own ceiling is authoritative.
func (h *Handler) cappedMaxTokens(requested int, remaining int64) int {
	ceiling := h.cfg.MaxOutputTokens
	if remaining > 0 && remaining < int64(ceiling) {
		ceiling = int(remaining)
	}
	if requested <= 0 || requested > ceiling {
		return ceiling
	}
	return requested
}

// evOrErr pumps one iter.Seq2[ai.Event, error] item.
type evOrErr struct {
	ev  ai.Event
	err error
}

// streamChat writes the SSE response. It never buffers the full response:
// each upstream event is written and flushed as soon as it arrives, with an
// idle ": ping" comment every PingInterval. ctx (derived from the request's
// context) is what cancels the upstream call on client disconnect.
//
// M3: the first item off the upstream is read BEFORE any header is
// committed. A first-item error (invalid model, upstream unreachable, ...)
// is reported as an ordinary HTTP error with cloudproto.ErrorResponse; only
// once the first item proves to be a live event (normally EventStarted) does
// this method commit 200 + SSE headers.
//
// M1: usage is metered on every exit path exactly once (meter() is
// idempotent), including a client disconnect or a mid-stream failure — with
// an estimated token count (input chars/4 + streamed output chars/4) when no
// provider ever reported real usage.
func (h *Handler) streamChat(w http.ResponseWriter, r *http.Request, ctx context.Context, req ai.ChatRequest, userID, product string, limit int64, now time.Time, question *admittedQuestion, prepared ...aicloud.PreparedChatCall) {
	interactionID := interactionIDOf(req.InteractionID)
	call := newAICall(h.cfg.Now().UTC())
	call.ModelTier = "general"
	call.RouteReason = req.Metadata["path"]
	call.UserMessageChars, call.UserMessageWords = messageMeasures(req.Messages)
	call.ContextMessageCount = len(req.Messages)
	call.ContextChars = estimatedInputChars(req)
	defer func() { h.emitAICall(ctx, call, interactionID, userID, product, req.ClientContext) }()
	ch := make(chan evOrErr)
	go func() {
		defer close(ch)
		var stream iter.Seq2[ai.Event, error]
		if len(prepared) > 0 && prepared[0] != nil {
			stream = prepared[0].Stream(ctx)
		} else {
			stream = h.cfg.LLM.Stream(ctx, req)
		}
		for ev, err := range stream {
			select {
			case ch <- evOrErr{ev: ev, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	first, chOpen := <-ch
	if !chOpen {
		question.giveBack(ctx) // nothing was answered
		writeErrorResponse(w, http.StatusBadGateway, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
		return
	}
	call.observe(first.ev, first.err, h.cfg.Now().UTC())
	if fatalErr := firstItemErrorOf(first); fatalErr != nil {
		question.giveBack(ctx) // nothing was answered
		logus.Errorf(ctx, "aicloud: chat stream failed before it started (product=%s user=%s): %v", product, userID, fatalErr)
		status, code := statusForPreStreamError(fatalErr)
		writeErrorResponse(w, status, code, clientMessageForCode(code))
		return
	}

	w.Header().Set("Content-Type", cloudproto.ContentTypeSSE)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	acc := &usageAccumulator{inputChars: estimatedInputChars(req), question: question}
	// With the question meter enforcing there is no token metering to do on exit.
	metered := question.enforcing()
	meter := func() {
		if metered {
			return
		}
		metered = true
		h.meterExit(ctx, userID, product, limit, now, acc)
	}
	defer meter()

	ticker := time.NewTicker(h.cfg.PingInterval)
	defer ticker.Stop()

	// Forward the already-read first item, then continue pumping the rest.
	if done := h.forwardChatEvent(w, rc, first, acc, ctx, userID, product, limit, now, &metered); done {
		return
	}

	for {
		select {
		case item, ok := <-ch:
			if !ok {
				// m6: the upstream closed without a terminal event at all —
				// neither response.completed nor a fatal error. The client
				// must not read a silent EOF as success (truncation).
				acc.giveBackIfSilent(ctx)
				_ = cloudproto.WriteEvent(w, ai.Event{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeUpstream, Message: "stream ended unexpectedly"}})
				_ = rc.Flush()
				return
			}
			call.observe(item.ev, item.err, h.cfg.Now().UTC())
			if done := h.forwardChatEvent(w, rc, item, acc, ctx, userID, product, limit, now, &metered); done {
				return
			}
		case <-ticker.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			_ = rc.Flush()
		case <-ctx.Done():
			return
		}
	}
}

// forwardChatEvent writes one already-received item to the client, updates
// acc for the M1 estimate, and meters on response.completed (attaching the
// resulting ai.Allowance to that event before it is written). It returns
// done=true when the stream is over (completed or a fatal error) and the
// caller must not read from ch again.
func (h *Handler) forwardChatEvent(w http.ResponseWriter, rc *http.ResponseController, item evOrErr, acc *usageAccumulator, ctx context.Context, userID, product string, limit int64, now time.Time, metered *bool) (done bool) {
	if fatalErr := fatalErrorOf(item); fatalErr != nil {
		acc.giveBackIfSilent(ctx)
		logus.Errorf(ctx, "aicloud: chat stream failed mid-response (product=%s user=%s): %v", product, userID, fatalErr)
		_ = cloudproto.WriteEvent(w, ai.Event{Type: ai.EventError, Error: &ai.Error{Code: ai.ErrCodeUpstream, Message: clientMessageForCode(ai.ErrCodeUpstream)}})
		_ = rc.Flush()
		return true
	}
	// S2: a non-fatal (EventError, nil) mid-stream warning is never
	// forwarded. Two independent reasons: it would leak upstream error text
	// to the client (M4), and the client's cloudproto.ReadEvents treats ANY
	// EventError frame as the terminal pair and stops reading regardless of
	// whether the server considered it fatal — forwarding one would silently
	// truncate an otherwise-successful response. Log it server-side and keep
	// streaming.
	if item.ev.Type == ai.EventError {
		logus.Warningf(ctx, "aicloud: chat stream non-fatal warning dropped (product=%s user=%s): %v", product, userID, item.ev.Error)
		return false
	}
	ev := item.ev
	if deliversOutput(ev) {
		acc.delivered = true
	}
	if ev.Type == ai.EventTextDelta {
		acc.outputChars += len(ev.Text)
	}
	if ev.Type == ai.EventToolCall && ev.ToolCall != nil {
		// A tool call is generated output too (M1's estimate fallback).
		acc.outputChars += len(ev.ToolCall.Name) + len(ev.ToolCall.Arguments)
	}
	if ev.Type == ai.EventCompleted && len(ev.ProviderState) > 0 {
		// ProviderState (e.g. Anthropic thinking blocks) is also generated
		// output the caller will be billed to store/replay.
		acc.outputChars += len(ev.ProviderState)
	}
	if ev.Type == ai.EventStarted && ev.Provider != "" {
		// m2: which adapter is answering, captured once at the start of the
		// stream — billableTokens/Usage.BillableTokens needs it to sum a
		// Usage report correctly per provider (e.g. never add
		// ReasoningTokens, which every adapter already folds into
		// OutputTokens).
		acc.provider = ev.Provider
	}
	if ev.Usage != nil {
		acc.lastUsage = ev.Usage
	}
	if ev.Type == ai.EventCompleted {
		*metered = true
		if acc.question.enforcing() {
			ev.Usage = acc.question.withAllowance(ev.Usage)
		} else {
			ev.Usage = h.meterCompletion(ctx, userID, product, limit, now, ev.Usage, acc)
		}
	}
	_ = cloudproto.WriteEvent(w, ev)
	_ = rc.Flush()
	return ev.Type == ai.EventCompleted
}

// usageAccumulator tracks what streamChat needs to either report real usage
// or (M1) estimate it when the stream never reported any.
type usageAccumulator struct {
	inputChars  int
	outputChars int
	lastUsage   *ai.Usage
	// provider is the upstream adapter name (ai.Event.Provider, captured
	// from EventStarted) billableTokens needs to sum a Usage correctly
	// (m2). Empty until EventStarted arrives; billableTokens/
	// Usage.BillableTokens("") still sums safely (its default case), just
	// without the per-adapter subset corrections a known provider name
	// gets.
	provider string
	// question is the admitted question of a call the question meter counts, nil
	// otherwise. It is what a failure before any output gives back.
	question *admittedQuestion
	// delivered says output reached the client: text, a tool call or a structured
	// answer. It is kept apart from outputChars, which only estimates tokens.
	delivered bool
}

// deliversOutput says an event carries output to the client: text, a tool call or a
// structured answer.
func deliversOutput(ev ai.Event) bool {
	switch ev.Type {
	case ai.EventTextDelta:
		return ev.Text != ""
	case ai.EventToolCall:
		return ev.ToolCall != nil
	case ai.EventStructured:
		return len(ev.Structured) > 0
	}
	return false
}

// giveBackIfSilent gives the question back when the call failed before it produced any
// output. After output began the cost was incurred and the question stays counted.
func (a *usageAccumulator) giveBackIfSilent(ctx context.Context) {
	if !a.delivered {
		a.question.giveBack(ctx)
	}
}

// estimatedInputChars sums the text a request sends upstream: the system
// prompt, every context block, every message's text, and — since strongo/aichat
// PR #5 — every tool's declaration (name/description/schema), every message's
// ToolCalls/ToolResults, and every message's ProviderState (opaque replay
// content that still costs input tokens upstream).
func estimatedInputChars(req ai.ChatRequest) int {
	n := len(req.System)
	for _, c := range req.Context {
		n += len(c.Text)
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Schema)
	}
	for _, m := range req.Messages {
		n += len(m.Text) + len(m.ProviderState)
		for _, tc := range m.ToolCalls {
			n += len(tc.Name) + len(tc.Arguments)
		}
		for _, tr := range m.ToolResults {
			n += len(tr.Content)
		}
	}
	return n
}

// estimatedUsage turns character counts into a rough token estimate (M1).
func (a *usageAccumulator) estimatedUsage() ai.Usage {
	return ai.Usage{
		InputTokens:  int64(a.inputChars / estimatedCharsPerToken),
		OutputTokens: int64(a.outputChars / estimatedCharsPerToken),
	}
}

// meterCompletion records the final token usage (best-effort — a metering
// failure is logged, never surfaced to the client) and returns a Usage
// carrying the resulting ai.Allowance, for the response.completed event.
func (h *Handler) meterCompletion(ctx context.Context, userID, product string, limit int64, now time.Time, completedUsage *ai.Usage, acc *usageAccumulator) *ai.Usage {
	usage := completedUsage
	if usage == nil {
		usage = acc.lastUsage
	}
	real := usage != nil
	if usage == nil {
		est := acc.estimatedUsage()
		usage = &est
	}
	if h.cfg.Usage == nil {
		return completedUsage
	}
	tokens := billableTokens(usage, acc.provider)
	allowance := h.consumeBestEffort(ctx, userID, product, tokens, limit, now)
	if allowance == nil {
		return completedUsage
	}
	if !real {
		// The estimate is for allowance accounting only — never presented to
		// the client as if it were the provider's own reported usage.
		return completedUsage
	}
	out := *usage
	out.Allowance = allowance
	return &out
}

// meterExit is the M1 fallback metering path for every exit that does NOT go
// through meterCompletion: a client disconnect, a mid-stream upstream
// failure, or an unexpected channel close. It always runs on a context that
// keeps auth/trace values but drops cancellation, because metering must
// survive the very disconnect that triggered it.
func (h *Handler) meterExit(ctx context.Context, userID, product string, limit int64, now time.Time, acc *usageAccumulator) {
	if h.cfg.Usage == nil {
		return
	}
	usage := acc.lastUsage
	if usage == nil {
		est := acc.estimatedUsage()
		usage = &est
	}
	tokens := billableTokens(usage, acc.provider)
	h.consumeBestEffort(ctx, userID, product, tokens, limit, now)
}

// consumeBestEffort calls UsageStore.Consume on a cancellation-free context
// and logs (never returns) a failure. tokens<=0 skips the write entirely —
// there is nothing to record (see ruling M2 for the decision endpoint's
// identical rule).
func (h *Handler) consumeBestEffort(ctx context.Context, userID, product string, tokens, limit int64, now time.Time) *ai.Allowance {
	if tokens <= 0 {
		return nil
	}
	meterCtx := context.WithoutCancel(ctx)
	allowance, err := h.cfg.Usage.Consume(meterCtx, userID, product, tokens, limit, now)
	if err != nil {
		logus.Errorf(meterCtx, "aicloud: chat usage record failed for product=%s user=%s: %v", product, userID, err)
		return nil
	}
	return &allowance
}

// fatalErrorOf normalises one pumped item into a client-safe *ai.Error, or
// nil when it is not a fatal error. A fatal item is either (event, err) with
// a non-nil Go error (any shape of event — the contract does not guarantee
// the event itself is typed EventError), or an (EventError event, nil error)
// pair whose Error field is set (the newer aichat contract's non-fatal
// EventError shape is only non-fatal when the surrounding stream keeps
// going; as the very first or a mid-stream terminal item read here it is
// always treated as fatal because nothing else follows it on this path).
func fatalErrorOf(item evOrErr) *ai.Error {
	if item.err == nil {
		return nil
	}
	if item.ev.Type == ai.EventError && item.ev.Error != nil {
		return item.ev.Error
	}
	return &ai.Error{Code: ai.ErrCodeUpstream, Message: item.err.Error(), Retryable: true}
}

// firstItemErrorOf is fatalErrorOf's counterpart for the very first item off
// the upstream (M3). An EventError there is always treated as fatal even
// when its Go error is nil (the "non-fatal EventError" shape only makes
// sense mid-stream, after a client has already received its 200 and can
// keep listening past a warning — nothing has streamed yet here, so there is
// no "keep listening" to fall back to).
func firstItemErrorOf(item evOrErr) *ai.Error {
	if fatal := fatalErrorOf(item); fatal != nil {
		return fatal
	}
	if item.ev.Type == ai.EventError && item.ev.Error != nil {
		return item.ev.Error
	}
	return nil
}

// statusForPreStreamError maps a pre-stream fatal error to the HTTP status
// and client-facing code the caller sees (M3). ErrCodeInvalid and
// ErrCodeRateLimited/ErrCodeQuota are ours or actionable enough to keep;
// everything else (including an upstream auth failure — see M4) collapses
// to a generic ErrCodeUpstream so no upstream-specific code or detail ever
// reaches the client.
func statusForPreStreamError(e *ai.Error) (status int, code string) {
	switch e.Code {
	case ai.ErrCodeInvalid:
		return http.StatusBadRequest, ai.ErrCodeInvalid
	case ai.ErrCodeRateLimited:
		return http.StatusTooManyRequests, ai.ErrCodeRateLimited
	case ai.ErrCodeQuota:
		return http.StatusTooManyRequests, ai.ErrCodeQuota
	default:
		return http.StatusBadGateway, ai.ErrCodeUpstream
	}
}

// clientMessageForCode is the fixed, content-free message sent to clients
// for each error code (M4): upstream error text (auth failures, provider
// messages, URLs, ...) never reaches a client — only this repo's own
// server-side log does (see the logus.Errorf calls around every use).
func clientMessageForCode(code string) string {
	switch code {
	case ai.ErrCodeInvalid:
		return "the requested model is not available"
	case ai.ErrCodeRateLimited:
		return "the AI service is rate limited, please retry shortly"
	case ai.ErrCodeQuota:
		return "daily AI allowance exhausted"
	default:
		return "the AI service is temporarily unavailable"
	}
}
