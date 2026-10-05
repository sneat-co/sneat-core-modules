package dbo4aicloud

import "testing"

func TestPaidMoneyRecordValidation(t *testing.T) {
	fence := PaidMoneyFenceDbo{V: PaidMoneyVersion, Mode: "fake", AccountID: "payer", IngestEpoch: 2, ReconciledEpoch: 2}
	if err := fence.Validate(); err != nil {
		t.Fatal(err)
	}
	fence.ReconciledEpoch = 3
	if err := fence.Validate(); err == nil {
		t.Fatal("future reconciliation accepted")
	}
	month := PaidMoneyMonthDbo{V: PaidMoneyVersion, Mode: "fake", AccountID: "payer", PeriodID: "2026-10", BasisRevision: 1}
	if err := month.Validate(); err != nil {
		t.Fatal(err)
	}
	month.OutstandingMicroEUR = -1
	if err := month.Validate(); err == nil {
		t.Fatal("negative liability accepted")
	}
}
