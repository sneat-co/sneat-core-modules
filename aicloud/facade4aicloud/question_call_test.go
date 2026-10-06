// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"testing"

	"github.com/dal-go/record"
)

func TestCounterReferenceRoundTripAndInvalidPaths(t *testing.T) {
	want := countKeyOf("a1", "2026-10")
	path, err := counterPath(want)
	if err != nil {
		t.Fatal(err)
	}
	got := keyFromPath(path)
	if got.String() != want.String() {
		t.Fatalf("counter path changed: %v", got)
	}
	if _, err = counterPath(nil); err == nil {
		t.Fatal("nil counter key accepted")
	}
	if _, err = counterPath(record.NewKeyWithID("usage", 1)); err == nil {
		t.Fatal("numeric counter ID changed type")
	}
}

func TestAdmissionCallRefusesUnpersistableCounters(t *testing.T) {
	req := admitReq("u1", "k1")
	req.CallID = "call-1"
	q := newQuestionRecord(req.Product, req.UserID, req.Key)
	day := newDayRecord(req.Product, req.UserID, dayKey(req.Now)).Key()
	if _, err := admissionCall(req, q, 1, nil, day, 1, true); err == nil {
		t.Fatal("missing count reference accepted")
	}
	if _, err := admissionCall(req, q, 1, req.CountKey, nil, 1, true); err == nil {
		t.Fatal("missing day reference accepted")
	}
	req.MoneyCounterKeys = []*record.Key{nil}
	if _, err := admissionCall(req, q, 1, req.CountKey, day, 1, true); err == nil {
		t.Fatal("missing money reference accepted")
	}
}
