// Copyright 2026 Sneat.app

// Package dbo4aicloud holds the persisted shape of AI cloud daily allowance
// counters.
package dbo4aicloud

import (
	"strings"
	"time"

	"github.com/strongo/validation"
)

// Collection is the top-level Firestore collection of daily allowance
// counters. One document per (product, user, day).
const Collection = "aiCloudAllowance"

// AllowanceDbo is one user's token usage counter for one product on one UTC
// calendar day. The document ID is DocID(product, userID, day) so a
// transactional get-then-set on the same key is the whole concurrency story
// (see facade4aicloud) — no secondary index or query is needed to enforce
// the allowance.
type AllowanceDbo struct {
	Product     string    `json:"product" firestore:"product"`
	UserID      string    `json:"userID" firestore:"userID"`
	Day         string    `json:"day" firestore:"day"` // "2006-01-02", UTC
	TokensUsed  int64     `json:"tokensUsed" firestore:"tokensUsed"`
	RequestsAll int64     `json:"requestsCount" firestore:"requestsCount"`
	UpdatedAt   time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// DocID is the deterministic document ID for (product, userID, day).
func DocID(product, userID, day string) string {
	return product + "_" + userID + "_" + day
}

// Validate reports whether the record is well-formed enough to persist.
func (v *AllowanceDbo) Validate() error {
	if strings.TrimSpace(v.Product) == "" {
		return validation.NewErrRecordIsMissingRequiredField("product")
	}
	if strings.TrimSpace(v.UserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID")
	}
	if strings.TrimSpace(v.Day) == "" {
		return validation.NewErrRecordIsMissingRequiredField("day")
	}
	if v.TokensUsed < 0 {
		return validation.NewErrBadRecordFieldValue("tokensUsed", "must not be negative")
	}
	return nil
}
