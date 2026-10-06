// Copyright 2026 Sneat.app

package api4aicloud

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
)

var usageVerify = verify.NoContentAuthRequired

// Usage serves GET /v0/ai/usage: the caller's current allowance for a
// product, with no side effects.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request) {
	ctxWithUser, err := apicore.VerifyRequestAndCreateUserContext(w, r, usageVerify)
	if err != nil {
		return // response already written
	}

	product := r.Header.Get(cloudproto.HeaderProduct)
	if product == "" {
		product = r.URL.Query().Get("product")
	}
	if !h.allowedProduct(product) {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "unknown or missing product")
		return
	}

	userID := ctxWithUser.User().GetUserID()
	now := h.cfg.Now()
	limit := h.cfg.Limits.DailyTokensFor(product)

	resp := cloudproto.UsageResponse{Product: product}
	if meter, mode := h.meterAt(product, now); mode == aicloud.MeterEnforce {
		// The allowance is in questions, against the account that pays.
		allowance, ok := h.questionAllowance(w, r, ctxWithUser, meter, product, userID, now)
		if !ok {
			return // the failure is answered
		}
		resp.Allowance = allowance
	} else if h.cfg.Usage != nil {
		allowance, aerr := h.cfg.Usage.Allowance(ctxWithUser, userID, product, limit, now)
		if aerr != nil {
			// m2 ruling: an allowance read failure fails CLOSED, in the same
			// cloudproto.ErrorResponse shape every other endpoint uses (m3).
			logf(r, "aicloud: usage allowance read failed for product=%s user=%s: %v", product, userID, aerr)
			writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
			return
		}
		resp.Allowance = &allowance
	}
	apicore.ReturnJSON(ctxWithUser, w, r, http.StatusOK, nil, resp)
}
