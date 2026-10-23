// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"encoding/hex"
	"strings"
	"time"

	"github.com/strongo/validation"
)

// QuestionCollection is the top-level collection of question records: one per
// (user, UUID question key) or (product, user, legacy digest). It is server-only: no document carries a `userIDs` or
// `spaceIDs` field, so no client can read it. A record holds identifiers, counts and
// times, never the text of a question or of an answer.
const QuestionCollection = "aiCloudQuestions"

// QuestionCallCollection stores immutable admission references and mutable settlement
// state, one document per admitted model call. It is server-only.
const QuestionCallCollection = "aiCloudQuestionCalls"

// QuestionDayCollection is the top-level collection of a person's questions for a UTC
// day: one per (product, user, day), whichever account pays. Server-only, like
// QuestionCollection.
const QuestionDayCollection = "aiCloudQuestionDays"

// QuestionPersonCollection is the top-level collection holding, for each person of a
// product, the month of their first admitted question: one per (product, user), beside
// QuestionDayCollection. Server-only, like QuestionCollection.
const QuestionPersonCollection = "aiCloudQuestionPeople"

// Versions of the documents below. A reader that meets another value refuses the
// document rather than guess.
const (
	QuestionVersion = 1
	CountVersion    = 1
	PersonVersion   = 1
	CallVersion     = 1
)

// QuestionDbo is the record of one question: the calls admitted under its key and the
// account that paid. A key that is reused after its calls or its time ran out starts a
// new question in the same record, with the next Generation.
type QuestionDbo struct {
	V         int    `json:"v" firestore:"v"`
	Product   string `json:"product" firestore:"product"`
	UserID    string `json:"userID" firestore:"userID"`
	AccountID string `json:"accountID" firestore:"accountID"`
	PeriodID  string `json:"periodId" firestore:"periodId"`
	// Weight is what the question counted for.
	Weight int64 `json:"weight" firestore:"weight"`
	// Generation counts the questions that have used this key, from 1.
	Generation int `json:"generation" firestore:"generation"`
	// FirstCallID belongs to the first admitted call of this generation.
	FirstCallID string `json:"firstCallId,omitempty" firestore:"firstCallId,omitempty"`
	// ChatCalls and DecisionCalls are the calls admitted in this generation.
	ChatCalls     int `json:"chatCalls" firestore:"chatCalls"`
	DecisionCalls int `json:"decisionCalls" firestore:"decisionCalls"`
	// OpenCalls are the calls admitted since the question was last counted: a question
	// is given back only while exactly one is open.
	OpenCalls int `json:"openCalls" firestore:"openCalls"`
	// GivenBack says the question was counted and then given back.
	GivenBack bool      `json:"givenBack,omitempty" firestore:"givenBack,omitempty"`
	FirstAt   time.Time `json:"firstAt" firestore:"firstAt"`
	LastAt    time.Time `json:"lastAt" firestore:"lastAt"`
}

// QuestionDocID keeps UUID questions shared across a user's products, so a live
// generation cannot silently switch product. Legacy digests remain product-bound.
func QuestionDocID(product, userID, key string) string {
	if strings.HasPrefix(key, "i-") {
		return DocID("uuid", userID, key)
	}
	return DocID(product, userID, key)
}

// CounterSegment is one exact datastore key component. Counter paths are persisted
// structurally rather than reconstructed from a completion-time payer or period.
type CounterSegment struct {
	Collection string `json:"collection" firestore:"collection"`
	ID         string `json:"id" firestore:"id"`
}

// CounterPath wraps one ordered key path in a map so moneyCounters can be
// stored as an array of maps. Firestore does not accept an array of arrays.
type CounterPath struct {
	Segments []CounterSegment `json:"segments" firestore:"segments"`
}

// AdmissionIntent is the immutable admission policy for one attempted model
// call. A stable call ID cannot be replayed with a different kind, model weight,
// ceiling, or call bound while keeping its original counter charge.
type AdmissionIntent struct {
	AuthorityScopeID string              `json:"authorityScopeId,omitempty" firestore:"authorityScopeId,omitempty"`
	Kind             string              `json:"kind" firestore:"kind"`
	Weight           int64               `json:"weight" firestore:"weight"`
	Limit            int64               `json:"limit" firestore:"limit"`
	DailyLimit       int64               `json:"dailyLimit" firestore:"dailyLimit"`
	Free             bool                `json:"free" firestore:"free"`
	FreeFirstMonth   int64               `json:"freeFirstMonth" firestore:"freeFirstMonth"`
	FreeLaterMonths  int64               `json:"freeLaterMonths" firestore:"freeLaterMonths"`
	MaxChatCalls     int                 `json:"maxChatCalls" firestore:"maxChatCalls"`
	MaxDecisionCalls int                 `json:"maxDecisionCalls" firestore:"maxDecisionCalls"`
	WindowNanos      int64               `json:"windowNanos" firestore:"windowNanos"`
	Enforce          bool                `json:"enforce" firestore:"enforce"`
	MoneyRequired    bool                `json:"moneyRequired,omitempty" firestore:"moneyRequired,omitempty"`
	Prepared         *PreparedCallIntent `json:"prepared,omitempty" firestore:"prepared,omitempty"`
	ResetsAt         time.Time           `json:"resetsAt" firestore:"resetsAt"`
}

// PreparedCallIntent retains only non-content identity of the exact outbound
// body. Older settled and reserved calls legitimately have no such field.
type PreparedCallIntent struct {
	Version          int    `json:"version" firestore:"version"`
	ProviderID       string `json:"providerId" firestore:"providerId"`
	ModelID          string `json:"modelId" firestore:"modelId"`
	Protocol         string `json:"protocol" firestore:"protocol"`
	BodySHA256       string `json:"bodySha256" firestore:"bodySha256"`
	OutputTokenField string `json:"outputTokenField" firestore:"outputTokenField"`
	MaxOutputTokens  int    `json:"maxOutputTokens" firestore:"maxOutputTokens"`
	WireRevision     int    `json:"wireRevision" firestore:"wireRevision"`
}

// CallPaidMoney is kept on the same stable call record as its question/count
// references. It is not a second call ledger. An unknown final bill remains
// reserved; settlement changes State exactly once.
type CallPaidMoney struct {
	Fence           []CounterSegment `json:"fence" firestore:"fence"`
	Mode            string           `json:"mode" firestore:"mode"`
	ModelID         string           `json:"modelId" firestore:"modelId"`
	BoundID         string           `json:"boundId" firestore:"boundId"`
	BasisRevision   int64            `json:"basisRevision" firestore:"basisRevision"`
	MaxMicroEUR     int64            `json:"maxMicroEUR" firestore:"maxMicroEUR"`
	SettledMicroEUR int64            `json:"settledMicroEUR,omitempty" firestore:"settledMicroEUR,omitempty"`
	State           string           `json:"state" firestore:"state"` // reserved, settled, breached
}

type CallFreeMoney struct {
	Settings         []CounterSegment `json:"settings" firestore:"settings"`
	SettingsRevision int64            `json:"settingsRevision" firestore:"settingsRevision"`
	ModelID          string           `json:"modelId" firestore:"modelId"`
	BoundID          string           `json:"boundId" firestore:"boundId"`
	MaxMicroEUR      int64            `json:"maxMicroEUR" firestore:"maxMicroEUR"`
	SettledMicroEUR  int64            `json:"settledMicroEUR,omitempty" firestore:"settledMicroEUR,omitempty"`
	State            string           `json:"state" firestore:"state"`
}

// QuestionCallDbo retains admission state after its question key starts a new
// generation. MoneyCounters identify the counter reserved at admission; settlement
// uses those recorded paths and the recorded period, never the wall clock.
type QuestionCallDbo struct {
	V                 int              `json:"v" firestore:"v"`
	CallID            string           `json:"callId" firestore:"callId"`
	GenerationID      string           `json:"generationId" firestore:"generationId"`
	Generation        int              `json:"generation" firestore:"generation"`
	QuestionID        string           `json:"questionId" firestore:"questionId"`
	Product           string           `json:"product" firestore:"product"`
	UserID            string           `json:"userId" firestore:"userId"`
	AccountID         string           `json:"accountId" firestore:"accountId"`
	AdmissionPeriodID string           `json:"admissionPeriodId" firestore:"admissionPeriodId"`
	AdmittedAt        time.Time        `json:"admittedAt" firestore:"admittedAt"`
	CountCounter      []CounterSegment `json:"countCounter" firestore:"countCounter"`
	DayCounter        []CounterSegment `json:"dayCounter" firestore:"dayCounter"`
	MoneyCounters     []CounterPath    `json:"moneyCounters,omitempty" firestore:"moneyCounters,omitempty"`
	PaidMoney         *CallPaidMoney   `json:"paidMoney,omitempty" firestore:"paidMoney,omitempty"`
	FreeMoney         *CallFreeMoney   `json:"freeMoney,omitempty" firestore:"freeMoney,omitempty"`
	Intent            AdmissionIntent  `json:"intent" firestore:"intent"`
	WeightAdded       int64            `json:"weightAdded" firestore:"weightAdded"`
	QuestionAdded     bool             `json:"questionAdded" firestore:"questionAdded"`
	HasLaterCall      bool             `json:"hasLaterCall,omitempty" firestore:"hasLaterCall,omitempty"`
	GivenBack         bool             `json:"givenBack,omitempty" firestore:"givenBack,omitempty"`
}

func validPreparedProtocolField(protocol, field string) bool {
	switch protocol {
	case "chat-completions":
		return field == "max_tokens" || field == "max_completion_tokens"
	case "anthropic-messages":
		return field == "max_tokens"
	default:
		return false
	}
}

func (v *QuestionCallDbo) Validate() error {
	switch {
	case v.V != CallVersion, v.CallID == "", v.GenerationID == "", v.Generation < 1, v.QuestionID == "",
		v.Product == "", v.UserID == "", v.AccountID == "", v.AdmissionPeriodID == "",
		v.AdmittedAt.IsZero(), len(v.CountCounter) == 0, len(v.DayCounter) == 0,
		v.WeightAdded < 0, v.Intent.Kind == "", v.Intent.Weight < 1, v.Intent.ResetsAt.IsZero():
		return validation.NewErrBadRecordFieldValue("questionCall", "invalid admission")
	}
	paths := [][]CounterSegment{v.CountCounter, v.DayCounter}
	for _, money := range v.MoneyCounters {
		paths = append(paths, money.Segments)
	}
	for _, path := range paths {
		if len(path) == 0 {
			return validation.NewErrBadRecordFieldValue("questionCall", "empty counter reference")
		}
		for _, part := range path {
			if part.Collection == "" || part.ID == "" {
				return validation.NewErrBadRecordFieldValue("questionCall", "invalid counter reference")
			}
		}
	}
	if v.PaidMoney != nil && v.FreeMoney != nil {
		return validation.NewErrBadRecordFieldValue("money", "multiple money intents")
	}
	if p := v.Intent.Prepared; p != nil {
		if !v.Intent.MoneyRequired || v.Intent.Kind != "chat" || p.Version != 1 || p.WireRevision != 1 ||
			p.ProviderID == "" || p.ModelID == "" ||
			len(p.BodySHA256) != 64 || strings.ToLower(p.BodySHA256) != p.BodySHA256 ||
			p.BodySHA256 == strings.Repeat("0", 64) ||
			!validPreparedProtocolField(p.Protocol, p.OutputTokenField) || p.MaxOutputTokens <= 0 {
			return validation.NewErrBadRecordFieldValue("prepared", "invalid prepared call identity")
		}
		if decoded, err := hex.DecodeString(p.BodySHA256); err != nil || len(decoded) != 32 {
			return validation.NewErrBadRecordFieldValue("prepared", "invalid prepared call digest")
		}
	}
	if v.FreeMoney != nil {
		m := v.FreeMoney
		if !v.Intent.MoneyRequired || len(v.MoneyCounters) != 2 || len(m.Settings) == 0 ||
			m.SettingsRevision < 1 || m.ModelID == "" || m.BoundID == "" || m.MaxMicroEUR <= 0 ||
			m.SettledMicroEUR < 0 || (m.State != "reserved" && m.State != "settled" && m.State != "breached") {
			return validation.NewErrBadRecordFieldValue("freeMoney", "invalid call money state")
		}
		for _, part := range m.Settings {
			if part.Collection == "" || part.ID == "" {
				return validation.NewErrBadRecordFieldValue("freeMoney", "invalid settings reference")
			}
		}
	}
	if v.PaidMoney != nil {
		m := v.PaidMoney
		if !v.Intent.MoneyRequired || len(v.MoneyCounters) != 1 || len(m.Fence) == 0 ||
			m.Mode == "" || m.ModelID == "" || m.BoundID == "" || m.BasisRevision < 1 || m.MaxMicroEUR <= 0 ||
			m.SettledMicroEUR < 0 || (m.State != "reserved" && m.State != "settled" && m.State != "breached") {
			return validation.NewErrBadRecordFieldValue("paidMoney", "invalid call money state")
		}
		for _, part := range m.Fence {
			if part.Collection == "" || part.ID == "" {
				return validation.NewErrBadRecordFieldValue("paidMoney", "invalid fence reference")
			}
		}
	} else if v.Intent.MoneyRequired && v.FreeMoney == nil {
		return validation.NewErrBadRecordFieldValue("paidMoney", "required reservation missing")
	}
	return nil
}

// Validate reports whether the record is well-formed enough to persist.
func (v *QuestionDbo) Validate() error {
	switch {
	case v.V != QuestionVersion:
		return validation.NewErrBadRecordFieldValue("v", "unknown version")
	case strings.TrimSpace(v.Product) == "":
		return validation.NewErrRecordIsMissingRequiredField("product")
	case strings.TrimSpace(v.UserID) == "":
		return validation.NewErrRecordIsMissingRequiredField("userID")
	case strings.TrimSpace(v.AccountID) == "":
		return validation.NewErrRecordIsMissingRequiredField("accountID")
	case strings.TrimSpace(v.PeriodID) == "":
		return validation.NewErrRecordIsMissingRequiredField("periodId")
	case v.Weight < 1:
		return validation.NewErrBadRecordFieldValue("weight", "must be at least 1")
	case v.Generation < 1:
		return validation.NewErrBadRecordFieldValue("generation", "must be at least 1")
	case v.ChatCalls < 0:
		return validation.NewErrBadRecordFieldValue("chatCalls", "must not be negative")
	case v.DecisionCalls < 0:
		return validation.NewErrBadRecordFieldValue("decisionCalls", "must not be negative")
	case v.OpenCalls < 0:
		return validation.NewErrBadRecordFieldValue("openCalls", "must not be negative")
	case v.FirstAt.IsZero():
		return validation.NewErrRecordIsMissingRequiredField("firstAt")
	}
	return nil
}

// QuestionDayDbo is a person's questions for one UTC day, for one product. Every
// question counts, whichever account pays, and a question that was given back still
// counts: the day's ceiling is about how often a person asks.
type QuestionDayDbo struct {
	Product   string    `json:"product" firestore:"product"`
	UserID    string    `json:"userID" firestore:"userID"`
	Day       string    `json:"day" firestore:"day"` // "2006-01-02", UTC
	Questions int64     `json:"questions" firestore:"questions"`
	UpdatedAt time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// Validate reports whether the record is well-formed enough to persist.
func (v *QuestionDayDbo) Validate() error {
	switch {
	case strings.TrimSpace(v.Product) == "":
		return validation.NewErrRecordIsMissingRequiredField("product")
	case strings.TrimSpace(v.UserID) == "":
		return validation.NewErrRecordIsMissingRequiredField("userID")
	case strings.TrimSpace(v.Day) == "":
		return validation.NewErrRecordIsMissingRequiredField("day")
	case v.Questions < 0:
		return validation.NewErrBadRecordFieldValue("questions", "must not be negative")
	}
	return nil
}

// QuestionPersonDbo is what is kept of a person for one product: the calendar month (UTC)
// of their first admitted question under enforcing. It is written once, in the same
// transaction as that question, and never changed: a question that is given back leaves
// it, and a person who asked while the meter only observed has none. A free person has
// one allowance for that month and another for every later month.
type QuestionPersonDbo struct {
	V             int       `json:"v" firestore:"v"`
	Product       string    `json:"product" firestore:"product"`
	UserID        string    `json:"userID" firestore:"userID"`
	FirstPeriodID string    `json:"firstPeriodId" firestore:"firstPeriodId"`
	FirstAt       time.Time `json:"firstAt" firestore:"firstAt"`
}

// PersonDocID is the document ID of a person: (product, user). A product with a '_' in
// its name could name the person of another product, so a meter refuses such a product.
func PersonDocID(product, userID string) string {
	return product + "_" + userID
}

// Validate reports whether the record is well-formed enough to persist.
func (v *QuestionPersonDbo) Validate() error {
	switch {
	case v.V != PersonVersion:
		return validation.NewErrBadRecordFieldValue("v", "unknown version")
	case strings.TrimSpace(v.Product) == "":
		return validation.NewErrRecordIsMissingRequiredField("product")
	case strings.TrimSpace(v.UserID) == "":
		return validation.NewErrRecordIsMissingRequiredField("userID")
	case strings.TrimSpace(v.FirstPeriodID) == "":
		return validation.NewErrRecordIsMissingRequiredField("firstPeriodId")
	case v.FirstAt.IsZero():
		return validation.NewErrRecordIsMissingRequiredField("firstAt")
	}
	return nil
}

// QuestionCountDbo is an account's count of questions for one calendar month (UTC). The
// host decides where it lives (an account's own space, for DataTug); this package
// writes it and its readers listen to it. Its field names are a contract.
type QuestionCountDbo struct {
	V        int    `json:"v" firestore:"v"`
	PeriodID string `json:"periodId" firestore:"periodId"`
	// Used is the questions used, weighted. Questions is the questions asked, unweighted.
	Used      int64 `json:"used" firestore:"used"`
	Questions int64 `json:"questions" firestore:"questions"`
	// ByMember is the use of each member of the account, by user ID. Optional.
	ByMember map[string]int64 `json:"byMember,omitempty" firestore:"byMember,omitempty"`
	// Capped says included AI is stopped for the account for the rest of the month. A
	// reader treats it as nothing left.
	Capped    bool      `json:"capped,omitempty" firestore:"capped,omitempty"`
	ResetsAt  time.Time `json:"resetsAt" firestore:"resetsAt"`
	UpdatedAt time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// Validate reports whether the record is well-formed enough to persist.
func (v *QuestionCountDbo) Validate() error {
	switch {
	case v.V != CountVersion:
		return validation.NewErrBadRecordFieldValue("v", "unknown version")
	case strings.TrimSpace(v.PeriodID) == "":
		return validation.NewErrRecordIsMissingRequiredField("periodId")
	case v.Used < 0:
		return validation.NewErrBadRecordFieldValue("used", "must not be negative")
	case v.Questions < 0:
		return validation.NewErrBadRecordFieldValue("questions", "must not be negative")
	}
	for member, used := range v.ByMember {
		if used < 0 {
			return validation.NewErrBadRecordFieldValue("byMember."+member, "must not be negative")
		}
	}
	return nil
}
