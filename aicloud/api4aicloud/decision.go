// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// decisionTimeout bounds the WHOLE decision.Chain.Decide call, across every
// provider in the chain — a safety net independent of each provider's own
// per-call timeout (decision.Chain's default is 1500ms per provider; a chain
// with several providers could otherwise run well past what an interactive
// caller can wait for). A provider that ignores ctx cancellation can still
// exceed this, but every provider this package wires (llmdecider) is HTTP-
// based and honors ctx.
const decisionTimeout = 4 * time.Second

// Decision serves POST /v0/ai/decision: authenticated, allowance-checked,
// runs the injected decision.Chain and returns a DecisionResponse. A model
// failure or a chain-wide abstention is Decided:false with the error logged
// — never an HTTP 500 — because decisions are optional for clients (see
// package doc).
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

	if h.cfg.Usage != nil {
		allowance, aerr := h.cfg.Usage.Allowance(ctxWithUser, userID, product, limit, now)
		if aerr != nil {
			logf(r, "aicloud: decision allowance read failed for product=%s user=%s: %v", product, userID, aerr)
		} else if limit > 0 && allowance.Used >= limit {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, "daily AI allowance exhausted")
			return
		}
	}
	if req.Now.IsZero() {
		req.Now = now
	}

	decideCtx, cancel := context.WithTimeout(ctxWithUser, decisionTimeout)
	defer cancel()
	d, ok, trace := h.cfg.Decisions.Decide(decideCtx, req)
	for _, a := range trace.Attempts {
		if a.Outcome == "error" || a.Outcome == "timeout" {
			logf(r, "aicloud: decision provider %s %s: %s", a.Provider, a.Outcome, a.Detail)
		}
	}
	if !ok && decideCtx.Err() != nil {
		logf(r, "aicloud: decision chain exceeded its %s server-side timeout for product=%s user=%s", decisionTimeout, product, userID)
	}

	// The decision.Provider contract does not report token usage, so there is
	// nothing to attribute to Usage yet; still record the call so per-user
	// request counts stay accurate for future rate/allowance tuning.
	if h.cfg.Usage != nil {
		if _, cerr := h.cfg.Usage.Consume(ctxWithUser, userID, product, 0, limit, now); cerr != nil {
			logf(r, "aicloud: decision usage record failed for product=%s user=%s: %v", product, userID, cerr)
		}
	}

	resp := cloudproto.DecisionResponse{Decided: ok}
	if ok {
		resp.Decision = d
		resp.Model = trace.DecidedBy
	}
	apicore.ReturnJSON(ctxWithUser, w, r, http.StatusOK, nil, resp)
}
