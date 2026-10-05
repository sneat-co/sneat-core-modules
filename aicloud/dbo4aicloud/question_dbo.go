// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"strings"
	"time"

	"github.com/strongo/validation"
)

// QuestionCollection is the top-level collection of question records: one per
// (product, user, question key). It is server-only: no document carries a `userIDs` or
// `spaceIDs` field, so no client can read it. A record holds identifiers, counts and
// times, never the text of a question or of an answer.
const QuestionCollection = "aiCloudQuestions"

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

// QuestionDocID is the document ID of a question: (product, user, question key).
func QuestionDocID(product, userID, key string) string {
	return DocID(product, userID, key)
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
