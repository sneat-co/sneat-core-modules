// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/logus"
)

// The two hints a client may send on /v0/ai/*. A hint only selects among the accounts
// the PayerResolver has itself established the caller belongs to; a wrong one is
// ignored, never answered with an error that says whether it exists.
const (
	// HeaderProject names the cloud project the person is working in.
	HeaderProject = "X-AI-Project"
	// HeaderAccount names the account the person says should pay.
	HeaderAccount = "X-AI-Account"
)

// maxHintLen bounds a hint: it is an identifier, not free text. A longer one is ignored.
const maxHintLen = 128

// unitQuestions is the unit of a metered allowance.
const unitQuestions = "questions"

// limitVersion is the version of the refusal's limit object.
const limitVersion = 1

// retryAfterSeconds is what a call that lost its race with others is told to wait.
const retryAfterSeconds = "2"

// meterErrorResponse is the body of a refusal by the question meter. Error is what
// cloudproto.ErrorResponse carries, so a client that knows nothing of the meter reads
// the code and the sentence; Limit is what a newer client builds its own message from.
// Unknown fields are ignored on both sides of the protocol.
type meterErrorResponse struct {
	Error ai.Error   `json:"error"`
	Limit meterLimit `json:"limit"`
}

type meterLimit struct {
	V            int    `json:"v"`
	Reason       string `json:"reason"`
	Capped       bool   `json:"capped"`
	Unit         string `json:"unit"`
	Payer        string `json:"payer,omitempty"`
	AccountID    string `json:"accountId,omitempty"`
	AccountTitle string `json:"accountTitle,omitempty"`
	Plan         string `json:"plan,omitempty"`
	// Used, Limit and Left are the account's questions for the month, and ResetsAt is when
	// the refused limit starts again (the month's end, or the day's). They are present for a
	// refusal that is about a count (the month or the day), absent for one that is not (a
	// sign-in, a model, a size).
	Used        *int64     `json:"used,omitempty"`
	Limit       *int64     `json:"limit,omitempty"`
	Left        *int64     `json:"left,omitempty"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
	OwnKeyWorks bool       `json:"ownKeyWorks"`
	CanUpgrade  bool       `json:"canUpgrade"`
	UpgradeURL  string     `json:"upgradeUrl,omitempty"`
}

// refusalStatus is the HTTP status and cloudproto code of a refusal's reason.
func refusalStatus(reason string) (status int, code string) {
	switch reason {
	case aicloud.ReasonUnverified, aicloud.ReasonModelClass:
		return http.StatusForbidden, ai.ErrCodeInvalid
	case aicloud.ReasonTooLarge:
		return http.StatusRequestEntityTooLarge, ai.ErrCodeInvalid
	}
	return http.StatusTooManyRequests, ai.ErrCodeQuota
}

// reasonMisconfigured is not a refusal a client sees: it marks a meter that cannot admit
// because a number it needs was never set.
const reasonMisconfigured = "misconfigured"

// hintOf is a client's hint from a header, or "" if it is absent or not an identifier.
func hintOf(r *http.Request, name string) string {
	hint := strings.TrimSpace(r.Header.Get(name))
	if len(hint) > maxHintLen {
		return ""
	}
	return hint
}

// meterAt is the meter of a product and the mode it runs in at now. The mode is
// MeterOff for a product with no meter.
func (h *Handler) meterAt(product string, now time.Time) (*aicloud.Meter, aicloud.MeterMode) {
	m := h.cfg.Meters[product]
	return m, m.ModeAt(now)
}

// lastUserText is the text of the last user message: the question the person asked.
// The messages before it are context, and what follows it (a tool's results) is the
// model's own work on that question.
func lastUserText(messages []ai.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == ai.RoleUser {
			return messages[i].Text
		}
	}
	return ""
}

// questionCall is one model call to admit.
type questionCall struct {
	product, userID string
	kind            aicloud.CallKind
	// interactionID and text make the question key.
	interactionID, text string
	// model is the model the client named (chat only).
	model string
	// inputTokens is the estimated input of the call.
	inputTokens int64
	now         time.Time
}

// admittedQuestion is a call the meter admitted: what the handler needs to say what is
// left, and to give the question back if the call fails.
type admittedQuestion struct {
	m       *aicloud.Meter
	enforce bool
	call    questionCall
	payer   aicloud.Payer
	req     aicloud.AdmitRequest
	res     aicloud.AdmitResult
	// allowance is what is left, in questions, or nil if the count could not be read.
	allowance *ai.Allowance
	gaveBack  bool
}

// enforcing says the meter replaces the token allowance for this call. It is safe on a
// nil question (a call that is not metered).
func (q *admittedQuestion) enforcing() bool { return q != nil && q.enforce }

// withAllowance puts the questions left on the usage of the answer's last event.
func (q *admittedQuestion) withAllowance(usage *ai.Usage) *ai.Usage {
	if q.allowance == nil {
		return usage
	}
	out := ai.Usage{}
	if usage != nil {
		out = *usage
	}
	out.Allowance = q.allowance
	return &out
}

// giveBack takes the question back after its call failed with nothing to show for it. It
// is safe on a nil question and runs once. It does nothing for a call that did not count
// the question (only the call that counted it can give it back), and nothing when the
// client has gone: a question the person abandons is counted, or large calls could be
// started and dropped without ever being counted. The give-back itself survives the
// request's cancellation.
func (q *admittedQuestion) giveBack(ctx context.Context) {
	if q == nil || q.gaveBack || !q.res.Counted || ctx.Err() != nil {
		return
	}
	q.gaveBack = true
	err := q.m.Store.GiveBack(context.WithoutCancel(ctx), aicloud.GiveBackRequest{
		Product: q.call.product, UserID: q.call.userID, Key: q.req.Key,
		AccountID: q.req.AccountID, CountKey: q.req.CountKey, PeriodID: q.req.PeriodID, ResetsAt: q.req.ResetsAt,
		Generation: q.res.Generation, Now: q.call.now,
	})
	if err != nil {
		logus.Errorf(ctx, "aicloud: question give-back failed for product=%s user=%s: %v", q.call.product, q.call.userID, err)
	}
}

// admitQuestion runs the question meter for one model call. It returns the admitted
// question, or nil when the call is not metered (the product has no meter, the meter is
// off, or while observing the meter could not run). When it returns ok false it has
// answered the request: the call must not go on.
//
// Observing counts and refuses nothing: whatever the meter cannot do is logged, and the
// call is served as it would be with no meter.
func (h *Handler) admitQuestion(w http.ResponseWriter, r *http.Request, ctx context.Context, m *aicloud.Meter, mode aicloud.MeterMode, c questionCall) (q *admittedQuestion, ok bool) {
	if mode == aicloud.MeterOff {
		return nil, true
	}
	enforce := mode == aicloud.MeterEnforce
	payer, err := m.Resolver.ResolvePayer(ctx, aicloud.PayerRequest{
		UserID: c.userID, Product: c.product,
		ProjectHint: hintOf(r, HeaderProject), AccountHint: hintOf(r, HeaderAccount), Now: c.now,
	})
	if err != nil {
		logf(r, "aicloud: question meter could not tell who pays (product=%s user=%s): %v", c.product, c.userID, err)
		return nil, meterUnavailable(w, enforce)
	}

	if enforce {
		switch reason := preAdmission(m, payer, c); reason {
		case "":
		case reasonMisconfigured:
			logf(r, "aicloud: the question meter of product=%s has no output ceiling: nothing is admitted", c.product)
			writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
			return nil, false
		default:
			writeRefusal(w, m, payer, reason, false, nil, c.now)
			return nil, false
		}
	}

	chatCalls, decisionCalls, window := m.CallCaps()
	periodID := aicloud.PeriodID(c.now)
	countKey := accountCountKey(m, payer, periodID)
	if countKey == nil {
		logf(r, "aicloud: the question meter has nowhere to count (product=%s user=%s): the payer has no account or the host gave no count key", c.product, c.userID)
		return nil, meterUnavailable(w, enforce)
	}
	req := aicloud.AdmitRequest{
		Product: c.product, UserID: c.userID, Key: aicloud.QuestionKey(c.userID, c.product, c.interactionID, c.text), Kind: c.kind,
		AccountID: payer.AccountID, CountKey: countKey, PeriodID: periodID, ResetsAt: aicloud.PeriodResetsAt(c.now),
		Limit: payer.MonthlyLimit, DailyLimit: m.DailyQuestions, Weight: m.EffectiveWeight(),
		MaxChatCalls: chatCalls, MaxDecisionCalls: decisionCalls, Window: window,
		Enforce: enforce, Now: c.now,
	}
	res, err := m.Store.Admit(ctx, req)
	if err != nil {
		if enforce && errors.Is(err, aicloud.ErrContended) {
			w.Header().Set("Retry-After", retryAfterSeconds)
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeRateLimited, clientMessageForCode(ai.ErrCodeRateLimited))
			return nil, false
		}
		logf(r, "aicloud: question meter could not count (product=%s user=%s): %v", c.product, c.userID, err)
		return nil, meterUnavailable(w, enforce)
	}
	if enforce && !res.Admitted {
		writeRefusal(w, m, payer, res.Refusal, res.Capped, &res, c.now)
		return nil, false
	}

	q = &admittedQuestion{m: m, enforce: enforce, call: c, payer: payer, req: req, res: res}
	if res.UsedKnown {
		used := res.Used
		if res.Capped {
			used = max(used, payer.MonthlyLimit)
		}
		q.allowance = &ai.Allowance{Unit: unitQuestions, Used: used, Limit: payer.MonthlyLimit, ResetsAt: req.ResetsAt}
	}
	return q, true
}

// accountCountKey is where the payer's count for the period lives, or nil if it cannot be
// said: a payer with no account, or a host that gave no key. Nothing is counted then.
func accountCountKey(m *aicloud.Meter, payer aicloud.Payer, periodID string) *record.Key {
	if payer.AccountID == "" {
		return nil
	}
	return m.CountKey(payer.AccountID, periodID)
}

// meterUnavailable says what happens when the meter cannot run: enforcing, the call is
// refused with nothing counted (never served uncounted); observing, it is served as it
// would be with no meter. It reports whether the call may go on.
func meterUnavailable(w http.ResponseWriter, enforce bool) (ok bool) {
	if enforce {
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
	}
	return !enforce
}

// preAdmission is the checks that need no count, in the order they apply, and the reason
// of the first that fails. A limit of zero admits nothing.
func preAdmission(m *aicloud.Meter, payer aicloud.Payer, c questionCall) string {
	switch {
	case c.kind == aicloud.CallChat && m.MaxOutputTokens <= 0:
		return reasonMisconfigured
	case payer.Free && !payer.Trusted:
		return aicloud.ReasonUnverified
	case c.kind == aicloud.CallChat && !modelAllowed(payer, c.model):
		return aicloud.ReasonModelClass
	case m.MaxInputTokens <= 0, c.inputTokens > m.MaxInputTokens:
		return aicloud.ReasonTooLarge
	}
	return ""
}

// modelAllowed says the payer's plan includes the model a client named. No model, or
// "auto", is the product's default, which every plan includes.
func modelAllowed(payer aicloud.Payer, model string) bool {
	return model == "" || model == ai.ModelAuto || slices.Contains(payer.Models, model)
}

// writeRefusal answers a request the meter refused. counted is what the store said when it
// refused, and is nil for a refusal that is not about a count.
func writeRefusal(w http.ResponseWriter, m *aicloud.Meter, payer aicloud.Payer, reason string, capped bool, counted *aicloud.AdmitResult, now time.Time) {
	status, code := refusalStatus(reason)
	l := meterLimit{
		V: limitVersion, Reason: reason, Capped: capped, Unit: unitQuestions,
		Payer: payer.Kind, AccountID: payer.AccountID, AccountTitle: payer.AccountTitle, Plan: payer.Plan,
		OwnKeyWorks: true, CanUpgrade: payer.CanUpgrade,
	}
	if payer.CanUpgrade {
		l.UpgradeURL = m.UpgradeURL
	}
	ref := aicloud.Refusal{Reason: reason, Capped: capped, Payer: payer, UpgradeURL: l.UpgradeURL}
	if counted != nil {
		used, limit, resetsAt := counted.Used, payer.MonthlyLimit, aicloud.PeriodResetsAt(now)
		if reason == aicloud.ReasonDaily {
			resetsAt = aicloud.DayResetsAt(now) // the month's figures, and when the day's limit lifts
		}
		if capped {
			used = max(used, limit)
		}
		left := max(limit-used, 0)
		l.Used, l.Limit, l.Left, l.ResetsAt = &used, &limit, &left, &resetsAt
		ref.ResetsAt = resetsAt
	}
	message := defaultRefusalMessage(ref)
	if m.RefusalMessage != nil {
		message = m.RefusalMessage(ref)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(meterErrorResponse{Error: ai.Error{Code: code, Message: message}, Limit: l})
}

// defaultRefusalMessage is the sentence of a refusal when the host supplies none. It is
// plain and carries no number of the plan: a client that knows nothing of the meter shows
// it to the person, and a newer client builds its own from the limit object.
func defaultRefusalMessage(ref aicloud.Refusal) string {
	var b strings.Builder
	switch {
	case ref.Reason == aicloud.ReasonMonthly && ref.Capped:
		fmt.Fprintf(&b, "Your included AI is used up early for this period. It resets on %s (UTC).", ref.ResetsAt.UTC().Format("2 January"))
	case ref.Reason == aicloud.ReasonMonthly:
		fmt.Fprintf(&b, "Your included AI questions are used up. They reset on %s (UTC).", ref.ResetsAt.UTC().Format("2 January"))
	case ref.Reason == aicloud.ReasonDaily:
		fmt.Fprintf(&b, "That is a lot of questions for one day. Included AI continues on %s (UTC).", ref.ResetsAt.UTC().Format("2 January"))
	case ref.Reason == aicloud.ReasonUnverified:
		b.WriteString("Included AI needs a confirmed email address. Confirm yours, or sign in with an identity provider.")
	case ref.Reason == aicloud.ReasonModelClass:
		b.WriteString("This model is not included in your plan.")
	default:
		b.WriteString("This question sends more than included AI accepts. Narrow it down.")
	}
	b.WriteString(" Your own AI key works now.")
	if ref.Reason == aicloud.ReasonMonthly {
		switch {
		case ref.Payer.CanUpgrade && ref.UpgradeURL != "":
			fmt.Fprintf(&b, " To get more, see %s.", ref.UpgradeURL)
		case !ref.Payer.CanUpgrade:
			b.WriteString(" An administrator of the account can upgrade it.")
		}
	}
	return b.String()
}

// decisionFailed says a decision call ran into an error or a timeout and decided
// nothing, as against deciding or abstaining.
func decisionFailed(decided bool, trace decision.Trace) bool {
	if decided {
		return false
	}
	for _, a := range trace.Attempts {
		if a.Outcome == decision.AttemptError || a.Outcome == decision.AttemptTimeout {
			return true
		}
	}
	return false
}

// questionAllowance is the allowance of the caller's payer, in questions, for GET
// /v0/ai/usage. ok is false when it could not be established, and the request has been
// answered.
func (h *Handler) questionAllowance(w http.ResponseWriter, r *http.Request, ctx context.Context, m *aicloud.Meter, product, userID string, now time.Time) (allowance *ai.Allowance, ok bool) {
	payer, err := m.Resolver.ResolvePayer(ctx, aicloud.PayerRequest{
		UserID: userID, Product: product,
		ProjectHint: hintOf(r, HeaderProject), AccountHint: hintOf(r, HeaderAccount), Now: now,
	})
	if err != nil {
		logf(r, "aicloud: usage could not tell who pays (product=%s user=%s): %v", product, userID, err)
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
		return nil, false
	}
	countKey := accountCountKey(m, payer, aicloud.PeriodID(now))
	if countKey == nil {
		logf(r, "aicloud: usage has nowhere to count (product=%s user=%s): the payer has no account or the host gave no count key", product, userID)
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
		return nil, false
	}
	count, err := m.Store.Count(ctx, countKey)
	if err != nil {
		logf(r, "aicloud: usage count read failed for product=%s user=%s: %v", product, userID, err)
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
		return nil, false
	}
	used := count.Used
	if count.Capped {
		used = max(used, payer.MonthlyLimit)
	}
	return &ai.Allowance{Unit: unitQuestions, Used: used, Limit: payer.MonthlyLimit, ResetsAt: aicloud.PeriodResetsAt(now)}, true
}
