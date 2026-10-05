// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"errors"
	"fmt"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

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

func admissionCall(req aicloud.AdmitRequest, q record.Record, generation int, count, day *record.Key, weight int64, first bool) (*dbo4aicloud.QuestionCallDbo, error) {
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
	}
	for _, key := range req.MoneyCounterKeys {
		path, err := counterPath(key)
		if err != nil {
			return nil, err
		}
		call.MoneyCounters = append(call.MoneyCounters, path)
	}
	return call, call.Validate()
}
