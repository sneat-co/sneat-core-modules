// Copyright 2026 Sneat.app

package api4aicloud

import (
	"errors"
	"net/http"
	"strings"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/httpserver"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
)

// authFailedMessage is the fixed, content-free text of a refused principal.
const authFailedMessage = "authentication failed"

// Principal is a caller of POST /v0/ai/decision that is not an account: an
// anonymous demo visitor, for example. It is built by a PrincipalResolver, which
// is the host's own authenticator; this package never sees the credential.
//
// A principal is pinned to one product: it may call the endpoint for that
// product and no other, and it never reaches /v0/ai/chat, /v0/ai/usage or
// /v0/ai/interactions, which stay Firebase-only.
type Principal struct {
	// ID is the caller's stable identity. It keys the per-caller allowance, the
	// rate limiter and telemetry's user_id, so a resolver gives it a prefix that
	// keeps it apart from account IDs ("demo-session:<id>"). It must not be empty,
	// and it must not be aicloud.GlobalAllowanceUserID.
	ID string
	// Product is the one product the principal may call. Required.
	Product string
}

func (p Principal) validate() error {
	switch {
	case strings.TrimSpace(p.ID) == "":
		return errors.New("principal has no id")
	case strings.TrimSpace(p.Product) == "":
		return errors.New("principal has no product")
	}
	return nil
}

// PrincipalResolver recognises a non-account caller of POST /v0/ai/decision from
// the request's own credentials (a header or cookie the host defined). It runs
// before the Firebase path:
//
//   - (principal, true, nil): the request carries this resolver's credentials
//     and they are valid; the Firebase path is not tried.
//   - (_, false, nil): the request carries none of this resolver's credentials;
//     the Firebase path runs exactly as it does without a resolver.
//   - (_, _, err): the credentials are this resolver's but are not valid (or
//     cannot be checked); the request is refused with 401 and the Firebase path
//     is not tried. The error text is not logged or returned: a resolver logs
//     what it needs itself and keeps credentials out of the error.
type PrincipalResolver interface {
	Principal(r *http.Request) (principal Principal, found bool, err error)
}

// PrincipalResolverFunc adapts a function to a PrincipalResolver.
type PrincipalResolverFunc func(r *http.Request) (Principal, bool, error)

// Principal implements PrincipalResolver.
func (f PrincipalResolverFunc) Principal(r *http.Request) (Principal, bool, error) { return f(r) }

// decisionCaller identifies the caller of the decision endpoint: a principal
// from Config.DecisionPrincipal when the request carries its credentials,
// otherwise the Firebase account path, unchanged. principal is nil for an
// account. ok is false when a response has already been written.
func (h *Handler) decisionCaller(w http.ResponseWriter, r *http.Request) (ctx facade.ContextWithUser, principal *Principal, ok bool) {
	if h.cfg.DecisionPrincipal != nil {
		p, found, err := h.cfg.DecisionPrincipal.Principal(r)
		if found || err != nil {
			return h.principalContext(w, r, p, err)
		}
	}
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, decisionVerify)
	if err != nil {
		return nil, nil, false // response already written
	}
	return ctx, nil, true
}

// principalContext does for a principal what apicore.VerifyRequestAndCreateUserContext
// does for a Firebase token: the origin and length checks, then a user context.
// facade.NewContextWithUserID builds that context from an ID alone, which is what
// lets a non-Firebase principal use the same facade API as an account.
func (h *Handler) principalContext(w http.ResponseWriter, r *http.Request, p Principal, resolveErr error) (facade.ContextWithUser, *Principal, bool) {
	if !httpserver.AccessControlAllowOrigin(w, r) {
		return nil, nil, false // 403 already written
	}
	if resolveErr != nil {
		writeErrorResponse(w, http.StatusUnauthorized, ai.ErrCodeAuth, authFailedMessage)
		return nil, nil, false
	}
	if err := p.validate(); err != nil {
		logf(r, "aicloud: decision principal resolver returned an unusable principal: %v", err)
		writeErrorResponse(w, http.StatusUnauthorized, ai.ErrCodeAuth, authFailedMessage)
		return nil, nil, false
	}
	if lo, hi := decisionVerify.MinimumContentLength(), decisionVerify.MaximumContentLength(); (lo > 0 && r.ContentLength < lo) || (hi >= 0 && r.ContentLength > hi) {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "the request is invalid")
		return nil, nil, false
	}
	return facade.NewContextWithUserID(r.Context(), p.ID), &p, true
}

// decisionChain picks the chain for a caller. An account gets the product's
// entry in Config.ProductDecisions, else Config.Decisions. A principal gets only
// an entry in Config.NonAccountDecisions for its product: it never falls back to
// the account chain, so a backup engine configured for accounts (the paid LLM
// decider) can never serve anonymous traffic by omission.
func (h *Handler) decisionChain(product string, principal *Principal) (chain decision.Chain, ok bool) {
	if principal != nil {
		chain, ok = h.cfg.NonAccountDecisions[product]
		return chain, ok
	}
	if chain, ok = h.cfg.ProductDecisions[product]; ok {
		return chain, true
	}
	return h.cfg.Decisions, true
}

// isReservedCaller reports a caller ID that would collide with the global
// allowance document.
func isReservedCaller(userID string) bool { return userID == aicloud.GlobalAllowanceUserID }
