// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
)

// A decision call carries no prepared chat body, so its money intents reach the
// store's own validators without the prepared-identity snapshot refusing first.
func asDecisionCall(r *aicloud.AdmitRequest) {
	r.Kind, r.Prepared = aicloud.CallDecision, nil
}

func TestPaidRequestValidatorRefusesMalformedIntentOnDecisionCall(t *testing.T) {
	bad := record.NewKeyWithID("bad", 42)
	for name, tc := range map[string]struct {
		mutate func(*aicloud.AdmitRequest)
		want   string
	}{
		"paid intent without required guard": {func(r *aicloud.AdmitRequest) { r.RequireMoney = false }, "paid money intent without required guard"},
		"paid intent beside a free intent": {func(r *aicloud.AdmitRequest) {
			r.FreeMoney = &aicloud.FreeMoneyRequest{}
		}, "paid money intent without required guard"},
		"unsupported counter key": {func(r *aicloud.AdmitRequest) { r.PaidMoney.CounterKey = bad }, "unsupported component"},
		"unsupported reference key": {func(r *aicloud.AdmitRequest) {
			r.MoneyCounterKeys[0] = bad
		}, "unsupported component"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedPaidMonth(f, "2026-10", 200, 0, 0)
			req := paidRequest("u1", "k1", "decision-call", 20)
			asDecisionCall(&req)
			tc.mutate(&req)
			res, err := f.s.Admit(f.ctx, req)
			if err == nil || res.Admitted || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("admitted=%v err=%v, want refusal mentioning %q", res.Admitted, err, tc.want)
			}
			if _, found := f.call("decision-call"); found {
				t.Fatal("refused call persisted")
			}
			if got := paidMonth(f, "2026-10"); got.OutstandingMicroEUR != 0 {
				t.Fatalf("refused call changed money: %+v", got)
			}
		})
	}
}

func TestFreeRequestValidatorRefusesMalformedIntentOnDecisionCall(t *testing.T) {
	bad := record.NewKeyWithID("bad", 42)
	for name, tc := range map[string]struct {
		mutate func(*aicloud.AdmitRequest)
		want   string
	}{
		"free intent without required guard": {func(r *aicloud.AdmitRequest) { r.RequireMoney = false }, "incompatible money intents"},
		"unsupported settings key":           {func(r *aicloud.AdmitRequest) { r.FreeMoney.SettingsKey = bad }, "unsupported component"},
		"unsupported person key":             {func(r *aicloud.AdmitRequest) { r.FreeMoney.PersonCounterKey = bad }, "unsupported component"},
		"unsupported global key":             {func(r *aicloud.AdmitRequest) { r.FreeMoney.GlobalCounterKey = bad }, "unsupported component"},
		"unsupported reference key":          {func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[1] = bad }, "unsupported component"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			req := freeMoneyRequest("u1", "q", "decision-call", 20)
			asDecisionCall(&req)
			tc.mutate(&req)
			res, err := f.s.Admit(f.ctx, req)
			if err == nil || res.Admitted || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("admitted=%v err=%v, want refusal mentioning %q", res.Admitted, err, tc.want)
			}
			if _, found := f.call("decision-call"); found {
				t.Fatal("refused call persisted")
			}
		})
	}
}

type valueAdmissionAuthority struct{}

func (valueAdmissionAuthority) AuthorizeAIAdmission(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error {
	return nil
}

func TestAuthorizedStoreAcceptsStructValuedAuthority(t *testing.T) {
	store, err := NewAuthorizedQuestionStore(nil, valueAdmissionAuthority{}, time.Now)
	if err != nil || store == nil || !store.RequiresAdmissionAuthority() {
		t.Fatalf("struct-valued authority refused: store=%v err=%v", store, err)
	}
}

func TestAuthorizedStoreWithoutClockOrAuthorityRefusesEveryAdmission(t *testing.T) {
	for name, store := range map[string]*QuestionStore{
		"no authority": {authorityRequired: true, authorityNow: time.Now},
		"no clock":     {authorityRequired: true, authority: valueAdmissionAuthority{}},
	} {
		if err := store.validateAuthorityRequest(authorityReq()); !errors.Is(err, aicloud.ErrAdmissionAuthority) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (&QuestionStore{}).validateAuthorityRequest(authorityReq()); err != nil {
		t.Errorf("legacy store refused: %v", err)
	}
}
