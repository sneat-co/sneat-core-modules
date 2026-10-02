// Copyright 2026 Sneat.app

package telemetry

import "github.com/strongo/aichat/ai/cloudproto"

// DetectionPayload is the JSON payload of a "detection" event, written by the
// decision endpoint. Like every event it is content-free: counts, flags and
// bounded identifiers, never the question or a candidate's name.
type DetectionPayload struct {
	// Steps are the engines the decision chain tried, in order, one per attempt.
	Steps  []cloudproto.DetectionStep `json:"steps"`
	Action string                     `json:"action,omitempty"`
	Domain string                     `json:"domain,omitempty"`
	// UserMessageChars and UserMessageWords measure the question; its text is
	// never recorded.
	UserMessageChars int `json:"user_message_chars"`
	UserMessageWords int `json:"user_message_words"`
	// CandidatesBefore is how many options the request offered (the taxonomy's
	// module/intent pairs; a module with no intents counts once). CandidatesAfter
	// is how many remain after the decision: 1 when the chain decided, and
	// CandidatesBefore when it did not (nothing was narrowed).
	CandidatesBefore int `json:"candidates_before"`
	CandidatesAfter  int `json:"candidates_after"`
	// CacheHit is true when the decision cache answered and no engine ran.
	CacheHit bool `json:"cache_hit"`
}
