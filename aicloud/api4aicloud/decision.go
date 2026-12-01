// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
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
	if err := json.Unmarshal(body, &req, jsonv1.DefaultOptionsV1()); err != nil {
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
	meter, mode := h.meterAt(product, now)
	if principal != nil {
		mode = aicloud.MeterOff // a caller that is not an account has no plan to count against
	}

	// Spending by a caller that is not an account is only ever allowed under a
	// meter: with no usage store it is refused (fail closed), as it is by the meter
	// breaker after repeated meter write failures (see spendGate). A request body
	// over the product's limit is refused before anything is spent. An account keeps
	// the pre-existing behaviour: a meter write that fails is logged and the answer
	// still served.
	if principal != nil && h.cfg.Usage == nil {
		logf(r, "aicloud: non-account decision refused: there is no usage store for product=%s", product)
		httpRefusal(w, spendUnavailable)
		return
	}
	if principal != nil && int64(len(body)) > h.cfg.Limits.NonAccountRequestBytesFor(product) {
		writeErrorResponse(w, http.StatusRequestEntityTooLarge, ai.ErrCodeInvalid, "the request is too large")
		return
	}
	// An allowance document is named "<product>_<user>_<day>": a product with a
	// '_' in it could name the global document of another product's user. Refuse to
	// run a global ceiling on such a product (fail closed).
	if globalLimit > 0 && strings.Contains(product, "_") {
		logf(r, "aicloud: a global ceiling cannot be enforced for product=%s: its name contains '_'", product)
		httpRefusal(w, spendUnavailable)
		return
	}

	// M2: same fail-closed allowance rule as chat (ruling m2). With the question meter
	// enforcing, the meter replaces the per-caller token allowance.
	if h.cfg.Usage != nil && mode != aicloud.MeterEnforce {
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

	question, ok := h.admitQuestion(w, r, ctxWithUser, meter, mode, questionCall{
		product: product, userID: userID, kind: aicloud.CallDecision,
		interactionID: req.InteractionID, text: req.Text,
		inputTokens: int64(len(body) / estimatedCharsPerToken), now: now,
	})
	if !ok {
		return // the meter refused, and the response is written
	}

	if req.Now.IsZero() {
		req.Now = now
	}

	decideCtx, cancel := context.WithTimeout(ctxWithUser, decisionTimeout)
	defer cancel()

	// The spend gate admits the engines' spend: the principal's per-interaction
	// charge and the product's global ceiling, reserved atomically before an engine
	// runs. A chain whose provider reserves at the moment it runs an engine (the
	// decision cache) serves hits for free, even when a ceiling is reached; for
	// any other chain the gate is reserved here, before the chain.
	gate := &spendGate{
		usage: h.cfg.Usage, principal: principal, interactionID: req.InteractionID, question: questionDigest(req), product: product, now: now,
		// What a call is assumed to cost grows with the request, so a large request
		// cannot reserve (or be charged) a flat estimate.
		estimate: h.cfg.Limits.DecisionCallEstimateForRequest(product, len(body)), globalLimit: globalLimit,
		logf: func(format string, args ...any) { logf(r, format, args...) },
	}
	if principal != nil {
		gate.breakerOpen = func() bool { return h.breaker.isOpen(now) }
	}
	decideCtx = aicloud.WithSpendReserver(decideCtx, engineReserver{gate})
	if !chainReservesSpend(chain) {
		if err := gate.Reserve(decideCtx); err != nil {
			question.giveBack(ctxWithUser) // refused before anything ran
			httpRefusal(w, gate.refusalOf())
			return
		}
	}

	// M2: capture the Jev inference's actual model and token usage via the
	// MeteringLLMProvider the host wraps its decision upstream with (see
	// aicloud.WithDecisionEventSink) — decision.Provider.Decide itself
	// reports neither.
	var captured capturedDecisionInference
	decideCtx = aicloud.WithDecisionCallStart(decideCtx, func(provider string, request ai.ChatRequest) { captured.start(provider, request, h.cfg.Now().UTC()) })
	decideCtx = aicloud.WithDecisionEventObserver(decideCtx, func(ev ai.Event, err error) { captured.observe(ev, err, h.cfg.Now().UTC()) })

	d, ok, trace := chain.Decide(decideCtx, req)
	// Meter what ran before anything else, refused or not: a refusal says the
	// provider that asked for spend was refused, not that nothing else ran.
	usage, tokens := engineSpend(&captured, trace, gate.engineAsked(), gate.estimate, freeProviders(chain))
	if h.cfg.Usage != nil {
		h.meter(context.WithoutCancel(ctxWithUser), r, principal, gate, userID, product, tokens, limit, globalLimit, now, !question.enforcing())
	}
	if why := gate.refusalOf(); why != spendAllowed {
		// A provider asked for spend at its engine and was refused: nothing it
		// guards ran.
		question.giveBack(ctxWithUser)
		httpRefusal(w, why)
		return
	}
	if decisionFailed(ok, trace) {
		question.giveBack(ctxWithUser) // an error or a timeout, and nothing decided
	}
	// The verdict, not the chain's "ok": a chain that keeps non-selected answers
	// (decision.Chain.KeepNonSelected) returns ok=true for one the policy refused,
	// and such a decision must not be reported as decided (aichat v0.7.0).
	decided := ok && d.Actionable()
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
	if decided {
		after = 1
	}
	chars, words := len([]rune(req.Text)), len(strings.Fields(req.Text))
	detectionPayload, _ := json.Marshal(telemetry.DetectionPayload{
		Steps: steps, Action: safeDimension(d.Intent.Value), Domain: safeDimension(d.Module.Value),
		UserMessageChars: chars, UserMessageWords: words,
		CandidatesBefore: before, CandidatesAfter: after, CacheHit: trace.Engine == aicloud.DecisionCacheName,
	}, jsonv1.DefaultOptionsV1())
	h.emit(ctxWithUser, telemetry.Event{EventID: uuid.NewString(), InteractionID: interactionID, EventType: "detection", OccurredAt: h.cfg.Now().UTC(), UserID: userID, Product: product, Payload: string(detectionPayload)}, req.ClientContext)
	for _, a := range trace.Attempts {
		if a.Outcome == "error" || a.Outcome == "timeout" {
			logf(r, "aicloud: decision provider %s %s: %s", a.Provider, a.Outcome, a.Detail)
		}
	}
	if !ok && decideCtx.Err() != nil {
		logf(r, "aicloud: decision chain exceeded its %s server-side timeout for product=%s user=%s", decisionTimeout, product, userID)
	}

	resp := decisionResponse{DecisionResponse: cloudproto.DecisionResponse{Decided: decided}, Trace: newDecisionTrace(trace)}
	if decided {
		resp.Decision = d
	}
	// m4 ruling: resp.Model is the actual model id that answered, not the
	// provider name; resp.Usage is filled whenever the inference reported it,
	// regardless of whether the decision was accepted.
	resp.Model = responseModel(captured.model, trace, decided)
	resp.Usage = usage
	apicore.ReturnJSON(ctxWithUser, w, r, http.StatusOK, nil, resp)
}

// meter records what the call consumed: against the caller, and against the
// product's global ceiling, where the reservation made before the call is settled
// to the real figure (refunded or topped up) rather than added to. A failed write
// is logged; for a non-account principal it also opens the meter breaker, so a
// failing meter cannot turn into unmetered spending (see Decision).
func (h *Handler) meter(ctx context.Context, r *http.Request, principal *Principal, gate *spendGate, userID, product string, tokens, limit, globalLimit int64, now time.Time, perCaller bool) {
	attempted, failed := false, false
	write := func(err error, what string) {
		attempted = true
		if err != nil {
			logf(r, "aicloud: decision %s failed for product=%s: %v", what, product, err)
			failed = true
		}
	}
	if tokens > 0 && perCaller {
		// M2: only record usage when there is any — an abstained/never-called
		// chain has nothing to bill, and a zero-token write would just be noise
		// in the allowance ledger. (perCaller is false when the question meter
		// replaces the per-caller token allowance; the global ceiling below is still kept.)
		_, err := h.cfg.Usage.Consume(ctx, userID, product, tokens, limit, now)
		write(err, "usage record")
	}
	if globalLimit > 0 {
		if reserved := gate.reservedTokens(); reserved > 0 {
			// Settling writes the global document only when the real figure differs
			// from what was reserved, which keeps writes to that one document to one
			// per engine call plus one more when the estimate was off.
			if delta := tokens - reserved; delta != 0 {
				write(h.cfg.Usage.(aicloud.ReservingUsageStore).Settle(ctx, aicloud.GlobalAllowanceUserID, product, delta, now), "global settlement")
			}
		} else if tokens > 0 {
			_, err := h.cfg.Usage.Consume(ctx, aicloud.GlobalAllowanceUserID, product, tokens, globalLimit, now)
			write(err, "global usage record")
		}
	}
	if principal == nil || !attempted {
		return
	}
	if failed {
		h.breaker.failure(now, h.cfg.MeterFailureThreshold, h.cfg.MeterFailureWindow, h.cfg.MeterFailureCooldown)
		return
	}
	h.breaker.success()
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
