// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud/telemetry"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// decisionTimeout bounds the WHOLE decision.Chain.Decide call, across every
// provider in the chain — a safety net independent of each provider's own
// per-call timeout. S1: the host wires Jev with its own DecisionTimeout()
// overridden to ~3s (see sneat-go's pkg/modules/aicloud/providers.go), so
// this must stay comfortably above that — 3.5s, not the round-trip-equal 4s
// it was before — or the chain's per-provider bound would never be the one
// that actually fires. A provider that ignores ctx cancellation can still
// exceed this, but every provider this package wires (llmdecider) is
// HTTP-based and honors ctx.
const decisionTimeout = 3500 * time.Millisecond

// Decision serves POST /v0/ai/decision: authenticated, allowance-checked,
// rate-limited, runs the injected decision.Chain and returns a
// DecisionResponse. A model failure or a chain-wide abstention is
// Decided:false with the error logged — never an HTTP 500 — because
// decisions are optional for clients (see package doc).
func (h *Handler) Decision(w http.ResponseWriter, r *http.Request) {
	ctxWithUser, principal, ok := h.decisionCaller(w, r)
	if !ok {
		return // response already written
	}
	userID := ctxWithUser.User().GetUserID()
	if isReservedCaller(userID) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, "the caller is not allowed")
		return
	}

	body, err := readLimitedBody(r, maxDecisionBodyBytes)
	if err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "failed to read request body")
		return
	}
	var req decision.Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "invalid JSON body")
		return
	}

	product := productOf(r, req.Product)
	// A non-account principal is pinned to its own product: any other, and an
	// empty one, is refused exactly like a product this deployment does not serve.
	if !h.allowedProduct(product) || (principal != nil && product != principal.Product) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, fmt.Sprintf("product %q is not allowed", product))
		return
	}
	req.Product = product

	chain, ok := h.decisionChain(product, principal)
	if !ok {
		// A principal's product with no chain configured for non-account callers:
		// refused, never served by the account chain (see decisionChain).
		logf(r, "aicloud: no decision chain is configured for non-account callers of product=%s", product)
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, fmt.Sprintf("product %q is not allowed", product))
		return
	}

	now := h.cfg.Now()
	limit := h.cfg.Limits.DailyTokensFor(product)
	globalLimit := h.cfg.Limits.GlobalDailyTokensFor(product)

	// M2: same fail-closed allowance rule as chat (ruling m2).
	if h.cfg.Usage != nil {
		allowance, aerr := h.cfg.Usage.Allowance(ctxWithUser, userID, product, limit, now)
		if aerr != nil {
			logf(r, "aicloud: decision allowance read failed for product=%s user=%s: %v", product, userID, aerr)
			writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
			return
		}
		if limit > 0 && allowance.Used >= limit {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, clientMessageForCode(ai.ErrCodeQuota))
			return
		}
		// The product's ceiling on all callers together, with the same fail-closed rule.
		if globalLimit > 0 {
			global, gerr := h.cfg.Usage.Allowance(ctxWithUser, aicloud.GlobalAllowanceUserID, product, globalLimit, now)
			if gerr != nil {
				logf(r, "aicloud: decision global allowance read failed for product=%s: %v", product, gerr)
				writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
				return
			}
			if global.Used >= globalLimit {
				writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, clientMessageForCode(ai.ErrCodeQuota))
				return
			}
		}
	}

	// M2/m2: decision uses Config.DecisionRateLimiter, a SEPARATE instance
	// from chat's Config.RateLimiter — a chat stream can hold its
	// concurrency slot for minutes, so sharing one limiter would let a long
	// chat stream starve this same user's quick decision calls (or vice
	// versa).
	if h.cfg.DecisionRateLimiter != nil {
		release, ok := h.cfg.DecisionRateLimiter.Acquire(userID, now)
		if !ok {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeRateLimited, clientMessageForCode(ai.ErrCodeRateLimited))
			return
		}
		defer release()
	}

	if req.Now.IsZero() {
		req.Now = now
	}

	decideCtx, cancel := context.WithTimeout(ctxWithUser, decisionTimeout)
	defer cancel()

	// M2: capture the Jev inference's actual model and token usage via the
	// MeteringLLMProvider the host wraps its decision upstream with (see
	// aicloud.WithDecisionEventSink) — decision.Provider.Decide itself
	// reports neither.
	var captured capturedDecisionInference
	decideCtx = aicloud.WithDecisionCallStart(decideCtx, func(provider string, request ai.ChatRequest) { captured.start(provider, request, h.cfg.Now().UTC()) })
	decideCtx = aicloud.WithDecisionEventObserver(decideCtx, func(ev ai.Event, err error) { captured.observe(ev, err, h.cfg.Now().UTC()) })

	d, ok, trace := chain.Decide(decideCtx, req)
	interactionID := interactionIDOf(req.InteractionID)
	for _, call := range captured.calls {
		call.ModelTier = "decision"
		call.RouteReason = "decision"
		h.emitAICall(decideCtx, call, interactionID, userID, product, req.ClientContext)
	}
	steps := make([]cloudproto.DetectionStep, 0, len(trace.Attempts))
	for _, attempt := range trace.Attempts {
		steps = append(steps, cloudproto.DetectionStep{Method: detectionMethod(attempt.Provider), Detector: safeDimension(attempt.Provider), Result: safeDimension(attempt.Outcome)})
	}
	before := candidatesBefore(req.Taxonomy)
	after := before // nothing was narrowed unless the chain decided
	if ok {
		after = 1
	}
	chars, words := len([]rune(req.Text)), len(strings.Fields(req.Text))
	detectionPayload, _ := json.Marshal(telemetry.DetectionPayload{
		Steps: steps, Action: safeDimension(d.Intent.Value), Domain: safeDimension(d.Module.Value),
		UserMessageChars: chars, UserMessageWords: words,
		CandidatesBefore: before, CandidatesAfter: after, CacheHit: trace.Engine == aicloud.DecisionCacheName,
	})
	h.emit(ctxWithUser, telemetry.Event{EventID: uuid.NewString(), InteractionID: interactionID, EventType: "detection", OccurredAt: h.cfg.Now().UTC(), UserID: userID, Product: product, Payload: string(detectionPayload)}, req.ClientContext)
	for _, a := range trace.Attempts {
		if a.Outcome == "error" || a.Outcome == "timeout" {
			logf(r, "aicloud: decision provider %s %s: %s", a.Provider, a.Outcome, a.Detail)
		}
	}
	if !ok && decideCtx.Err() != nil {
		logf(r, "aicloud: decision chain exceeded its %s server-side timeout for product=%s user=%s", decisionTimeout, product, userID)
	}

	// What the engines consumed: an LLM decider's inference is observed through
	// the metering provider (captured); an engine that is not an LLM (the real
	// Jev) reports its usage on its trace attempts instead. Never both: a call
	// counted by the first is not counted again from the second.
	usage, tokens := captured.usage, captured.tokens()
	if usage == nil {
		usage, tokens = attemptsUsage(trace)
	}

	// M2: only record usage when there is any — an abstained/never-called
	// chain has nothing to bill, and a zero-token write would just be noise
	// in the allowance ledger.
	if h.cfg.Usage != nil && tokens > 0 {
		meterCtx := context.WithoutCancel(ctxWithUser)
		if _, cerr := h.cfg.Usage.Consume(meterCtx, userID, product, tokens, limit, now); cerr != nil {
			logf(r, "aicloud: decision usage record failed for product=%s user=%s: %v", product, userID, cerr)
		}
		if globalLimit > 0 {
			if _, cerr := h.cfg.Usage.Consume(meterCtx, aicloud.GlobalAllowanceUserID, product, tokens, globalLimit, now); cerr != nil {
				logf(r, "aicloud: decision global usage record failed for product=%s: %v", product, cerr)
			}
		}
	}

	resp := decisionResponse{DecisionResponse: cloudproto.DecisionResponse{Decided: ok}, Trace: newDecisionTrace(trace)}
	if ok {
		resp.Decision = d
	}
	// m4 ruling: resp.Model is the actual model id that answered, not the
	// provider name; resp.Usage is filled whenever the inference reported it,
	// regardless of whether the decision was accepted.
	resp.Model = responseModel(captured.model, trace, ok)
	resp.Usage = usage
	apicore.ReturnJSON(ctxWithUser, w, r, http.StatusOK, nil, resp)
}

// capturedDecisionInference accumulates what aicloud.MeteringLLMProvider
// observes during one Decide call, via observe as its event sink.
type capturedDecisionInference struct {
	model    string
	provider string
	usage    *ai.Usage
	calls    []aiCallObservation
}

func (c *capturedDecisionInference) start(provider string, req ai.ChatRequest, now time.Time) {
	call := newAICall(now)
	call.Provider = provider
	call.Model = req.Model
	call.UserMessageChars, call.UserMessageWords = messageMeasures(req.Messages)
	call.ContextMessageCount = len(req.Messages)
	call.ContextChars = estimatedInputChars(req)
	c.calls = append(c.calls, call)
}

func (c *capturedDecisionInference) observe(ev ai.Event, err error, now time.Time) {
	if ev.Type == ai.EventStarted {
		if ev.Model != "" {
			c.model = ev.Model
		}
		if ev.Provider != "" {
			// m2: needed by tokens()/billableTokens to sum usage per-adapter
			// correctly (e.g. never add ReasoningTokens on top of
			// OutputTokens, which already includes it).
			c.provider = ev.Provider
		}
	}
	if ev.Usage != nil {
		c.usage = ev.Usage
	}
	if len(c.calls) > 0 {
		c.calls[len(c.calls)-1].observe(ev, err, now)
	}
}

func (c *capturedDecisionInference) tokens() int64 {
	return billableTokens(c.usage, c.provider)
}

// detectionMethod names the detection method a decision provider stands for in
// telemetry. The mapping is explicit: a provider is what it is called, not
// whatever its name happens to contain, so a renamed or look-alike provider
// reads "unknown" until it is added here.
func detectionMethod(provider string) string {
	switch provider {
	case aicloud.DecisionCacheName, aicloud.ProviderJev, aicloud.ProviderLLMDecider:
		return provider
	}
	return "unknown"
}

// responseModel is the model id a decision response reports. An LLM inference
// observed through the metering provider wins (m4). Otherwise a cache hit says
// so ("decision-cache": no model ran), and a miss answered by another engine
// (the real Jev) reports that engine's model id, falling back to the name of
// the provider that decided.
func responseModel(captured string, trace decision.Trace, decided bool) string {
	switch {
	case captured != "":
		return captured
	case !decided:
		return ""
	case trace.Engine == aicloud.DecisionCacheName:
		return aicloud.DecisionCacheName
	case trace.Model != "":
		return trace.Model
	}
	return trace.DecidedBy
}

// attemptsUsage sums the usage engines reported on the chain's attempts. It
// returns nil and 0 when no attempt reported any (a cache hit, a rules answer,
// an abstaining chain), so a response then carries no usage.
func attemptsUsage(trace decision.Trace) (*ai.Usage, int64) {
	var in, out int64
	found := false
	for _, a := range trace.Attempts {
		if a.Usage == nil {
			continue
		}
		found = true
		in += int64(a.Usage.InputTokens)
		out += int64(a.Usage.OutputTokens)
	}
	if !found {
		return nil, 0
	}
	u := &ai.Usage{InputTokens: in, OutputTokens: out}
	return u, billableTokens(u, "")
}
