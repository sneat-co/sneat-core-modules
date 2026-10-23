// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/strongo/aichat/ai"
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
	// DefaultObserveTimeout is how long a meter that is only observing may take, in all,
	// to say who pays and to count a call before the call is served uncounted.
	DefaultObserveTimeout = 500 * time.Millisecond
)

// ModelWeight is one row of a meter's table of models: the class a plan names the model
// by, and how many questions one question on the model counts for.
type ModelWeight struct {
	Class  string
	Weight int64
}

// FreeAllowances is what a free person may ask: the questions of the calendar month (UTC)
// of their first admitted question, and of every month after it. Zero admits nothing.
type FreeAllowances struct {
	FirstMonth  int64
	LaterMonths int64
}

// LimitFor is the questions a free person may ask in period when their first admitted
// question was in firstPeriod. A person with none recorded yet (firstPeriod is "") is in
// their first month.
func (f FreeAllowances) LimitFor(firstPeriod, period string) int64 {
	if firstPeriod == "" || firstPeriod == period {
		return f.FirstMonth
	}
	return f.LaterMonths
}

// FreeAllowanceSettings says how many questions a free person may ask. The numbers are
// settings the host reads at run time from wherever it keeps them: this package has no
// constant for them, and an unset number is zero, which admits nothing. An error means
// the numbers could not be established: nothing is counted or served.
type FreeAllowanceSettings interface {
	FreeAllowances(ctx context.Context, product string) (FreeAllowances, error)
}

// FreeAllowanceSettingsFunc adapts a function to a FreeAllowanceSettings.
type FreeAllowanceSettingsFunc func(ctx context.Context, product string) (FreeAllowances, error)

// FreeAllowances implements FreeAllowanceSettings.
func (f FreeAllowanceSettingsFunc) FreeAllowances(ctx context.Context, product string) (FreeAllowances, error) {
	return f(ctx, product)
}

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
	// RequireAuthority binds a required current-authority store. Wrappers must
	// forward AdmissionAuthorityStore; a missing binding refuses in every mode.
	// Direct authorized stores are strict even without this defensive flag.
	RequireAuthority bool
	// RequireMoney makes money admission a hard prerequisite even while question
	// counts only observe. A missing guard for the resolved payer refuses; this
	// inert seam is not enabled by any production host in this slice.
	RequireMoney bool
	MoneyGuard   MoneyGuard
	// FreeMoneyGuard is selected only for a server-resolved Free payer.
	FreeMoneyGuard FreeMoneyGuard
	// CountKey is the key of an account's count document for a period (see PeriodID).
	// The host supplies it, because where an account's records live is the host's
	// decision, not this package's.
	CountKey func(accountID, periodID string) *record.Key
	// ObserveCountKey, when set, is the key an observed question is counted at instead of
	// CountKey. Left unset, a question counted while observing is counted at CountKey
	// like any other, so it counts against the month in which enforcing starts; a host
	// that wants enforcing to start from nothing sets this to a key of its own.
	ObserveCountKey func(accountID, periodID string) *record.Key
	// FreeAllowances says how many questions a free person may ask. Required: it is read
	// for a free payer only, never for a paying one.
	FreeAllowances FreeAllowanceSettings

	// Models is the table of the models a question may run on: for each, the class a plan
	// names it by and how many questions one question on it counts for. A model the table
	// does not know, or lists with a weight below 1, is refused with ReasonModelClass and
	// nothing is counted: there is never a default weight.
	Models map[string]ModelWeight
	// DefaultModel is the model a request that names none (or "auto") runs on. The host
	// gives it the value it gives the router. It must be in Models.
	DefaultModel string
	// DailyQuestions is how many questions one person may start in a UTC day, whichever
	// account pays. Zero admits nothing.
	DailyQuestions int64
	// MaxInputTokens is the largest estimated input of one model call. Zero admits nothing.
	MaxInputTokens int64
	// MaxOutputTokens is the ceiling on the output of one model call. Zero refuses every
	// call as misconfigured.
	MaxOutputTokens int64
	// MaxChatCalls, MaxDecisionCalls and QuestionWindow bound what one question key
	// covers. Zero selects the DefaultMax... values: they are structural, not allowances.
	MaxChatCalls     int
	MaxDecisionCalls int
	QuestionWindow   time.Duration
	// ObserveTimeout bounds, while the meter only observes, how long it may take to say
	// who pays and to count a call: past it the call is served uncounted, as observing
	// never refuses or delays a call for long. Zero selects DefaultObserveTimeout. It does
	// not apply when enforcing.
	ObserveTimeout time.Duration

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
	if m.RequireAuthority && !RequiresAdmissionAuthority(m.Store) {
		return ErrAdmissionAuthority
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
	case m.FreeAllowances == nil:
		return errors.New("aicloud: a meter needs FreeAllowances: the numbers of free questions are never a constant")
	case len(m.Models) == 0:
		return errors.New("aicloud: a meter needs a table of models: a question counts for the weight of the model it runs on")
	}
	for _, name := range slices.Sorted(maps.Keys(m.Models)) {
		if strings.TrimSpace(name) == "" {
			return errors.New("aicloud: a meter's table has a model with no name")
		}
		if w := m.Models[name].Weight; w < 1 {
			return fmt.Errorf("aicloud: model %q has weight %d in a meter's table: a weight is at least 1", name, w)
		}
	}
	if _, ok := m.Models[m.DefaultModel]; !ok {
		return fmt.Errorf("aicloud: the default model %q of a meter is not in its table", m.DefaultModel)
	}
	return nil
}

// On says the meter counts: it is observing or enforcing. A nil meter, an unset mode and
// an unknown one are not on.
func (m *Meter) On() bool {
	return m != nil && (m.Mode == MeterObserve || m.Mode == MeterEnforce)
}

// ModelFor is the model a call runs on: the one the client named, or the product's
// default when it named none or asked for "auto".
func (m *Meter) ModelFor(named string) string {
	if named == "" || named == ai.ModelAuto {
		return m.DefaultModel
	}
	return named
}

// WeightOf is the table row of a model. ok is false for a model the table does not know,
// or lists with a weight below 1: such a model is refused, never counted at some default.
func (m *Meter) WeightOf(model string) (w ModelWeight, ok bool) {
	w, ok = m.Models[model]
	return w, ok && w.Weight >= 1
}

// ObserveTimeoutOrDefault is ObserveTimeout, or DefaultObserveTimeout when unset.
func (m *Meter) ObserveTimeoutOrDefault() time.Duration {
	if m.ObserveTimeout > 0 {
		return m.ObserveTimeout
	}
	return DefaultObserveTimeout
}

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
	// ReasonQuestionContextChanged: a live question is bound to its first payer and product.
	ReasonQuestionContextChanged = "question_context_changed"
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
	AccountID string
	// AuthorityScopeID is an opaque server-resolved payer/project binding. It is
	// required by an authorized store and never supplied by a request hint.
	AuthorityScopeID string `json:"-"`
	AccountTitle     string
	// Kind is "personal" or "organisation".
	Kind string
	// Plan is the plan the account is on now.
	Plan string
	// MonthlyLimit is the account's questions for the month. Zero admits nothing. It is
	// read for a paying payer only: a free payer's limit comes from the meter's
	// FreeAllowances.
	MonthlyLimit int64
	// Models are the names of the models, and ModelClasses the classes, the plan includes:
	// the resolved model, including the default, must be in either list.
	Models       []string
	ModelClasses []string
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

// IncludesModel says the plan includes a model of the meter's table, by its name or by
// its class.
func (p Payer) IncludesModel(name string, w ModelWeight) bool {
	return slices.Contains(p.Models, name) || (w.Class != "" && slices.Contains(p.ModelClasses, w.Class))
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
	// AuthorityScopeID is a trusted resolver binding, frozen into call replay.
	AuthorityScopeID string
	Product          string
	UserID           string
	// Key is the question key (see QuestionKey).
	Key  string
	Kind CallKind
	// CallID is a stable identity for this attempted model call, including transaction retries.
	// The store makes one when omitted by an internal caller.
	CallID string
	// Prepared is the exact server-only body identity for a guarded chat call.
	// It is required for a new money-required chat, and never authorizes a send.
	Prepared *PreparedCallRef
	// AccountID, CountKey, PeriodID and ResetsAt say where the call is counted.
	AccountID string
	CountKey  *record.Key
	// MoneyCounterKeys retain exact paths: one paid counter or ordered Free
	// personal and global counters, reserved in the admission transaction.
	MoneyCounterKeys []*record.Key
	// RequireMoney is set only by a host that has armed a money guard for this
	// product. A missing or unproven PaidMoney or FreeMoney request fails closed.
	RequireMoney bool
	PaidMoney    *PaidMoneyRequest
	FreeMoney    *FreeMoneyRequest
	// CountKeyForPeriod is retained for host compatibility; a positive difference is
	// charged only to CountKey for this call's admission period.
	CountKeyForPeriod func(periodID string) *record.Key
	PeriodID          string
	ResetsAt          time.Time
	// Limit is the account's questions for the period. DailyLimit is the person's
	// questions for the day. Zero admits nothing.
	Limit      int64
	DailyLimit int64
	// Free, when set, says the account is a free person's: the limit is Free.FirstMonth in
	// the month of the person's first admitted question (this period, if none is recorded
	// yet) and Free.LaterMonths in every month after it, and Limit is not used.
	Free *FreeAllowances
	// Weight is what a question counts for: the weight of the model it runs on.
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
	// MoneyReserved confirms that the required maximum liability committed in
	// the same transaction as this call. The handler refuses without it.
	MoneyReserved bool
	// Replayed distinguishes a call-ID retry from a new invocation lease. The
	// caller must not invoke an upstream model for a replayed reservation.
	Replayed bool
	// Refusal is ReasonMonthly, ReasonDaily or ReasonQuestionContextChanged.
	Refusal string
	// CallID and GenerationID identify the immutable admission record used by later
	// settlement. AdmissionPeriodID never changes if completion crosses a UTC month.
	CallID, GenerationID, AdmissionPeriodID string
	// Capped says the account is stopped for the period (the reason of a refusal).
	Capped bool
	// Counted says the call started a new question. A later heavier call can increase
	// Used without increasing the number of questions.
	Counted bool
	// Generation identifies the question this call belongs to, for GiveBack.
	Generation int
	// UsedKnown says Used and Limit were read: the account's count for the period after
	// this call (or, for a refusal, as it stood) and the limit that applied. DayUsed is the
	// person's questions today, set when the call counted a question or was refused.
	UsedKnown bool
	Used      int64
	Limit     int64
	DayUsed   int64
}

// PaidMoneyRequest is a fake-injected, pinned maximum cost for one call. The
// first PL-06b slice chooses no production keys or FX facts. A future trusted
// host adapter must prove Proven and supply keys in the same database as the
// QuestionStore transaction. CounterKey must be the sole MoneyCounterKeys key.
type PaidMoneyRequest struct {
	Mode, ModelID, BoundID string
	Prepared               PreparedCallRef
	FenceKey, CounterKey   *record.Key
	BasisRevision          int64
	MaxMicroEUR            int64
	Proven                 bool
}

// MoneyGuard prepares a trusted, pinned maximum and private counter keys for
// one resolved payer/model/UTC month. The host must prove its facts; this slice
// supplies only fakes and does not select a provider or production key path.
type MoneyGuard interface {
	PrepareAdmission(ctx context.Context, input MoneyGuardInput) (*PaidMoneyRequest, error)
}

type MoneyGuardInput struct {
	Product, UserID, AccountID, PeriodID, ModelID string
	Kind                                          CallKind
	Now                                           time.Time
	CallID                                        string
	Prepared                                      *PreparedCallRef
}

type MoneyGuardFunc func(context.Context, MoneyGuardInput) (*PaidMoneyRequest, error)

func (f MoneyGuardFunc) PrepareAdmission(ctx context.Context, input MoneyGuardInput) (*PaidMoneyRequest, error) {
	return f(ctx, input)
}

// PaidMoneySettlement is a trusted final billing fact for an admitted call.
// When FinalKnown is false, the full reservation stays outstanding.
type PaidMoneySettlement struct {
	CallID            string
	FinalKnown        bool
	FinalCostMicroEUR int64
}

// FreeMoneyRequest pins one proven call liability and private, same-database
// references. A host must verify these identities; this package chooses no
// production keys or provider pricing.
type FreeMoneyRequest struct {
	Product, UserID, AccountID, PeriodID            string
	ModelID, BoundID                                string
	Prepared                                        PreparedCallRef
	SettingsKey, PersonCounterKey, GlobalCounterKey *record.Key
	MaxMicroEUR                                     int64
	Proven                                          bool
}

type FreeMoneyGuard interface {
	PrepareFreeAdmission(context.Context, MoneyGuardInput) (*FreeMoneyRequest, error)
}

type FreeMoneyGuardFunc func(context.Context, MoneyGuardInput) (*FreeMoneyRequest, error)

func (f FreeMoneyGuardFunc) PrepareFreeAdmission(ctx context.Context, input MoneyGuardInput) (*FreeMoneyRequest, error) {
	return f(ctx, input)
}

// FreeMoneySettlement carries trustworthy final billing for one original call.
// An unknown final amount retains both full reservations.
type FreeMoneySettlement struct {
	CallID            string
	FinalKnown        bool
	FinalCostMicroEUR int64
}

var ErrFreeMoneyUnresolved = errors.New("aicloud: free money admission or settlement unresolved")
var ErrFreeMoneyBreached = errors.New("aicloud: free call exceeded its proven maximum")

// GiveBackRequest gives a counted question back after its only call failed.
type GiveBackRequest struct {
	// CallID locates the immutable admission record and its exact counters.
	CallID               string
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

// QuestionStore counts a question once at its first admitted call, at the heaviest
// weight among its admitted calls. See facade4aicloud.QuestionStore for the data store.
type QuestionStore interface {
	// ContextChanged reports whether a live generation under this key is bound to
	// another payer or product. It reads no counters and writes nothing. Admit
	// checks the binding again in its transaction to cover concurrent admissions.
	ContextChanged(ctx context.Context, req AdmitRequest) (bool, error)
	// Admit admits one model call, in one transaction: if the call is the first of its
	// question it counts the question against the account and the person's day, unless a
	// limit refuses it, and records the person's first month if none is recorded
	// when enforcing or requiring hard money; a later heavier call raises the count. A transaction
	// that lost its race and its retries returns ErrContended. A call is never admitted
	// without being recorded.
	Admit(ctx context.Context, req AdmitRequest) (AdmitResult, error)
	// GiveBack takes back a counted question if the failed call was its only call and it
	// was not already given back. The person's day count is not given back.
	GiveBack(ctx context.Context, req GiveBackRequest) error
	// Count reads an account's count for a period. A count never written is zero.
	Count(ctx context.Context, key *record.Key) (QuestionCount, error)
	// FirstPeriod reads the month (PeriodID) of a person's first admitted
	// question under enforcement or hard money, or "" if none is recorded yet.
	FirstPeriod(ctx context.Context, product, userID string) (string, error)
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
