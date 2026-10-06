package dbo4aicloud

import "github.com/strongo/validation"

// These server-only records intentionally do not select production paths.
const FreeMoneyVersion = 1

type FreeMoneySettingsDbo struct {
	V              int    `json:"v" firestore:"v"`
	Product        string `json:"product" firestore:"product"`
	Revision       int64  `json:"revision" firestore:"revision"`
	FirstMicroEUR  int64  `json:"firstMicroEUR" firestore:"firstMicroEUR"`
	LaterMicroEUR  int64  `json:"laterMicroEUR" firestore:"laterMicroEUR"`
	GlobalMicroEUR int64  `json:"globalMicroEUR" firestore:"globalMicroEUR"`
}

func (v *FreeMoneySettingsDbo) Validate() error {
	if v.V != FreeMoneyVersion || v.Product == "" || v.Revision < 1 ||
		v.FirstMicroEUR < 0 || v.LaterMicroEUR < 0 || v.GlobalMicroEUR < 0 {
		return validation.NewErrBadRecordFieldValue("freeMoneySettings", "invalid settings")
	}
	return nil
}

type FreeMoneyMonthDbo struct {
	V                   int    `json:"v" firestore:"v"`
	Scope               string `json:"scope" firestore:"scope"` // person or global
	Product             string `json:"product" firestore:"product"`
	UserID              string `json:"userId,omitempty" firestore:"userId,omitempty"`
	PeriodID            string `json:"periodId" firestore:"periodId"`
	SettledMicroEUR     int64  `json:"settledMicroEUR" firestore:"settledMicroEUR"`
	OutstandingMicroEUR int64  `json:"outstandingMicroEUR" firestore:"outstandingMicroEUR"`
	Frozen              bool   `json:"frozen" firestore:"frozen"`
}

func (v *FreeMoneyMonthDbo) Validate() error {
	if v.V != FreeMoneyVersion || v.Product == "" || v.PeriodID == "" ||
		v.SettledMicroEUR < 0 || v.OutstandingMicroEUR < 0 ||
		(v.Scope != "person" && v.Scope != "global") ||
		(v.Scope == "person" && v.UserID == "") || (v.Scope == "global" && v.UserID != "") {
		return validation.NewErrBadRecordFieldValue("freeMoneyMonth", "invalid month counter")
	}
	return nil
}
