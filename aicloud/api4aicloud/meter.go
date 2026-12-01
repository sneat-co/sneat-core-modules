// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/google/uuid"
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

// hintPattern is what a hint may look like: an identifier, as a principal's ID is. Anything
// else, a longer one included, is ignored.
var hintPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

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
	Payer        string `json:"payer"`
	AccountID    string `json:"accountId"`
	AccountTitle string `json:"accountTitle"`
	Plan         string `json:"plan"`
	// The monthly figures are present for every refusal. ResetsAt is present only
	// where a calendar reset ends the refusal.
	Used        *int64     `json:"used"`
	Limit       *int64     `json:"limit"`
	Left        *int64     `json:"left"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
	OwnKeyWorks bool       `json:"ownKeyWorks"`
	CanUpgrade  bool       `json:"canUpgrade"`
	UpgradeURL  string     `json:"upgradeUrl"`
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
	if !hintPattern.MatchString(hint) {
		return ""
	}
	return hint
}

// requestChars is the size, in characters, of everything a value carries: every string,
// every byte slice (a raw JSON field) and every map key and value, however deep. A request
// is measured with it before it is forwarded, so a field no one thought of still counts:
// the figure the input ceiling is held to cannot miss a field the model is sent, now or
// when the request type gains one.
func requestChars(v reflect.Value) int {
	switch v.Kind() {
	case reflect.String:
		return v.Len()
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return v.Len()
		}
		n := 0
		for i := range v.Len() {
			n += requestChars(v.Index(i))
		}
		return n
	case reflect.Map:
		n := 0
		for it := v.MapRange(); it.Next(); {
			n += requestChars(it.Key()) + requestChars(it.Value())
		}
		return n
	case reflect.Struct:
		n := 0
		for i := range v.NumField() {
			n += requestChars(v.Field(i))
		}
		return n
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return 0
		}
		return requestChars(v.Elem())
	}
	return 0
}

// meterInputTokens is the estimated input of a chat call for the input ceiling: all the
// characters of the request as it is forwarded, over the estimate's characters per token.
// It is deliberately not estimatedInputChars, which leaves out fields the model is sent
// (a response schema, the names of the context, the IDs of tool calls); that estimate
// serves the token allowance and stays as it is.
func meterInputTokens(req ai.ChatRequest) int64 {
	return int64(requestChars(reflect.ValueOf(req)) / estimatedCharsPerToken)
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
	// model is the model the client named (chat only); a decision call names none.
	model string
	// A guarded chat's server-owned identity and exact prepared wire fingerprint.
	callID   string
	prepared *aicloud.PreparedCallRef
	// inputTokens is the estimated input of the call, by the meter's own figure.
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
	if q == nil || q.req.RequireMoney || q.gaveBack || !q.res.Counted || ctx.Err() != nil {
		return
	}
	q.gaveBack = true
	err := q.m.Store.GiveBack(context.WithoutCancel(ctx), aicloud.GiveBackRequest{
		CallID:  q.res.CallID,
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
// Observing counts without applying question limits. A product with RequireMoney
// still refuses if the hard money reservation cannot be proved. An authority-required store also refuses without current permission, even
// while observing. Other observed products retain their bounded, best-effort meter behavior.
func (h *Handler) admitQuestion(w http.ResponseWriter, r *http.Request, ctx context.Context, m *aicloud.Meter, mode aicloud.MeterMode, c questionCall) (q *admittedQuestion, ok bool) {
	if m != nil && m.RequireAuthority && !aicloud.RequiresAdmissionAuthority(m.Store) {
		return nil, meterUnavailable(w, true)
	}
	if mode == aicloud.MeterOff {
		if m != nil && (m.RequireMoney || m.RequireAuthority || aicloud.RequiresAdmissionAuthority(m.Store)) {
			return nil, meterUnavailable(w, true)
		}
		return nil, true
	}
	enforce := mode == aicloud.MeterEnforce
	moneyRequired := m.RequireMoney
	authorityRequired := aicloud.RequiresAdmissionAuthority(m.Store)
	strict := enforce || moneyRequired || authorityRequired
	if !strict {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.ObserveTimeoutOrDefault())
		defer cancel()
	}
	payer, err := m.Resolver.ResolvePayer(ctx, aicloud.PayerRequest{
		UserID: c.userID, Product: c.product,
		ProjectHint: hintOf(r, HeaderProject), AccountHint: hintOf(r, HeaderAccount), Now: c.now,
	})
	if err != nil {
		logf(r, "aicloud: question meter could not tell who pays (product=%s user=%s): %v", c.product, c.userID, err)
		return nil, meterUnavailable(w, strict)
	}
	chatCalls, decisionCalls, window := m.CallCaps()
	questionKey := aicloud.QuestionKey(c.userID, c.product, c.interactionID, c.text)
	if strict {
		changed, err := m.Store.ContextChanged(ctx, aicloud.AdmitRequest{
			Product: c.product, UserID: c.userID, Key: questionKey, Kind: c.kind,
			AccountID: payer.AccountID, MaxChatCalls: chatCalls, MaxDecisionCalls: decisionCalls,
			Window: window, Now: c.now,
		})
		if err != nil {
			logf(r, "aicloud: question meter could not check the live payer (product=%s user=%s): %v", c.product, c.userID, err)
			return nil, meterUnavailable(w, true)
		}
		if changed {
			writeQuestionContextChanged(w)
			return nil, false
		}
	}

	// The model the call runs on, and what a question on it counts for. A model that is not
	// in the table, or that the plan does not include, is never counted at some default
	// weight: enforcing refuses it, observing serves it uncounted.
	weighted, modelUsable := pricedModel(m, payer, c.model)
	if c.prepared != nil && (c.model != c.prepared.ModelID || m.ModelFor(c.model) != c.model) {
		return nil, meterUnavailable(w, true)
	}
	if strict {
		switch reason := preAdmission(m, payer, c, modelUsable); reason {
		case "":
		case reasonMisconfigured:
			logf(r, "aicloud: the question meter of product=%s has no output ceiling: nothing is admitted", c.product)
			writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
			return nil, false
		default:
			figures, err := refusalFigures(ctx, m, payer, c)
			if err != nil {
				logf(r, "aicloud: question meter could not read refusal figures (product=%s user=%s): %v", c.product, c.userID, err)
				return nil, meterUnavailable(w, true)
			}
			writeRefusal(w, m, payer, reason, figures.Capped, &figures, c.now)
			return nil, false
		}
	} else if !modelUsable {
		logf(r, "aicloud: an observed question is not counted: its model is not in the meter's table or not in the plan (product=%s user=%s)", c.product, c.userID)
		return nil, true
	}

	// A free person's numbers are read now, after the checks that need no count, and never
	// for a paying account. Observing refuses nothing, so it has no use for them.
	var free *aicloud.FreeAllowances
	if payer.Free && enforce {
		allowances, err := m.FreeAllowances.FreeAllowances(ctx, c.product)
		if err != nil {
			logf(r, "aicloud: the free allowances could not be read (product=%s user=%s): %v", c.product, c.userID, err)
			return nil, meterUnavailable(w, strict)
		}
		free = &allowances
	}

	periodID := aicloud.PeriodID(c.now)
	countKey := accountCountKey(m, payer, periodID, enforce)
	if countKey == nil {
		logf(r, "aicloud: the question meter has nowhere to count (product=%s user=%s): the payer has no account or the host gave no count key", c.product, c.userID)
		return nil, meterUnavailable(w, strict)
	}
	if authorityRequired && c.callID == "" {
		c.callID = uuid.NewString()
	}
	req := aicloud.AdmitRequest{
		AuthorityScopeID: payer.AuthorityScopeID, Product: c.product, UserID: c.userID, Key: questionKey, Kind: c.kind,
		CallID: c.callID, Prepared: c.prepared,
		AccountID: payer.AccountID, CountKey: countKey, PeriodID: periodID, ResetsAt: aicloud.PeriodResetsAt(c.now),
		Limit: payer.MonthlyLimit, Free: free, DailyLimit: m.DailyQuestions, Weight: weighted.Weight,
		MaxChatCalls: chatCalls, MaxDecisionCalls: decisionCalls, Window: window,
		Enforce: enforce, Now: c.now,
	}
	if moneyRequired {
		if c.kind != aicloud.CallChat || c.prepared == nil || c.callID == "" {
			return nil, meterUnavailable(w, true)
		}
		expected := *c.prepared
		req.Prepared = &expected
		if req.Free != nil {
			allowances := *req.Free
			req.Free = &allowances
		}
		guardCopy := expected
		input := aicloud.MoneyGuardInput{
			Product: c.product, UserID: c.userID, AccountID: payer.AccountID,
			PeriodID: periodID, ModelID: m.ModelFor(c.model), Kind: c.kind, Now: c.now,
			CallID: c.callID, Prepared: &guardCopy,
		}
		if payer.Free {
			if m.FreeMoneyGuard == nil {
				return nil, meterUnavailable(w, true)
			}
			freeMoney, err := m.FreeMoneyGuard.PrepareFreeAdmission(ctx, input)
			if err != nil || freeMoney == nil || !freeMoney.Proven || freeMoney.SettingsKey == nil ||
				freeMoney.PersonCounterKey == nil || freeMoney.GlobalCounterKey == nil {
				logf(r, "aicloud: required free money bound is unavailable (product=%s user=%s): %v", c.product, c.userID, err)
				return nil, meterUnavailable(w, true)
			}
			if freeMoney.ModelID != expected.ModelID || freeMoney.Prepared != expected {
				return nil, meterUnavailable(w, true)
			}
			freeCopy := *freeMoney
			freeCopy.SettingsKey, err = cloneGuardKey(freeMoney.SettingsKey)
			if err != nil {
				return nil, meterUnavailable(w, true)
			}
			freeCopy.PersonCounterKey, err = cloneGuardKey(freeMoney.PersonCounterKey)
			if err != nil {
				return nil, meterUnavailable(w, true)
			}
			freeCopy.GlobalCounterKey, err = cloneGuardKey(freeMoney.GlobalCounterKey)
			if err != nil {
				return nil, meterUnavailable(w, true)
			}
			req.RequireMoney, req.FreeMoney = true, &freeCopy
			req.MoneyCounterKeys = []*record.Key{freeCopy.PersonCounterKey, freeCopy.GlobalCounterKey}
		} else {
			if m.MoneyGuard == nil {
				return nil, meterUnavailable(w, true)
			}
			paid, err := m.MoneyGuard.PrepareAdmission(ctx, input)
			if err != nil || paid == nil || !paid.Proven || paid.CounterKey == nil {
				logf(r, "aicloud: required money basis or bound is unavailable (product=%s user=%s): %v", c.product, c.userID, err)
				return nil, meterUnavailable(w, true)
			}
			if paid.ModelID != expected.ModelID || paid.Prepared != expected {
				return nil, meterUnavailable(w, true)
			}
			paidCopy := *paid
			paidCopy.FenceKey, err = cloneGuardKey(paid.FenceKey)
			if err != nil {
				return nil, meterUnavailable(w, true)
			}
			paidCopy.CounterKey, err = cloneGuardKey(paid.CounterKey)
			if err != nil {
				return nil, meterUnavailable(w, true)
			}
			req.RequireMoney, req.PaidMoney = true, &paidCopy
			req.MoneyCounterKeys = []*record.Key{paidCopy.CounterKey}
		}
	}
	res, err := m.Store.Admit(ctx, req)
	if err != nil {
		if strict && errors.Is(err, aicloud.ErrContended) {
			w.Header().Set("Retry-After", retryAfterSeconds)
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeRateLimited, clientMessageForCode(ai.ErrCodeRateLimited))
			return nil, false
		}
		logf(r, "aicloud: question meter could not count (product=%s user=%s): %v", c.product, c.userID, err)
		return nil, meterUnavailable(w, strict || errors.Is(err, aicloud.ErrAdmissionAuthority))
	}
	// A committed admission is a single-use invocation lease. A retry with the
	// same call ID must not issue a second model request even though its counter
	// reservation remains valid.
	if res.Replayed {
		writeErrorResponse(w, http.StatusConflict, ai.ErrCodeInvalid, "This AI call has already been admitted.")
		return nil, false
	}
	if moneyRequired && res.Admitted && !res.MoneyReserved {
		return nil, meterUnavailable(w, true)
	}
	if strict && !res.Admitted {
		if res.Refusal == "" {
			return nil, meterUnavailable(w, true)
		}
		if res.Refusal == aicloud.ReasonQuestionContextChanged {
			writeQuestionContextChanged(w)
			return nil, false
		}
		writeRefusal(w, m, payer, res.Refusal, res.Capped, &res, c.now)
		return nil, false
	}
	q = &admittedQuestion{m: m, enforce: enforce, call: c, payer: payer, req: req, res: res}
	if res.UsedKnown {
		used := res.Used
		if res.Capped {
			used = max(used, res.Limit)
		}
		q.allowance = &ai.Allowance{Unit: unitQuestions, Used: used, Limit: res.Limit, ResetsAt: req.ResetsAt}
	}
	return q, true
}

func writeQuestionContextChanged(w http.ResponseWriter) {
	writeErrorResponse(w, http.StatusConflict, aicloud.ReasonQuestionContextChanged,
		"This question is tied to a different paying account or product. Start a new question with a fresh UUID for this account, or use your own AI key. If your client sends no UUID, send a genuinely new message or wait for this question's bounded generation to end.")
}

// refusalFigures reads the monthly allowance before a refusal whose reason did not
// need the count. The contract still gives the person the current weighted figures.
func refusalFigures(ctx context.Context, m *aicloud.Meter, payer aicloud.Payer, c questionCall) (aicloud.AdmitResult, error) {
	period := aicloud.PeriodID(c.now)
	key := accountCountKey(m, payer, period, true)
	if key == nil {
		return aicloud.AdmitResult{}, errors.New("the payer has no count key")
	}
	limit := payer.MonthlyLimit
	if payer.Free {
		allowances, err := m.FreeAllowances.FreeAllowances(ctx, c.product)
		if err != nil {
			return aicloud.AdmitResult{}, err
		}
		first, err := m.Store.FirstPeriod(ctx, c.product, c.userID)
		if err != nil {
			return aicloud.AdmitResult{}, err
		}
		limit = allowances.LimitFor(first, period)
	}
	count, err := m.Store.Count(ctx, key)
	if err != nil {
		return aicloud.AdmitResult{}, err
	}
	return aicloud.AdmitResult{UsedKnown: true, Used: count.Used, Limit: limit, Capped: count.Capped}, nil
}

// accountCountKey is where the payer's count for the period lives, or nil if it cannot be
// said: a payer with no account, or a host that gave no key. Nothing is counted then. A
// question that is only observed is counted at the meter's ObserveCountKey when it has one.
func accountCountKey(m *aicloud.Meter, payer aicloud.Payer, periodID string, enforce bool) *record.Key {
	if payer.AccountID == "" {
		return nil
	}
	if !enforce && m.ObserveCountKey != nil {
		return m.ObserveCountKey(payer.AccountID, periodID)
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

// pricedModel is the model a call runs on, with its row of the table, and whether the
// call may run on it at all: the table knows it with a weight, and the plan includes it.
// A request that names no model (or "auto") runs on the product's default. The
// resolved model must be in the payer's plan, whether the client named it or not.
func pricedModel(m *aicloud.Meter, payer aicloud.Payer, named string) (w aicloud.ModelWeight, usable bool) {
	model := m.ModelFor(named)
	w, known := m.WeightOf(model)
	if !known {
		return w, false
	}
	return w, payer.IncludesModel(model, w)
}

// preAdmission is the checks that need no count, in the order they apply, and the reason
// of the first that fails. A limit of zero admits nothing.
func preAdmission(m *aicloud.Meter, payer aicloud.Payer, c questionCall, modelUsable bool) string {
	switch {
	case m.MaxOutputTokens <= 0:
		return reasonMisconfigured
	case payer.Free && !payer.Trusted:
		return aicloud.ReasonUnverified
	case !modelUsable:
		return aicloud.ReasonModelClass
	case m.MaxInputTokens <= 0, c.inputTokens > m.MaxInputTokens:
		return aicloud.ReasonTooLarge
	}
	return ""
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
	l.UpgradeURL = m.UpgradeURL
	ref := aicloud.Refusal{Reason: reason, Capped: capped, Payer: payer, UpgradeURL: l.UpgradeURL}
	if counted != nil {
		used, limit, resetsAt := counted.Used, counted.Limit, aicloud.PeriodResetsAt(now)
		if reason == aicloud.ReasonDaily {
			resetsAt = aicloud.DayResetsAt(now) // the month's figures, and when the day's limit lifts
		}
		if capped {
			used = max(used, limit)
		}
		left := max(limit-used, 0)
		l.Used, l.Limit, l.Left = &used, &limit, &left
		if reason == aicloud.ReasonMonthly || reason == aicloud.ReasonDaily {
			l.ResetsAt = &resetsAt
			ref.ResetsAt = resetsAt
		}
	}
	message := defaultRefusalMessage(ref)
	if m.RefusalMessage != nil {
		message = m.RefusalMessage(ref)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalEncode(jsontext.NewEncoder(w), meterErrorResponse{Error: ai.Error{Code: code, Message: message}, Limit: l}, jsonv1.DefaultOptionsV1())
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
// answered. A free person's limit is the number of their first month or of a later one,
// as for admission, so the figure is the one a question would be held to now.
func (h *Handler) questionAllowance(w http.ResponseWriter, r *http.Request, ctx context.Context, m *aicloud.Meter, product, userID string, now time.Time) (allowance *ai.Allowance, ok bool) {
	fail := func(format string, args ...any) (*ai.Allowance, bool) {
		logf(r, format, args...)
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
		return nil, false
	}
	payer, err := m.Resolver.ResolvePayer(ctx, aicloud.PayerRequest{
		UserID: userID, Product: product,
		ProjectHint: hintOf(r, HeaderProject), AccountHint: hintOf(r, HeaderAccount), Now: now,
	})
	if err != nil {
		return fail("aicloud: usage could not tell who pays (product=%s user=%s): %v", product, userID, err)
	}
	period := aicloud.PeriodID(now)
	countKey := accountCountKey(m, payer, period, true)
	if countKey == nil {
		return fail("aicloud: usage has nowhere to count (product=%s user=%s): the payer has no account or the host gave no count key", product, userID)
	}
	limit := payer.MonthlyLimit
	if payer.Free {
		allowances, err := m.FreeAllowances.FreeAllowances(ctx, product)
		if err != nil {
			return fail("aicloud: usage could not read the free allowances (product=%s user=%s): %v", product, userID, err)
		}
		first, err := m.Store.FirstPeriod(ctx, product, userID)
		if err != nil {
			return fail("aicloud: usage could not read the first month of product=%s user=%s: %v", product, userID, err)
		}
		limit = allowances.LimitFor(first, period)
	}
	count, err := m.Store.Count(ctx, countKey)
	if err != nil {
		return fail("aicloud: usage count read failed for product=%s user=%s: %v", product, userID, err)
	}
	used := count.Used
	if count.Capped {
		used = max(used, limit)
	}
	return &ai.Allowance{Unit: unitQuestions, Used: used, Limit: limit, ResetsAt: aicloud.PeriodResetsAt(now)}, true
}
