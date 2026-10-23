// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"strings"
	"time"

	"github.com/strongo/validation"
)

// DecisionCacheCollection is the top-level Firestore collection of cached
// decisions, beside Collection (the daily allowance counters): both are
// platform records, not space-bounded data. The
// document ID is the cache key, a hex SHA-256 (see aicloud.CachingProvider).
//
// Operations: enable a Firestore TTL policy on the `expiresAt` field of this
// collection so expired entries are deleted. The TTL sweep is lazy (it can
// lag by a day or more), so the reader also checks `expiresAt` itself.
const DecisionCacheCollection = "aiCloudDecisionCache"

// DecisionCacheDbo is one cached decision. It holds no question text: the key
// is a hash, and the decision is the engine's answer over the taxonomy.
type DecisionCacheDbo struct {
	Product string `json:"product" firestore:"product"`
	Engine  string `json:"engine" firestore:"engine"`
	Model   string `json:"model,omitempty" firestore:"model,omitempty"`
	// Decision is the JSON form of decision.Decision. Stored as text so the
	// shape is the wire form and not a second, Firestore-tagged copy of it.
	Decision  string    `json:"decision" firestore:"decision"`
	CreatedAt time.Time `json:"createdAt" firestore:"createdAt"`
	LastHitAt time.Time `json:"lastHitAt" firestore:"lastHitAt"`
	ExpiresAt time.Time `json:"expiresAt" firestore:"expiresAt"`
	HitCount  int64     `json:"hitCount" firestore:"hitCount"`
}

// Validate reports whether the record is well-formed enough to persist.
func (v *DecisionCacheDbo) Validate() error {
	if strings.TrimSpace(v.Product) == "" {
		return validation.NewErrRecordIsMissingRequiredField("product")
	}
	if strings.TrimSpace(v.Engine) == "" {
		return validation.NewErrRecordIsMissingRequiredField("engine")
	}
	if strings.TrimSpace(v.Decision) == "" {
		return validation.NewErrRecordIsMissingRequiredField("decision")
	}
	if v.ExpiresAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("expiresAt")
	}
	if v.HitCount < 0 {
		return validation.NewErrBadRecordFieldValue("hitCount", "must not be negative")
	}
	return nil
}
