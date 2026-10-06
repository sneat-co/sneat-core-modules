package dbo4aicloud

import "testing"

func TestFreeMoneyRecordsValidateCorruption(t *testing.T) {
	settings := FreeMoneySettingsDbo{V: FreeMoneyVersion, Product: "p", Revision: 1, FirstMicroEUR: 10, LaterMicroEUR: 5, GlobalMicroEUR: 100}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	settings.FirstMicroEUR = -1
	if err := settings.Validate(); err == nil {
		t.Fatal("negative setting accepted")
	}
	month := FreeMoneyMonthDbo{V: FreeMoneyVersion, Scope: "person", Product: "p", UserID: "u", PeriodID: "2026-10"}
	if err := month.Validate(); err != nil {
		t.Fatal(err)
	}
	month.OutstandingMicroEUR = -1
	if err := month.Validate(); err == nil {
		t.Fatal("corrupt personal counter accepted")
	}
	month = FreeMoneyMonthDbo{V: FreeMoneyVersion, Scope: "global", Product: "p", PeriodID: "2026-10"}
	if err := month.Validate(); err != nil {
		t.Fatal(err)
	}
	month.UserID = "wrong"
	if err := month.Validate(); err == nil {
		t.Fatal("corrupt global counter accepted")
	}
}
