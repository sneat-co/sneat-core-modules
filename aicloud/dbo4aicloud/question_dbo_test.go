// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"encoding/json"
	"strings"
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
	badPath.MoneyCounters = []CounterPath{{Segments: []CounterSegment{{Collection: "money", ID: ""}}}}
	if err := badPath.Validate(); err == nil {
		t.Fatal("invalid money counter reference accepted")
	}
	emptyPath := base
	emptyPath.MoneyCounters = []CounterPath{{}}
	if err := emptyPath.Validate(); err == nil {
		t.Fatal("empty money counter reference accepted")
	}
}

func TestQuestionCallDbo_RejectsCorruptPreparedIdentityButReadsOldRecord(t *testing.T) {
	base := QuestionCallDbo{
		V: CallVersion, CallID: "call", GenerationID: "q:1", Generation: 1,
		QuestionID: "q", Product: "p", UserID: "u", AccountID: "a",
		AdmissionPeriodID: "2026-10", AdmittedAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
		CountCounter:  []CounterSegment{{Collection: "count", ID: "a"}},
		DayCounter:    []CounterSegment{{Collection: "day", ID: "u"}},
		MoneyCounters: []CounterPath{{Segments: []CounterSegment{{Collection: "money", ID: "a"}}}},
		PaidMoney: &CallPaidMoney{Fence: []CounterSegment{{Collection: "fence", ID: "a"}},
			Mode: "fake", ModelID: "model", BoundID: "bound", BasisRevision: 1, MaxMicroEUR: 1, State: "reserved"},
		Intent: AdmissionIntent{Kind: "chat", Weight: 1, MoneyRequired: true,
			ResetsAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("old money record must remain readable: %v", err)
	}
	valid := PreparedCallIntent{Version: 1, ProviderID: "fake", ModelID: "model", Protocol: "chat-completions",
		BodySHA256:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OutputTokenField: "max_tokens", MaxOutputTokens: 1, WireRevision: 1}
	base.Intent.Prepared = &valid
	if err := base.Validate(); err != nil {
		t.Fatalf("valid prepared record: %v", err)
	}
	anthropic := valid
	anthropic.Protocol = "anthropic-messages"
	base.Intent.Prepared = &anthropic
	if err := base.Validate(); err != nil {
		t.Fatalf("valid Messages record: %v", err)
	}
	completion := valid
	completion.OutputTokenField = "max_completion_tokens"
	base.Intent.Prepared = &completion
	if err := base.Validate(); err != nil {
		t.Fatalf("historical completion record: %v", err)
	}
	for name, mutate := range map[string]func(*PreparedCallIntent){
		"short digest": func(p *PreparedCallIntent) { p.BodySHA256 = "x" },
		"invalid hex":  func(p *PreparedCallIntent) { p.BodySHA256 = "gg" + p.BodySHA256[2:] },
		"uppercase":    func(p *PreparedCallIntent) { p.BodySHA256 = "ABCDEF" + p.BodySHA256[6:] },
		"zero digest":  func(p *PreparedCallIntent) { p.BodySHA256 = strings.Repeat("0", 64) },
		"field":        func(p *PreparedCallIntent) { p.OutputTokenField = "max_output_tokens" },
		"crossed field": func(p *PreparedCallIntent) {
			p.Protocol = "anthropic-messages"
			p.OutputTokenField = "max_completion_tokens"
		},
		"unknown protocol": func(p *PreparedCallIntent) { p.Protocol = "future" },
		"wire revision":    func(p *PreparedCallIntent) { p.WireRevision = 9 },
	} {
		t.Run(name, func(t *testing.T) {
			copy := base
			p := valid
			mutate(&p)
			copy.Intent.Prepared = &p
			if err := copy.Validate(); err == nil {
				t.Fatal("corrupt prepared identity accepted")
			}
		})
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

func moneyCallFixture() QuestionCallDbo {
	return QuestionCallDbo{
		V: CallVersion, CallID: "call", GenerationID: "q:1", Generation: 1,
		QuestionID: "q", Product: "p", UserID: "u", AccountID: "a",
		AdmissionPeriodID: "2026-10", AdmittedAt: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
		CountCounter: []CounterSegment{{Collection: "count", ID: "a"}},
		DayCounter:   []CounterSegment{{Collection: "day", ID: "u"}},
		Intent: AdmissionIntent{Kind: "chat", Weight: 1, MoneyRequired: true,
			ResetsAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)},
	}
}

func freeMoneyFixture() *CallFreeMoney {
	return &CallFreeMoney{Settings: []CounterSegment{{Collection: "settings", ID: "s"}}, SettingsRevision: 1,
		ModelID: "model", BoundID: "bound", MaxMicroEUR: 1, State: "reserved"}
}

func paidMoneyFixture() *CallPaidMoney {
	return &CallPaidMoney{Fence: []CounterSegment{{Collection: "fence", ID: "a"}}, Mode: "fake",
		ModelID: "model", BoundID: "bound", BasisRevision: 1, MaxMicroEUR: 1, State: "reserved"}
}

func TestQuestionCallDbo_ValidateMoneyIntents(t *testing.T) {
	counters := func(n int) []CounterPath {
		path := CounterPath{Segments: []CounterSegment{{Collection: "money", ID: "a"}}}
		out := make([]CounterPath, n)
		for i := range out {
			out[i] = path
		}
		return out
	}
	free := moneyCallFixture()
	free.MoneyCounters, free.FreeMoney = counters(2), freeMoneyFixture()
	if err := free.Validate(); err != nil {
		t.Fatalf("valid free money call: %v", err)
	}
	paid := moneyCallFixture()
	paid.MoneyCounters, paid.PaidMoney = counters(1), paidMoneyFixture()
	if err := paid.Validate(); err != nil {
		t.Fatalf("valid paid money call: %v", err)
	}

	for name, tc := range map[string]struct {
		build func() QuestionCallDbo
		field string
		text  string
	}{
		"both money intents": {func() QuestionCallDbo {
			c := moneyCallFixture()
			c.MoneyCounters, c.FreeMoney, c.PaidMoney = counters(1), freeMoneyFixture(), paidMoneyFixture()
			return c
		}, "money", "multiple money intents"},
		"free state": {func() QuestionCallDbo {
			c := moneyCallFixture()
			c.MoneyCounters, c.FreeMoney = counters(2), freeMoneyFixture()
			c.FreeMoney.State = "unknown"
			return c
		}, "freeMoney", "invalid call money state"},
		"free settings reference": {func() QuestionCallDbo {
			c := moneyCallFixture()
			c.MoneyCounters, c.FreeMoney = counters(2), freeMoneyFixture()
			c.FreeMoney.Settings = []CounterSegment{{Collection: "settings"}}
			return c
		}, "freeMoney", "invalid settings reference"},
		"paid state": {func() QuestionCallDbo {
			c := moneyCallFixture()
			c.MoneyCounters, c.PaidMoney = counters(1), paidMoneyFixture()
			c.PaidMoney.State = "unknown"
			return c
		}, "paidMoney", "invalid call money state"},
		"paid fence reference": {func() QuestionCallDbo {
			c := moneyCallFixture()
			c.MoneyCounters, c.PaidMoney = counters(1), paidMoneyFixture()
			c.PaidMoney.Fence = []CounterSegment{{ID: "a"}}
			return c
		}, "paidMoney", "invalid fence reference"},
		"required reservation missing": {func() QuestionCallDbo {
			return moneyCallFixture()
		}, "paidMoney", "required reservation missing"},
	} {
		t.Run(name, func(t *testing.T) {
			call := tc.build()
			err := call.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("got %v, want a %s error mentioning %q", err, tc.field, tc.text)
			}
		})
	}

	freeWithoutMoneyIntent := moneyCallFixture()
	freeWithoutMoneyIntent.Intent.MoneyRequired = false
	freeWithoutMoneyIntent.MoneyCounters, freeWithoutMoneyIntent.FreeMoney = counters(2), freeMoneyFixture()
	if err := freeWithoutMoneyIntent.Validate(); err == nil {
		t.Fatal("free money accepted without a money-required intent")
	}
}
