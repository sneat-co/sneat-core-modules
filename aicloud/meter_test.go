// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/strongo/aichat/ai"
)

func TestParseMeterMode(t *testing.T) {
	for in, want := range map[string]struct {
		mode MeterMode
		ok   bool
	}{
		"":          {MeterOff, true}, // unset
		"off":       {MeterOff, true},
		"observe":   {MeterObserve, true},
		"enforce":   {MeterEnforce, true},
		" Enforce ": {MeterEnforce, true},
		"on":        {MeterOff, false}, // an unknown value is off, and the caller can log it
		"0":         {MeterOff, false},
	} {
		if mode, ok := ParseMeterMode(in); mode != want.mode || ok != want.ok {
			t.Errorf("ParseMeterMode(%q) = %q, %v; want %q, %v", in, mode, ok, want.mode, want.ok)
		}
	}
}

func TestMeter_ModeAt(t *testing.T) {
	switchAt := time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		m    *Meter
		now  time.Time
		want MeterMode
	}{
		"no meter":               {nil, switchAt, MeterOff},
		"no mode":                {&Meter{}, switchAt, MeterOff},
		"off":                    {&Meter{Mode: MeterOff}, switchAt, MeterOff},
		"observe, no date":       {&Meter{Mode: MeterObserve}, switchAt, MeterObserve},
		"observe before date":    {&Meter{Mode: MeterObserve, EnforceFrom: switchAt}, switchAt.Add(-time.Nanosecond), MeterObserve},
		"observe at the instant": {&Meter{Mode: MeterObserve, EnforceFrom: switchAt}, switchAt, MeterEnforce},
		"observe after date":     {&Meter{Mode: MeterObserve, EnforceFrom: switchAt}, switchAt.Add(48 * time.Hour), MeterEnforce},
		"enforce":                {&Meter{Mode: MeterEnforce}, switchAt, MeterEnforce},
		"off ignores the date":   {&Meter{Mode: MeterOff, EnforceFrom: switchAt}, switchAt.Add(time.Hour), MeterOff},
		"unknown mode is off":    {&Meter{Mode: "on"}, switchAt, MeterOff},
	} {
		if got := tc.m.ModeAt(tc.now); got != tc.want {
			t.Errorf("%s: ModeAt = %q, want %q", name, got, tc.want)
		}
	}
}

type resolverStub struct{}

func (resolverStub) ResolvePayer(context.Context, PayerRequest) (Payer, error) { return Payer{}, nil }

func TestPayerResolverFunc(t *testing.T) {
	var got PayerRequest
	var r PayerResolver = PayerResolverFunc(func(_ context.Context, req PayerRequest) (Payer, error) {
		got = req
		return Payer{AccountID: "a1"}, nil
	})
	p, err := r.ResolvePayer(context.Background(), PayerRequest{UserID: "u1", AccountHint: "a9"})
	if err != nil || p.AccountID != "a1" || got.UserID != "u1" || got.AccountHint != "a9" {
		t.Errorf("PayerResolverFunc did not pass the request through: %+v %v %+v", p, err, got)
	}
}

func TestMeter_Validate(t *testing.T) {
	if err := (*Meter)(nil).Validate(); err != nil {
		t.Errorf("no meter is valid: %v", err)
	}
	if err := (&Meter{}).Validate(); err != nil {
		t.Errorf("an off meter needs nothing: %v", err)
	}
	if err := (&Meter{Mode: MeterOff}).Validate(); err != nil {
		t.Errorf("an off meter needs nothing: %v", err)
	}
	complete := func() *Meter {
		return &Meter{
			Mode: MeterObserve, Resolver: resolverStub{}, Store: nopQuestionStore{},
			CountKey:       func(account, period string) *record.Key { return record.NewKeyWithID("c", account+period) },
			FreeAllowances: FreeAllowanceSettingsFunc(func(context.Context, string) (FreeAllowances, error) { return FreeAllowances{}, nil }),
			Models:         map[string]ModelWeight{"m-fast": {Class: "fast", Weight: 1}, "m-dear": {Class: "dear", Weight: 4}},
			DefaultModel:   "m-fast",
		}
	}
	if err := complete().Validate(); err != nil {
		t.Errorf("a complete meter is valid: %v", err)
	}
	for name, mutate := range map[string]func(*Meter){
		"unknown mode":               func(m *Meter) { m.Mode = "on" },
		"resolver":                   func(m *Meter) { m.Resolver = nil },
		"store":                      func(m *Meter) { m.Store = nil },
		"count key":                  func(m *Meter) { m.CountKey = nil },
		"free allowances":            func(m *Meter) { m.FreeAllowances = nil },
		"an empty table of models":   func(m *Meter) { m.Models = nil },
		"a default model not listed": func(m *Meter) { m.DefaultModel = "m-other" },
		"no default model":           func(m *Meter) { m.DefaultModel = "" },
		"a weight of zero":           func(m *Meter) { m.Models["m-dear"] = ModelWeight{Class: "dear"} },
		"a negative weight":          func(m *Meter) { m.Models["m-dear"] = ModelWeight{Class: "dear", Weight: -2} },
		"a model with no name":       func(m *Meter) { m.Models[" "] = ModelWeight{Weight: 1} },
	} {
		m := complete()
		mutate(m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
		m.Mode = MeterEnforce
		if name != "unknown mode" {
			if err := m.Validate(); err == nil {
				t.Errorf("%s (enforce): expected an error", name)
			}
		}
	}
}

type nopQuestionStore struct{}

func (nopQuestionStore) ContextChanged(context.Context, AdmitRequest) (bool, error) {
	return false, nil
}

func (nopQuestionStore) Admit(context.Context, AdmitRequest) (AdmitResult, error) {
	return AdmitResult{}, nil
}
func (nopQuestionStore) GiveBack(context.Context, GiveBackRequest) error { return nil }
func (nopQuestionStore) Count(context.Context, *record.Key) (QuestionCount, error) {
	return QuestionCount{}, nil
}
func (nopQuestionStore) FirstPeriod(context.Context, string, string) (string, error) { return "", nil }

func TestMeter_On(t *testing.T) {
	for name, tc := range map[string]struct {
		m    *Meter
		want bool
	}{
		"no meter": {nil, false}, "unset": {&Meter{}, false}, "off": {&Meter{Mode: MeterOff}, false},
		"unknown": {&Meter{Mode: "on"}, false}, "observe": {&Meter{Mode: MeterObserve}, true}, "enforce": {&Meter{Mode: MeterEnforce}, true},
	} {
		if got := tc.m.On(); got != tc.want {
			t.Errorf("%s: On = %v, want %v", name, got, tc.want)
		}
	}
}

func TestMeter_models(t *testing.T) {
	m := &Meter{DefaultModel: "m-fast", Models: map[string]ModelWeight{
		"m-fast": {Class: "fast", Weight: 1}, "m-dear": {Class: "dear", Weight: 4}, "m-free": {Class: "dear"}, "m-neg": {Weight: -1},
	}}
	// A request that names no model, or "auto", runs on the product's default.
	for _, named := range []string{"", ai.ModelAuto} {
		if got := m.ModelFor(named); got != "m-fast" {
			t.Errorf("ModelFor(%q) = %q", named, got)
		}
	}
	if got := m.ModelFor("m-dear"); got != "m-dear" {
		t.Errorf("a named model runs on itself: %q", got)
	}
	// Each model weighs what the table says; a model the table does not know, or lists with
	// a weight below 1, has none: it is never counted at a default.
	for model, want := range map[string]struct {
		w  ModelWeight
		ok bool
	}{
		"m-fast": {ModelWeight{"fast", 1}, true}, "m-dear": {ModelWeight{"dear", 4}, true},
		"m-free": {ModelWeight{"dear", 0}, false}, "m-neg": {ModelWeight{"", -1}, false}, "m-unknown": {ModelWeight{}, false},
	} {
		if w, ok := m.WeightOf(model); w != want.w || ok != want.ok {
			t.Errorf("WeightOf(%q) = %+v, %v; want %+v, %v", model, w, ok, want.w, want.ok)
		}
	}
}

func TestPayer_IncludesModel(t *testing.T) {
	p := Payer{Models: []string{"m-named"}, ModelClasses: []string{"fast"}}
	for name, tc := range map[string]struct {
		model string
		w     ModelWeight
		want  bool
	}{
		"by name":               {"m-named", ModelWeight{Class: "dear", Weight: 4}, true},
		"by class":              {"m-other", ModelWeight{Class: "fast", Weight: 1}, true},
		"neither":               {"m-other", ModelWeight{Class: "dear", Weight: 4}, false},
		"a model with no class": {"m-other", ModelWeight{Weight: 1}, false},
	} {
		if got := p.IncludesModel(tc.model, tc.w); got != tc.want {
			t.Errorf("%s: IncludesModel = %v, want %v", name, got, tc.want)
		}
	}
	// A payer that lists no class includes no model by class, even one with no class.
	if (Payer{}).IncludesModel("m", ModelWeight{}) {
		t.Error("a payer that lists nothing includes nothing")
	}
}

func TestFreeAllowances_LimitFor(t *testing.T) {
	f := FreeAllowances{FirstMonth: 11, LaterMonths: 7}
	for name, tc := range map[string]struct {
		first, period string
		want          int64
	}{
		"no first month recorded yet": {"", "2026-10", 11},
		"the first month":             {"2026-10", "2026-10", 11},
		"a later month":               {"2026-10", "2026-11", 7},
		"a later year":                {"2026-10", "2027-10", 7},
	} {
		if got := f.LimitFor(tc.first, tc.period); got != tc.want {
			t.Errorf("%s: LimitFor = %d, want %d", name, got, tc.want)
		}
	}
	// Nothing set admits nothing: there is no default number.
	if got := (FreeAllowances{}).LimitFor("", "2026-10"); got != 0 {
		t.Errorf("an unset number is zero: %d", got)
	}
}

func TestFreeAllowanceSettingsFunc(t *testing.T) {
	var asked string
	var port FreeAllowanceSettings = FreeAllowanceSettingsFunc(func(_ context.Context, product string) (FreeAllowances, error) {
		asked = product
		return FreeAllowances{FirstMonth: 5, LaterMonths: 2}, nil
	})
	got, err := port.FreeAllowances(context.Background(), "p")
	if err != nil || asked != "p" || got != (FreeAllowances{FirstMonth: 5, LaterMonths: 2}) {
		t.Errorf("FreeAllowances = %+v, %v (asked %q)", got, err, asked)
	}
}

func TestMeter_ObserveTimeoutOrDefault(t *testing.T) {
	if got := (&Meter{}).ObserveTimeoutOrDefault(); got != DefaultObserveTimeout {
		t.Errorf("default = %s", got)
	}
	if got := (&Meter{ObserveTimeout: time.Second}).ObserveTimeoutOrDefault(); got != time.Second {
		t.Errorf("configured = %s", got)
	}
}

func TestMeter_CallCaps(t *testing.T) {
	chat, dec, window := (&Meter{}).CallCaps()
	if chat != DefaultMaxChatCallsPerQuestion || dec != DefaultMaxDecisionCallsPerQuestion || window != DefaultQuestionWindow {
		t.Errorf("defaults: %d %d %s", chat, dec, window)
	}
	chat, dec, window = (&Meter{MaxChatCalls: 2, MaxDecisionCalls: 3, QuestionWindow: time.Minute}).CallCaps()
	if chat != 2 || dec != 3 || window != time.Minute {
		t.Errorf("configured: %d %d %s", chat, dec, window)
	}
}

func TestQuestionKey(t *testing.T) {
	const id = "0b9a6d8e-1c1f-4c58-9a3b-1c4a3f0b7e11"
	if got, want := QuestionKey("u1", "p", id, "ignored"), "i-"+id; got != want {
		t.Errorf("a valid interaction ID is the key: got %q, want %q", got, want)
	}
	if got := QuestionKey("u1", "p", strings.ToUpper(id), "ignored"); got != "i-"+id {
		t.Errorf("the key is the canonical form of the ID: got %q", got)
	}

	// With no usable ID the key is a digest of the user, the product and the text.
	a := QuestionKey("u1", "p", "", "how many orders?")
	if !strings.HasPrefix(a, "d-") || len(a) != 2+64 {
		t.Fatalf("digest key = %q", a)
	}
	if strings.Contains(a, "orders") {
		t.Errorf("the key must not carry the text: %q", a)
	}
	if QuestionKey("u1", "p", "not-a-uuid", "how many orders?") != a {
		t.Error("an ID that is not a UUID is ignored")
	}
	for name, other := range map[string]string{
		"another user":    QuestionKey("u2", "p", "", "how many orders?"),
		"another product": QuestionKey("u1", "q", "", "how many orders?"),
		"another text":    QuestionKey("u1", "p", "", "how many orders"),
	} {
		if other == a {
			t.Errorf("%s must give another key", name)
		}
	}
	// The parts are length-prefixed: moving a character between them changes the key.
	if QuestionKey("u1", "pq", "", "x") == QuestionKey("u1p", "q", "", "x") {
		t.Error("user and product must not run together")
	}
	if QuestionKey("u1", "p", "", "") == "" {
		t.Error("an empty text still has a key")
	}
}

func TestPeriod(t *testing.T) {
	for _, tc := range []struct {
		now          time.Time
		id           string
		resets       time.Time
		resetsNaming string
	}{
		{time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC), "2026-10", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), "mid month"},
		{time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), "2026-12", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "year end"},
		{time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), "2026-11", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "first instant"},
		// The month is the UTC month, whatever zone the clock is in.
		{time.Date(2026, 11, 1, 1, 0, 0, 0, time.FixedZone("x", 2*3600)), "2026-10", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), "zone"},
	} {
		if got := PeriodID(tc.now); got != tc.id {
			t.Errorf("%s: PeriodID = %q, want %q", tc.resetsNaming, got, tc.id)
		}
		if got := PeriodResetsAt(tc.now); !got.Equal(tc.resets) {
			t.Errorf("%s: PeriodResetsAt = %v, want %v", tc.resetsNaming, got, tc.resets)
		}
	}
}

func TestDayResetsAt(t *testing.T) {
	if got, want := DayResetsAt(time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("DayResetsAt = %v, want %v", got, want)
	}
}
