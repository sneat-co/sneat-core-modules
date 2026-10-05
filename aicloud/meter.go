// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/google/uuid"
)

// MeterMode says how a product's question meter runs.
type MeterMode string

const (
	// MeterOff: the product keeps the daily token allowance and nothing about
	// questions is recorded. A product with no meter is in this mode.
	MeterOff MeterMode = "off"
	// MeterObserve: the daily token allowance is applied exactly as in MeterOff, and
	// questions are counted and recorded as well, refusing nothing. A client sees
	// exactly what it sees in MeterOff.
	MeterObserve MeterMode = "observe"
	// MeterEnforce: the question meter replaces the daily token allowance for the
	// product. Requests are admitted against the paying account's monthly questions.
	MeterEnforce MeterMode = "enforce"
)

// ParseMeterMode reads a configured mode. An unset value is MeterOff; any value
// that is not a mode is MeterOff too, with ok false so that the caller can say so.
func ParseMeterMode(s string) (mode MeterMode, ok bool) {
	switch m := MeterMode(strings.ToLower(strings.TrimSpace(s))); m {
	case "":
		return MeterOff, true
	case MeterOff, MeterObserve, MeterEnforce:
		return m, true
	}
	return MeterOff, false
}

// What one question may cost before it counts as another. These bound how many
// model calls one question key can stand for; the client chooses the key, so
// without a bound one key could stand for unlimited calls.
const (
	// DefaultMaxChatCallsPerQuestion is how many chat calls one question key covers.
	DefaultMaxChatCallsPerQuestion = 10
	// DefaultMaxDecisionCallsPerQuestion is how many decision calls one key covers.
	DefaultMaxDecisionCallsPerQuestion = 4
	// DefaultQuestionWindow is how long after its first call a question key covers
	// further calls.
	DefaultQuestionWindow = 10 * time.Minute
)

// Meter is a product's question meter: what is counted, against which account, and
// the ceilings that apply however many questions are left. The zero value is off.
//
// In a Meter a limit of zero admits nothing, and a missing number is never "no
// limit": the existing token allowance treats a limit of 0 as no ceiling, and that
// rule is deliberately not used here.
type Meter struct {
	// Mode is the mode the meter was configured with; see ModeAt for the mode it runs
	// in at a given time.
	Mode MeterMode
	// EnforceFrom, when set, is the instant from which a meter in MeterObserve runs as
	// MeterEnforce. It makes the switch a date, not a deploy. It has no effect on a
	// meter in any other mode.
	EnforceFrom time.Time

	// Resolver says which account pays for a caller's questions and what its plan allows.
	Resolver PayerResolver
	// Store counts questions. See facade4aicloud.QuestionStore.
	Store QuestionStore
	// CountKey is the key of an account's count document for a period (see PeriodID).
	// The host supplies it, because where an account's records live is the host's
	// decision, not this package's.
	CountKey func(accountID, periodID string) *record.Key

	// Weight is how many questions one question counts for. Below 1 it counts as 1, so
	// a missing weight can never make questions free.
	Weight int64
	// DailyQuestions is how many questions one person may start in a UTC day, whichever
	// account pays. Zero admits nothing.
	DailyQuestions int64
	// MaxInputTokens is the largest estimated input of one model call. Zero admits nothing.
	MaxInputTokens int64
	// MaxOutputTokens is the ceiling on the output of one model call. Zero refuses every
	// chat call as misconfigured.
	MaxOutputTokens int64
	// MaxChatCalls, MaxDecisionCalls and QuestionWindow bound what one question key
	// covers. Zero selects the DefaultMax... values: they are structural, not allowances.
	MaxChatCalls     int
	MaxDecisionCalls int
	QuestionWindow   time.Duration

	// UpgradeURL is where a person who has run out is sent to get more. Optional.
	UpgradeURL string
	// RefusalMessage, when set, writes the sentence of a refusal (error.message). Unset,
	// a neutral default sentence is used.
	RefusalMessage func(Refusal) string
}

// ModeAt is the mode the meter runs in at now. A nil meter, an unset or an unknown
// mode is MeterOff.
func (m *Meter) ModeAt(now time.Time) MeterMode {
	if m == nil {
		return MeterOff
	}
	switch m.Mode {
	case MeterEnforce:
		return MeterEnforce
	case MeterObserve:
		if !m.EnforceFrom.IsZero() && !now.Before(m.EnforceFrom) {
			return MeterEnforce
		}
		return MeterObserve
	}
	return MeterOff
}

// Validate reports a meter that cannot run. A meter that is off needs nothing.
func (m *Meter) Validate() error {
	if m == nil {
		return nil
	}
	switch m.Mode {
	case "", MeterOff:
		return nil
	case MeterObserve, MeterEnforce:
	default:
		return fmt.Errorf("aicloud: unknown meter mode %q", m.Mode)
	}
	switch {
	case m.Resolver == nil:
		return errors.New("aicloud: a meter needs a PayerResolver")
	case m.Store == nil:
		return errors.New("aicloud: a meter needs a QuestionStore")
	case m.CountKey == nil:
		return errors.New("aicloud: a meter needs a CountKey")
	}
	return nil
}

// EffectiveWeight is Weight, but never below 1.
func (m *Meter) EffectiveWeight() int64 { return max(m.Weight, 1) }

// CallCaps is how many chat and decision calls one question key covers and for how
// long after its first call.
func (m *Meter) CallCaps() (chat, decision int, window time.Duration) {
	chat, decision, window = m.MaxChatCalls, m.MaxDecisionCalls, m.QuestionWindow
	if chat <= 0 {
		chat = DefaultMaxChatCallsPerQuestion
	}
	if decision <= 0 {
		decision = DefaultMaxDecisionCallsPerQuestion
	}
	if window <= 0 {
		window = DefaultQuestionWindow
	}
	return chat, decision, window
}

// Why a request was refused.
const (
	// ReasonMonthly: the account's questions for the month are used up (or the
	// account is capped for the month).
	ReasonMonthly = "monthly"
	// ReasonDaily: the person has started as many questions today as one person may.
	ReasonDaily = "daily"
	// ReasonUnverified: a free allowance needs a sign-in that is trusted.
	ReasonUnverified = "unverified"
	// ReasonModelClass: the plan does not include the requested model.
	ReasonModelClass = "model_class"
	// ReasonTooLarge: the call sends more input than included AI accepts.
	ReasonTooLarge = "too_large"
)

// Refusal is why a request was refused, with what the refusal sentence may say.
type Refusal struct {
	Reason string
	Capped bool
	Payer  Payer
	// ResetsAt is when the refused limit starts again.
	ResetsAt   time.Time
	UpgradeURL string
}

// Payer is the account that pays for a caller's questions, and what its plan allows.
// A PayerResolver decides it from who the caller is, never from what a request claims.
type Payer struct {
	// AccountID is the account whose count is charged. Required.
	AccountID    string
	AccountTitle string
	// Kind is "personal" or "organisation".
	Kind string
	// Plan is the plan the account is on now.
	Plan string
	// MonthlyLimit is the account's questions for the month. Zero admits nothing.
	MonthlyLimit int64
	// Models are the model names a client may name for this payer. A client that names
	// no model gets the product's default and is always served.
	Models []string
	// Free says the payer is on the free allowance of a person.
	Free bool
	// Trusted says the caller's sign-in is trusted for a free allowance.
	Trusted bool
	// CanUpgrade is false for a caller who is not allowed to upgrade the account.
	CanUpgrade bool
	// SpendCeilingNanoUSD is the most the account's included AI may cost in a month.
	// It is carried for the money guard; the question meter does not read it.
	SpendCeilingNanoUSD int64
}

// PayerRequest is what a PayerResolver is asked.
type PayerRequest struct {
	UserID  string
	Product string
	// ProjectHint and AccountHint are what the client says (the X-AI-Project and
	// X-AI-Account headers). They only ever select among accounts the resolver has
	// proved the caller belongs to; a wrong one is ignored.
	ProjectHint string
	AccountHint string
	Now         time.Time
}

// PayerResolver says who pays for a caller's questions. An error means the payer could
// not be established: the question is not served and nothing is counted.
type PayerResolver interface {
	ResolvePayer(ctx context.Context, req PayerRequest) (Payer, error)
}

// PayerResolverFunc adapts a function to a PayerResolver.
type PayerResolverFunc func(ctx context.Context, req PayerRequest) (Payer, error)

// ResolvePayer implements PayerResolver.
func (f PayerResolverFunc) ResolvePayer(ctx context.Context, req PayerRequest) (Payer, error) {
	return f(ctx, req)
}

// CallKind is the kind of model call a request makes.
type CallKind string

const (
	CallChat     CallKind = "chat"
	CallDecision CallKind = "decision"
)

// ErrContended is what a QuestionStore returns when a transaction lost a race with
// others and its retries ran out. The call is answered "retry shortly" and nothing is
// served uncounted.
var ErrContended = errors.New("aicloud: the question count is contended")

// AdmitRequest asks a QuestionStore to admit one model call.
type AdmitRequest struct {
	Product string
	UserID  string
	// Key is the question key (see QuestionKey).
	Key  string
	Kind CallKind
	// AccountID, CountKey, PeriodID and ResetsAt say where the call is counted.
	AccountID string
	CountKey  *record.Key
	PeriodID  string
	ResetsAt  time.Time
	// Limit is the account's questions for the period. DailyLimit is the person's
	// questions for the day. Zero admits nothing.
	Limit      int64
	DailyLimit int64
	// Weight is what a question counts for.
	Weight int64
	// MaxChatCalls, MaxDecisionCalls and Window say what one key covers.
	MaxChatCalls     int
	MaxDecisionCalls int
	Window           time.Duration
	// Enforce says whether a limit refuses. When false the call is counted and never
	// refused.
	Enforce bool
	Now     time.Time
}

// AdmitResult is what became of an AdmitRequest.
type AdmitResult struct {
	Admitted bool
	// Refusal is ReasonMonthly or ReasonDaily when the call was not admitted.
	Refusal string
	// Capped says the account is stopped for the period (the reason of a refusal).
	Capped bool
	// Counted says the call counted a question: it was the first call of a question.
	Counted bool
	// Generation identifies the question this call belongs to, for GiveBack.
	Generation int
	// UsedKnown says Used was read: the account's count for the period after this call
	// (or, for a refusal, as it stood). DayUsed is the person's questions today, set when
	// the call counted a question or was refused.
	UsedKnown bool
	Used      int64
	DayUsed   int64
}

// GiveBackRequest gives a counted question back after its only call failed.
type GiveBackRequest struct {
	Product, UserID, Key string
	AccountID            string
	CountKey             *record.Key
	PeriodID             string
	// ResetsAt is the period's end, written if the count has to be made.
	ResetsAt time.Time
	// Generation is AdmitResult.Generation of the call that failed.
	Generation int
	Now        time.Time
}

// QuestionCount is an account's count for a period.
type QuestionCount struct {
	Used      int64
	Questions int64
	Capped    bool
}

// QuestionStore counts questions. A question is counted once, when its first model
// call is admitted; later calls of the same question write only the question's own
// record. See facade4aicloud.QuestionStore for the implementation over the data store.
type QuestionStore interface {
	// Admit admits one model call, in one transaction: if the call is the first of its
	// question it counts the question against the account and the person's day, unless a
	// limit refuses it; a later call only updates the question's record. A transaction
	// that lost its race and its retries returns ErrContended. A call is never admitted
	// without being recorded.
	Admit(ctx context.Context, req AdmitRequest) (AdmitResult, error)
	// GiveBack takes back a counted question if the failed call was its only call and it
	// was not already given back. The person's day count is not given back.
	GiveBack(ctx context.Context, req GiveBackRequest) error
	// Count reads an account's count for a period. A count never written is zero.
	Count(ctx context.Context, key *record.Key) (QuestionCount, error)
}

// QuestionKey identifies one question. It is the client's interaction ID when that is a
// valid UUID; otherwise a digest of the user, the product and the question text. Only
// the digest is ever kept, never the text. The two kinds cannot collide.
//
// An ID comes from the client and can be reused, and the same text can be sent twice,
// so a key stands for a bounded number of calls (see Meter.CallCaps).
func QuestionKey(userID, product, interactionID, text string) string {
	if id, err := uuid.Parse(interactionID); err == nil {
		return "i-" + id.String()
	}
	h := sha256.New()
	for _, part := range []string{userID, product, text} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write([]byte(part))
	}
	return "d-" + hex.EncodeToString(h.Sum(nil))
}

// PeriodID is the calendar month (UTC) of now, as YYYY-MM: the period of an account's count.
func PeriodID(now time.Time) string { return now.UTC().Format("2006-01") }

// PeriodResetsAt is the first instant of the UTC month after now.
func PeriodResetsAt(now time.Time) time.Time {
	y, m, _ := now.UTC().Date()
	return time.Date(y, m+1, 1, 0, 0, 0, 0, time.UTC)
}

// DayResetsAt is the first instant of the UTC day after now.
func DayResetsAt(now time.Time) time.Time { return resetsAt(now) }
