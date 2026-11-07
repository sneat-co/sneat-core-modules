// Copyright 2026 Sneat.app

package telemetry

import (
	"encoding/json/v2"
	"testing"

	"github.com/strongo/aichat/ai/cloudproto"
)

// The field names are the BigQuery contract: pin them.
func TestDetectionPayload_wireNames(t *testing.T) {
	b, err := json.Marshal(DetectionPayload{
		Steps:  []cloudproto.DetectionStep{{Method: "jev", Detector: "jev", Result: "decided"}},
		Action: "act", Domain: "dom", UserMessageChars: 12, UserMessageWords: 3,
		CandidatesBefore: 11, CandidatesAfter: 1, CacheHit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"steps", "action", "domain", "user_message_chars", "user_message_words", "candidates_before", "candidates_after", "cache_hit"} {
		if _, ok := got[name]; !ok {
			t.Errorf("payload has no %q: %s", name, b)
		}
	}
	if got["candidates_before"].(float64) != 11 || got["candidates_after"].(float64) != 1 || got["cache_hit"] != true {
		t.Errorf("values: %s", b)
	}
	// Zero values are written, not omitted: an absent flag would read as "unknown".
	b, _ = json.Marshal(DetectionPayload{})
	_ = json.Unmarshal(b, &got)
	for _, name := range []string{"candidates_before", "candidates_after", "cache_hit"} {
		if _, ok := got[name]; !ok {
			t.Errorf("zero payload omits %q: %s", name, b)
		}
	}
}
