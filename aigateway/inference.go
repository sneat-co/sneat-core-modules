package aigateway

import "time"

// ProviderID is the endpoint identity, independent of model aliases returned
// by the vendor. Product hosts select an allowlisted endpoint, never a browser URL.
type ProviderID string

const (
	ProviderAnthropic ProviderID = "anthropic"
	ProviderDeepSeek  ProviderID = "deepseek"
)

// InferenceAttribution joins an individual attempt to the owning resources.
// These fields describe provenance; they do not grant authorization.
type InferenceAttribution struct {
	AccountID      string `json:"accountID,omitempty" firestore:"accountID,omitempty"`
	AppID          string `json:"appID,omitempty" firestore:"appID,omitempty"`
	ConversationID string `json:"conversationID,omitempty" firestore:"conversationID,omitempty"`
	TurnID         string `json:"turnID,omitempty" firestore:"turnID,omitempty"`
	OperationID    string `json:"operationID,omitempty" firestore:"operationID,omitempty"`
	AttemptID      string `json:"attemptID,omitempty" firestore:"attemptID,omitempty"`
	ResourceType   string `json:"resourceType,omitempty" firestore:"resourceType,omitempty"`
	ResourceID     string `json:"resourceID,omitempty" firestore:"resourceID,omitempty"`
}

// Attempt is a reusable telemetry DTO. The product persists it on every
// terminal/ambiguous outcome, even when the completion gateway returns an error.
// FailureCode is a sanitized application code, never a raw provider error/body.
// Unknown usage/cost must remain unknown; retries get distinct AttemptIDs.
type Attempt struct {
	Attribution InferenceAttribution `json:"attribution" firestore:"attribution"`
	Provider    ProviderID           `json:"provider" firestore:"provider"`
	Model       string               `json:"model" firestore:"model"`
	Usage       Usage                `json:"usage" firestore:"usage"`
	UsageKnown  bool                 `json:"usageKnown" firestore:"usageKnown"`
	Cost        Cost                 `json:"cost" firestore:"cost"`
	StartedAt   time.Time            `json:"startedAt" firestore:"startedAt"`
	FinishedAt  time.Time            `json:"finishedAt" firestore:"finishedAt"`
	FailureCode string               `json:"failureCode,omitempty" firestore:"failureCode,omitempty"`
	Ambiguous   bool                 `json:"ambiguous,omitempty" firestore:"ambiguous,omitempty"`
}

func mergeInferenceAttribution(base, explicit InferenceAttribution) InferenceAttribution {
	dst := []*string{&base.AccountID, &base.AppID, &base.ConversationID, &base.TurnID, &base.OperationID, &base.AttemptID, &base.ResourceType, &base.ResourceID}
	src := []string{explicit.AccountID, explicit.AppID, explicit.ConversationID, explicit.TurnID, explicit.OperationID, explicit.AttemptID, explicit.ResourceType, explicit.ResourceID}
	for i, v := range src {
		if v != "" {
			*dst[i] = v
		}
	}
	return base
}
