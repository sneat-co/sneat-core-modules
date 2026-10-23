// Copyright 2026 Sneat.app

package dbo4aicloud

import "github.com/strongo/validation"

// These shapes deliberately select no production collection or security rule.
// The first PL-06b slice exercises them only at keys supplied by in-memory fakes.
const PaidMoneyVersion = 1

type PaidMoneyFenceDbo struct {
	V               int    `json:"v" firestore:"v"`
	Mode            string `json:"mode" firestore:"mode"`
	AccountID       string `json:"accountId" firestore:"accountId"`
	IngestEpoch     int64  `json:"ingestEpoch" firestore:"ingestEpoch"`
	ReconciledEpoch int64  `json:"reconciledEpoch" firestore:"reconciledEpoch"`
	Unresolved      bool   `json:"unresolved" firestore:"unresolved"`
}

func (v *PaidMoneyFenceDbo) Validate() error {
	if v.V != PaidMoneyVersion || v.Mode == "" || v.AccountID == "" || v.IngestEpoch < 0 ||
		v.ReconciledEpoch < 0 || v.ReconciledEpoch > v.IngestEpoch {
		return validation.NewErrBadRecordFieldValue("paidMoneyFence", "invalid basis fence")
	}
	return nil
}

type PaidMoneyMonthDbo struct {
	V                   int    `json:"v" firestore:"v"`
	Mode                string `json:"mode" firestore:"mode"`
	AccountID           string `json:"accountId" firestore:"accountId"`
	PeriodID            string `json:"periodId" firestore:"periodId"`
	BasisRevision       int64  `json:"basisRevision" firestore:"basisRevision"`
	BasisMicroEUR       int64  `json:"basisMicroEUR" firestore:"basisMicroEUR"`
	SettledMicroEUR     int64  `json:"settledMicroEUR" firestore:"settledMicroEUR"`
	OutstandingMicroEUR int64  `json:"outstandingMicroEUR" firestore:"outstandingMicroEUR"`
	Frozen              bool   `json:"frozen" firestore:"frozen"`
}

func (v *PaidMoneyMonthDbo) Validate() error {
	if v.V != PaidMoneyVersion || v.Mode == "" || v.AccountID == "" || v.PeriodID == "" ||
		v.BasisRevision < 1 || v.BasisMicroEUR < 0 || v.SettledMicroEUR < 0 || v.OutstandingMicroEUR < 0 {
		return validation.NewErrBadRecordFieldValue("paidMoneyMonth", "invalid month counter")
	}
	return nil
}
