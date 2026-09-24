// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// decisionTimeout bounds the WHOLE decision.Chain.Decide call, across every
// provider in the chain — a safety net independent of each provider's own
// per-call timeout (the chain's own Timeout, wired to 3500ms for Jev, is
// only a per-provider bound; a chain with several providers could otherwise
// run well past what an interactive caller can wait for). A provider that
// ignores ctx cancellation can still exceed this, but every provider this
// package wires (llmdecider) is HTTP-based and honors ctx.
const decisionTimeout = 4 * time.Second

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

	// M2: decision gets its own per-user rate limit, independent of chat's
	// concurrent-stream slots — a Decide call is a single quick RPC, not a
	// held stream, so only the RateLimiter's RPM window applies in practice
	// (Acquire/release around one synchronous call never holds a concurrency
	// slot for long).
	if h.cfg.RateLimiter != nil {
		release, ok := h.cfg.RateLimiter.Acquire(userID, now)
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
	decideCtx = aicloud.WithDecisionEventSink(decideCtx, captured.observe)

	d, ok, trace := h.cfg.Decisions.Decide(decideCtx, req)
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
	model string
	usage *ai.Usage
}

func (c *capturedDecisionInference) observe(ev ai.Event) {
	if ev.Type == ai.EventStarted && ev.Model != "" {
		c.model = ev.Model
	}
	if ev.Usage != nil {
		c.usage = ev.Usage
	}
}

func (c *capturedDecisionInference) tokens() int64 {
	if c.usage == nil {
		return 0
	}
	return c.usage.InputTokens + c.usage.OutputTokens + c.usage.CacheReadTokens + c.usage.CacheWriteTokens
}
