// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"testing"
)

type unmarkedQuestionStore struct{ QuestionStore }

type markedQuestionStore struct {
	QuestionStore
	required bool
}

func (s markedQuestionStore) RequiresAdmissionAuthority() bool { return s.required }

func TestRequiresAdmissionAuthority(t *testing.T) {
	for name, tc := range map[string]struct {
		store QuestionStore
		want  bool
	}{
		"nil store":                   {nil, false},
		"legacy store without marker": {unmarkedQuestionStore{}, false},
		"marker says not required":    {markedQuestionStore{required: false}, false},
		"marker says required":        {markedQuestionStore{required: true}, true},
	} {
		if got := RequiresAdmissionAuthority(tc.store); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestValidAdmissionIdentity(t *testing.T) {
	for value, want := range map[string]bool{
		"":             false,
		"user-1":       true,
		"acct_9:x/y":   true,
		"has space":    false,
		"tab\there":    false,
		"new\nline":    false,
		"bell\a":       false,
		" nbsp":        false,
		"bad\xffbytes": false,
		"unicode-é":    true,
	} {
		if got := ValidAdmissionIdentity(value); got != want {
			t.Errorf("ValidAdmissionIdentity(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestMeterValidateRequiresAdmissionAuthorityStore(t *testing.T) {
	meter := &Meter{Mode: MeterEnforce, RequireAuthority: true, Store: unmarkedQuestionStore{}}
	if err := meter.Validate(); !errors.Is(err, ErrAdmissionAuthority) {
		t.Fatalf("store without authority: %v", err)
	}
	meter.Store = markedQuestionStore{required: false}
	if err := meter.Validate(); !errors.Is(err, ErrAdmissionAuthority) {
		t.Fatalf("store that opts out of authority: %v", err)
	}
}

func TestMoneyGuardFuncsDelegateToTheirFunction(t *testing.T) {
	ctx := context.Background()
	input := MoneyGuardInput{Product: "p", UserID: "u", CallID: "call-1"}
	paid := &PaidMoneyRequest{}
	var gotPaid MoneyGuardInput
	req, err := MoneyGuardFunc(func(_ context.Context, in MoneyGuardInput) (*PaidMoneyRequest, error) {
		gotPaid = in
		return paid, nil
	}).PrepareAdmission(ctx, input)
	if err != nil || req != paid || gotPaid.CallID != "call-1" || gotPaid.Product != "p" {
		t.Fatalf("paid: req=%v err=%v input=%+v", req, err, gotPaid)
	}
	boom := errors.New("free guard failed")
	free, err := FreeMoneyGuardFunc(func(_ context.Context, in MoneyGuardInput) (*FreeMoneyRequest, error) {
		return nil, boom
	}).PrepareFreeAdmission(ctx, input)
	if free != nil || !errors.Is(err, boom) {
		t.Fatalf("free: req=%v err=%v", free, err)
	}
}
