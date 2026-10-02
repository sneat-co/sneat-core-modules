// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"errors"
	"net/http"
	"regexp"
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
	// keeps it apart from account IDs ("demo-session-<id>"). Letters, digits, '-'
	// and '_' only, at most 128 characters, and never "_all" in any case: that is
	// the reserved global allowance document.
	ID string
	// Product is the one product the principal may call. Required; letters,
	// digits and '-' only. It has no '_' because an allowance document is named
	// "<product>_<user>_<day>": with no '_' in the product, the first '_' splits
	// product from user, so a principal's ID cannot collide with another
	// product's document (account IDs keep their existing document names).
	Product string
	// Admit, when set, is called once per request, after the request is validated
	// and the product's ceiling has admitted it, and before an engine runs (so not
	// for a cache hit), with the client's interaction ID and a digest of the
	// question. A host that charges per interaction (a demo session's question
	// budget) does it here. The interaction ID is supplied by the client: a
	// client can reuse one ID for any number of different questions, so an
	// authoriser that treats a repeated ID as free must not let one ID stand for
	// unlimited distinct questions. question is a hex SHA-256 of the product, the
	// normalised question text and the taxonomy (the same question gives the same
	// value for every caller), so the authoriser can charge per distinct question
	// as well. Return an error wrapping ErrPrincipalLimit to refuse with 429
	// quota, any other error to refuse with 503; a refusal also releases the
	// ceiling reservation. Unset is a no-op.
	Admit func(ctx context.Context, interactionID, question string) error
}

// ErrPrincipalLimit is what Principal.Admit returns (or wraps) when the principal
// has used up what it may ask: the request is refused with 429 quota.
var ErrPrincipalLimit = errors.New("principal limit reached")

// maxPrincipalFieldLen bounds a principal's ID and product.
const maxPrincipalFieldLen = 128

var (
	principalIDPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	principalProductPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

func (p Principal) validate() error {
	switch {
	case p.ID == "" || len(p.ID) > maxPrincipalFieldLen || !principalIDPattern.MatchString(p.ID):
		return errors.New("principal id must be 1-128 letters, digits, '-' or '_'")
	case strings.EqualFold(p.ID, aicloud.GlobalAllowanceUserID):
		return errors.New("principal id is the reserved global allowance id")
	case p.Product == "" || len(p.Product) > maxPrincipalFieldLen || !principalProductPattern.MatchString(p.Product):
		return errors.New("principal product must be 1-128 letters, digits or '-'")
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
//
// With a resolver configured, the origin and content-length checks run BEFORE it,
// so a request that fails them never reaches the host's authenticator.
func (h *Handler) decisionCaller(w http.ResponseWriter, r *http.Request) (ctx facade.ContextWithUser, principal *Principal, ok bool) {
	if h.cfg.DecisionPrincipal != nil {
		if !httpserver.AccessControlAllowOrigin(w, r) {
			return nil, nil, false // 403 already written
		}
		if lo, hi := decisionVerify.MinimumContentLength(), decisionVerify.MaximumContentLength(); (lo > 0 && r.ContentLength < lo) || (hi >= 0 && r.ContentLength > hi) {
			writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "the request is invalid")
			return nil, nil, false
		}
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
// does for a Firebase token once the request checks have passed: a user context.
// facade.NewContextWithUserID builds that context from an ID alone, which is what
// lets a non-Firebase principal use the same facade API as an account.
func (h *Handler) principalContext(w http.ResponseWriter, r *http.Request, p Principal, resolveErr error) (facade.ContextWithUser, *Principal, bool) {
	if resolveErr != nil {
		writeErrorResponse(w, http.StatusUnauthorized, ai.ErrCodeAuth, authFailedMessage)
		return nil, nil, false
	}
	if err := p.validate(); err != nil {
		logf(r, "aicloud: decision principal resolver returned an unusable principal: %v", err)
		writeErrorResponse(w, http.StatusUnauthorized, ai.ErrCodeAuth, authFailedMessage)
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
