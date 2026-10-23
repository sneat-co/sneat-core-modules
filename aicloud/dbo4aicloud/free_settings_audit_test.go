// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"math"
	"testing"
	"time"
)

func TestFreeSettingsAuditValidation(t *testing.T) {
	good := FreeSettingsAuditDbo{
		V: FreeSettingsAuditVersion, OperationID: "00000000-0000-4000-8000-000000000001",
		Intent: "create", Mode: "test", Product: "datatug", ActorID: "verified",
		At: time.Date(2026, 10, 6, 8, 9, 10, 123456000, time.UTC), CommittedRevision: 1,
		Digest:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		RecordDigest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	if (*FreeSettingsAuditDbo)(nil).Validate() == nil {
		t.Fatal("nil audit accepted")
	}
	bad := good
	bad.At = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if bad.Validate() == nil {
		t.Fatal("unserializable time accepted")
	}
	bad = good
	bad.Previous.FirstMicroEUR = 1
	if bad.Validate() == nil {
		t.Fatal("creation with previous values accepted")
	}
	bad = good
	bad.Intent = "update"
	if bad.Validate() == nil {
		t.Fatal("update with zero expected revision accepted")
	}
	bad = good
	bad.Intent, bad.ExpectedRevision, bad.CommittedRevision = "update", math.MaxInt64, math.MinInt64
	if bad.Validate() == nil {
		t.Fatal("overflowed revision accepted")
	}
	if !(FreeSettingsAmounts{}).Valid() || (FreeSettingsAmounts{LaterMicroEUR: -1}).Valid() {
		t.Fatal("amount validity")
	}
}
