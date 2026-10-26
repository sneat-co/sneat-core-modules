// Package dbo4aigateway holds the persisted shape of AI usage records.
package dbo4aigateway

import (
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/aigateway"
	"github.com/strongo/validation"
)

// UsageDbo is one recorded AI completion: token usage and computed cost,
// attributed to a product and, where known, a user and space. Records are
// append-only — one row per call in the ext/aigateway/usage collection. Per
// product / per user / per day rollups are derived by query over these rows.
type UsageDbo struct {
	Provider              aigateway.ProviderID           `json:"provider,omitempty" firestore:"provider,omitempty"`
	Resource              aigateway.InferenceAttribution `json:"resource,omitempty" firestore:"resource,omitempty"`
	CostKind              aigateway.CostKind             `json:"costKind,omitempty" firestore:"costKind,omitempty"`
	TariffRevision        string                         `json:"tariffRevision,omitempty" firestore:"tariffRevision,omitempty"`
	CacheReadInputTokens  int64                          `json:"cacheReadInputTokens,omitempty" firestore:"cacheReadInputTokens,omitempty"`
	CacheWriteInputTokens int64                          `json:"cacheWriteInputTokens,omitempty" firestore:"cacheWriteInputTokens,omitempty"`
	Product               string                         `json:"product" firestore:"product"`
	UserID                string                         `json:"userID,omitempty" firestore:"userID,omitempty"`
	SpaceID               string                         `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`
	Purpose               string                         `json:"purpose,omitempty" firestore:"purpose,omitempty"`
	Model                 string                         `json:"model" firestore:"model"`
	InputTokens           int64                          `json:"inputTokens" firestore:"inputTokens"`
	OutputTokens          int64                          `json:"outputTokens" firestore:"outputTokens"`
	CostMicroUSD          int64                          `json:"costMicroUSD" firestore:"costMicroUSD"`
	At                    time.Time                      `json:"at" firestore:"at"`
}

// Validate reports whether the record is well-formed enough to persist.
func (v *UsageDbo) Validate() error {
	if strings.TrimSpace(v.Product) == "" {
		return validation.NewErrRecordIsMissingRequiredField("product")
	}
	if strings.TrimSpace(v.Model) == "" {
		return validation.NewErrRecordIsMissingRequiredField("model")
	}
	if v.InputTokens < 0 {
		return validation.NewErrBadRecordFieldValue("inputTokens", "must not be negative")
	}
	if v.OutputTokens < 0 {
		return validation.NewErrBadRecordFieldValue("outputTokens", "must not be negative")
	}
	if v.CacheReadInputTokens < 0 || v.CacheWriteInputTokens < 0 || v.CacheReadInputTokens > v.InputTokens || v.CacheWriteInputTokens > v.InputTokens-v.CacheReadInputTokens {
		return validation.NewErrBadRecordFieldValue("cacheTokens", "must be nonnegative and included in inputTokens")
	}
	if v.CostMicroUSD < 0 {
		return validation.NewErrBadRecordFieldValue("costMicroUSD", "must not be negative")
	}
	if v.At.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("at")
	}
	return nil
}
