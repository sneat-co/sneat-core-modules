// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"encoding/json"
	"testing"
	"time"
)

func validQuestion() *QuestionDbo {
	return &QuestionDbo{
		V: QuestionVersion, Product: "p", UserID: "u1", AccountID: "a1", PeriodID: "2026-10",
		Weight: 1, Generation: 1, ChatCalls: 1, OpenCalls: 1,
		FirstAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC), LastAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
	}
}

func TestQuestionDbo_Validate(t *testing.T) {
	if err := validQuestion().Validate(); err != nil {
		t.Fatalf("a valid record must pass: %v", err)
	}
	for name, mutate := range map[string]func(*QuestionDbo){
		"version":         func(v *QuestionDbo) { v.V = 2 },
		"product":         func(v *QuestionDbo) { v.Product = " " },
		"userID":          func(v *QuestionDbo) { v.UserID = "" },
		"accountID":       func(v *QuestionDbo) { v.AccountID = "" },
		"periodID":        func(v *QuestionDbo) { v.PeriodID = "" },
		"weight":          func(v *QuestionDbo) { v.Weight = 0 },
		"generation":      func(v *QuestionDbo) { v.Generation = 0 },
		"chat calls":      func(v *QuestionDbo) { v.ChatCalls = -1 },
		"decision calls":  func(v *QuestionDbo) { v.DecisionCalls = -1 },
		"open calls":      func(v *QuestionDbo) { v.OpenCalls = -1 },
		"first admission": func(v *QuestionDbo) { v.FirstAt = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			v := validQuestion()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestQuestionCallDbo_ValidateAdmissionReference(t *testing.T) {
	base := QuestionCallDbo{
		V: CallVersion, CallID: "call-1", GenerationID: "question:1", Generation: 1,
		QuestionID: "question", Product: "p", UserID: "u1", AccountID: "a1",
		AdmissionPeriodID: "2026-10", AdmittedAt: time.Date(2026, 10, 31, 23, 59, 0, 0, time.UTC),
		CountCounter: []CounterSegment{{Collection: "accounts", ID: "a1"}, {Collection: "usage", ID: "2026-10"}},
		DayCounter:   []CounterSegment{{Collection: "days", ID: "2026-10-31"}},
		Intent:       AdmissionIntent{Kind: "chat", Weight: 1, ResetsAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)},
	}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	missing := base
	missing.CallID = ""
	if err := missing.Validate(); err == nil {
		t.Fatal("call without stable ID accepted")
	}
	badPath := base
	badPath.MoneyCounters = [][]CounterSegment{{{Collection: "money", ID: ""}}}
	if err := badPath.Validate(); err == nil {
		t.Fatal("invalid money counter reference accepted")
	}
	emptyPath := base
	emptyPath.MoneyCounters = [][]CounterSegment{{}}
	if err := emptyPath.Validate(); err == nil {
		t.Fatal("empty money counter reference accepted")
	}
}

func TestQuestionDocID(t *testing.T) {
	if got, want := QuestionDocID("p", "u1", "d-abc"), "p_u1_d-abc"; got != want {
		t.Errorf("QuestionDocID = %q, want %q", got, want)
	}
	if got := QuestionDocID("p", "u1", "i-valid"); got != QuestionDocID("other", "u1", "i-valid") || got == QuestionDocID("p", "u2", "i-valid") {
		t.Fatalf("UUID identity must be product-independent and user-scoped: %s", got)
	}
}

func validPerson() *QuestionPersonDbo {
	return &QuestionPersonDbo{V: PersonVersion, Product: "p", UserID: "u1", FirstPeriodID: "2026-10", FirstAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)}
}

func TestQuestionPersonDbo_Validate(t *testing.T) {
	if err := validPerson().Validate(); err != nil {
		t.Fatalf("a valid record must pass: %v", err)
	}
	for name, mutate := range map[string]func(*QuestionPersonDbo){
		"version":        func(v *QuestionPersonDbo) { v.V = 0 },
		"product":        func(v *QuestionPersonDbo) { v.Product = " " },
		"userID":         func(v *QuestionPersonDbo) { v.UserID = "" },
		"first period":   func(v *QuestionPersonDbo) { v.FirstPeriodID = "" },
		"first question": func(v *QuestionPersonDbo) { v.FirstAt = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			v := validPerson()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestPersonDocID(t *testing.T) {
	if got, want := PersonDocID("p", "u1"), "p_u1"; got != want {
		t.Errorf("PersonDocID = %q, want %q", got, want)
	}
}

func validDay() *QuestionDayDbo {
	return &QuestionDayDbo{Product: "p", UserID: "u1", Day: "2026-10-05", Questions: 3}
}

func TestQuestionDayDbo_Validate(t *testing.T) {
	if err := validDay().Validate(); err != nil {
		t.Fatalf("a valid record must pass: %v", err)
	}
	for name, mutate := range map[string]func(*QuestionDayDbo){
		"product":   func(v *QuestionDayDbo) { v.Product = "" },
		"userID":    func(v *QuestionDayDbo) { v.UserID = "" },
		"day":       func(v *QuestionDayDbo) { v.Day = "" },
		"questions": func(v *QuestionDayDbo) { v.Questions = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			v := validDay()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func validCount() *QuestionCountDbo {
	return &QuestionCountDbo{V: CountVersion, PeriodID: "2026-10", Used: 2, Questions: 2, ByMember: map[string]int64{"u1": 2}}
}

func TestQuestionCountDbo_Validate(t *testing.T) {
	if err := validCount().Validate(); err != nil {
		t.Fatalf("a valid record must pass: %v", err)
	}
	for name, mutate := range map[string]func(*QuestionCountDbo){
		"version":   func(v *QuestionCountDbo) { v.V = 0 },
		"periodId":  func(v *QuestionCountDbo) { v.PeriodID = "" },
		"used":      func(v *QuestionCountDbo) { v.Used = -1 },
		"questions": func(v *QuestionCountDbo) { v.Questions = -1 },
		"by member": func(v *QuestionCountDbo) { v.ByMember["u1"] = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			v := validCount()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

// The count's field names are the contract the readers of the account's count
// document depend on (a client listening to it, the plan endpoint).
func TestQuestionCountDbo_wireNames(t *testing.T) {
	v := validCount()
	v.Capped = true
	v.ResetsAt = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	v.UpdatedAt = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"v":1,"periodId":"2026-10","used":2,"questions":2,"byMember":{"u1":2},"capped":true,"resetsAt":"2026-11-01T00:00:00Z","updatedAt":"2026-10-05T12:00:00Z"}`
	if string(raw) != want {
		t.Errorf("count document JSON =\n%s\nwant\n%s", raw, want)
	}
}
