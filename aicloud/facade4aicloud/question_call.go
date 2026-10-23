// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

func admissionIntent(req aicloud.AdmitRequest) dbo4aicloud.AdmissionIntent {
	intent := dbo4aicloud.AdmissionIntent{
		Kind: string(req.Kind), Weight: req.Weight, Limit: req.Limit,
		AuthorityScopeID: req.AuthorityScopeID,
		DailyLimit:       req.DailyLimit, MaxChatCalls: req.MaxChatCalls,
		MaxDecisionCalls: req.MaxDecisionCalls, WindowNanos: int64(req.Window),
		Enforce: req.Enforce, ResetsAt: req.ResetsAt.UTC(),
		MoneyRequired: req.RequireMoney,
		Prepared:      preparedIntent(req.Prepared),
	}
	if req.Free != nil {
		intent.Free, intent.FreeFirstMonth, intent.FreeLaterMonths = true, req.Free.FirstMonth, req.Free.LaterMonths
	}
	return intent
}

// sameAdmissionIntent compares every supplied counter path and policy value.
// Generation is checked against the question record by the caller.
func sameAdmissionIntent(call *dbo4aicloud.QuestionCallDbo, req aicloud.AdmitRequest) (bool, error) {
	countPath, err := counterPath(req.CountKey)
	if err != nil {
		return false, err
	}
	// A day record has this one fixed, string-ID segment. Unlike a host-supplied
	// counter key it cannot have an unsupported key component.
	dayPath := []dbo4aicloud.CounterSegment{{
		Collection: dbo4aicloud.QuestionDayCollection,
		ID:         dbo4aicloud.DocID(req.Product, req.UserID, dayKey(req.Now)),
	}}
	var moneyPaths []dbo4aicloud.CounterPath
	for _, key := range req.MoneyCounterKeys {
		path, err := counterPath(key)
		if err != nil {
			return false, err
		}
		moneyPaths = append(moneyPaths, dbo4aicloud.CounterPath{Segments: path})
	}
	paidSame, err := samePaidIntent(call, req)
	if err != nil {
		return false, err
	}
	freeSame, err := sameFreeIntent(call, req)
	if err != nil {
		return false, err
	}
	return paidSame && freeSame && reflect.DeepEqual(call.Intent, admissionIntent(req)) && call.AdmittedAt.Equal(req.Now.UTC()) &&
		reflect.DeepEqual(call.CountCounter, countPath) && reflect.DeepEqual(call.DayCounter, dayPath) &&
		reflect.DeepEqual(call.MoneyCounters, moneyPaths), nil
}

func newCallRecord(id string) record.Record {
	return record.NewRecordWithData(record.NewKeyWithID(dbo4aicloud.QuestionCallCollection, id), &dbo4aicloud.QuestionCallDbo{})
}

func counterPath(key *record.Key) ([]dbo4aicloud.CounterSegment, error) {
	if key == nil {
		return nil, errors.New("aicloud: missing counter key")
	}
	var reversed []dbo4aicloud.CounterSegment
	for k := key; k != nil; k = k.Parent() {
		id, ok := k.ID.(string)
		if !ok || id == "" || k.Collection() == "" {
			return nil, fmt.Errorf("aicloud: counter key has an unsupported component")
		}
		reversed = append(reversed, dbo4aicloud.CounterSegment{Collection: k.Collection(), ID: id})
	}
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	return reversed, nil
}

// keyFromPath accepts only a path from a validated QuestionCallDbo.
func keyFromPath(path []dbo4aicloud.CounterSegment) *record.Key {
	var key *record.Key
	for _, segment := range path {
		key = record.NewKeyWithParentAndID(key, segment.Collection, segment.ID)
	}
	return key
}

func admissionCall(req aicloud.AdmitRequest, q record.Record, generation int, count, day *record.Key, weight int64, first bool, free ...*freeAdmission) (*dbo4aicloud.QuestionCallDbo, error) {
	countPath, err := counterPath(count)
	if err != nil {
		return nil, err
	}
	dayPath, err := counterPath(day)
	if err != nil {
		return nil, err
	}
	call := &dbo4aicloud.QuestionCallDbo{
		V: dbo4aicloud.CallVersion, CallID: req.CallID,
		GenerationID: fmt.Sprintf("%s:%d", q.Key().ID, generation), Generation: generation,
		QuestionID: fmt.Sprint(q.Key().ID), Product: req.Product, UserID: req.UserID,
		AccountID: req.AccountID, AdmissionPeriodID: req.PeriodID, AdmittedAt: req.Now.UTC(),
		CountCounter: countPath, DayCounter: dayPath, WeightAdded: weight, QuestionAdded: first,
		Intent: admissionIntent(req),
	}
	for _, key := range req.MoneyCounterKeys {
		path, err := counterPath(key)
		if err != nil {
			return nil, err
		}
		call.MoneyCounters = append(call.MoneyCounters, dbo4aicloud.CounterPath{Segments: path})
	}
	if req.RequireMoney {
		if req.FreeMoney != nil {
			settings, err := counterPath(req.FreeMoney.SettingsKey)
			if err != nil {
				return nil, err
			}
			// The version is filled from the settings read in the admission TX.
			call.FreeMoney = &dbo4aicloud.CallFreeMoney{
				Settings: settings, ModelID: req.FreeMoney.ModelID, BoundID: req.FreeMoney.BoundID,
				MaxMicroEUR: req.FreeMoney.MaxMicroEUR, State: "reserved",
			}
		} else if req.PaidMoney == nil {
			return nil, aicloud.ErrPaidBasisUnresolved
		} else {
			fence, err := counterPath(req.PaidMoney.FenceKey)
			if err != nil {
				return nil, err
			}
			call.PaidMoney = &dbo4aicloud.CallPaidMoney{
				Fence: fence, Mode: req.PaidMoney.Mode, ModelID: req.PaidMoney.ModelID,
				BoundID: req.PaidMoney.BoundID, BasisRevision: req.PaidMoney.BasisRevision,
				MaxMicroEUR: req.PaidMoney.MaxMicroEUR, State: "reserved",
			}
		}
	}
	if call.FreeMoney != nil {
		if len(free) == 0 || free[0] == nil {
			return nil, aicloud.ErrFreeMoneyUnresolved
		}
		call.FreeMoney.SettingsRevision = free[0].settings.Revision
	}
	return call, call.Validate()
}
