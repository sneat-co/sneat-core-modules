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
	ctxWithUser, err := apicore.VerifyRequestAndCreateUserContext(w, r, decisionVerify)
	if err != nil {
		return // response already written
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
	if !h.allowedProduct(product) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, fmt.Sprintf("product %q is not allowed", product))
		return
	}
	req.Product = product

	userID := ctxWithUser.User().GetUserID()
	now := h.cfg.Now()
	limit := h.cfg.Limits.DailyTokensFor(product)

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

	d, ok, trace := h.cfg.Decisions.Decide(decideCtx, req)
	interactionID := interactionIDOf(req.InteractionID)
	for _, call := range captured.calls {
		call.ModelTier = "decision"
		call.RouteReason = "decision"
		h.emitAICall(decideCtx, call, interactionID, userID, product, req.ClientContext)
	}
	steps := make([]cloudproto.DetectionStep, 0, len(trace.Attempts))
	for _, attempt := range trace.Attempts {
		method := "unknown"
		if strings.Contains(strings.ToLower(attempt.Provider), "jev") {
			method = "jev"
		}
		steps = append(steps, cloudproto.DetectionStep{Method: method, Detector: safeDimension(attempt.Provider), Result: safeDimension(attempt.Outcome)})
	}
	chars, words := len([]rune(req.Text)), len(strings.Fields(req.Text))
	detectionPayload, _ := json.Marshal(struct {
		Steps            []cloudproto.DetectionStep `json:"steps"`
		Action           string                     `json:"action,omitempty"`
		Domain           string                     `json:"domain,omitempty"`
		UserMessageChars int                        `json:"user_message_chars"`
		UserMessageWords int                        `json:"user_message_words"`
	}{Steps: steps, Action: safeDimension(d.Intent.Value), Domain: safeDimension(d.Module.Value), UserMessageChars: chars, UserMessageWords: words})
	h.emit(ctxWithUser, telemetry.Event{EventID: uuid.NewString(), InteractionID: interactionID, EventType: "detection", OccurredAt: h.cfg.Now().UTC(), UserID: userID, Product: product, Payload: string(detectionPayload)}, req.ClientContext)
	for _, a := range trace.Attempts {
		if a.Outcome == "error" || a.Outcome == "timeout" {
			logf(r, "aicloud: decision provider %s %s: %s", a.Provider, a.Outcome, a.Detail)
		}
	}
	if !ok && decideCtx.Err() != nil {
		logf(r, "aicloud: decision chain exceeded its %s server-side timeout for product=%s user=%s", decisionTimeout, product, userID)
	}

	// M2: only record usage when there is any — an abstained/never-called
	// chain has nothing to bill, and a zero-token write would just be noise
	// in the allowance ledger.
	if h.cfg.Usage != nil && captured.tokens() > 0 {
		meterCtx := context.WithoutCancel(ctxWithUser)
		if _, cerr := h.cfg.Usage.Consume(meterCtx, userID, product, captured.tokens(), limit, now); cerr != nil {
			logf(r, "aicloud: decision usage record failed for product=%s user=%s: %v", product, userID, cerr)
		}
	}

	resp := cloudproto.DecisionResponse{Decided: ok}
	if ok {
		resp.Decision = d
	}
	// m4 ruling: resp.Model is the actual model id that answered, not the
	// provider name; resp.Usage is filled whenever the inference reported it,
	// regardless of whether the decision was accepted.
	if captured.model != "" {
		resp.Model = captured.model
	} else if ok {
		resp.Model = trace.DecidedBy
	}
	resp.Usage = captured.usage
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
