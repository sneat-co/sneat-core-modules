// Copyright 2026 Sneat.app

package aicloud

import (
	"testing"
	"time"
)

func TestDayKey(t *testing.T) {
	got := dayKey(time.Date(2026, 9, 24, 23, 59, 0, 0, time.UTC))
	if got != "2026-09-24" {
		t.Errorf("dayKey = %q, want 2026-09-24", got)
	}
	// A non-UTC instant is normalised to UTC before formatting.
	tz := time.FixedZone("UTC-5", -5*60*60)
	got = dayKey(time.Date(2026, 9, 24, 20, 0, 0, 0, tz)) // = 2026-09-25T01:00:00Z
	if got != "2026-09-25" {
		t.Errorf("dayKey (non-UTC) = %q, want 2026-09-25", got)
	}
}

func TestResetsAt(t *testing.T) {
	now := time.Date(2026, 9, 24, 23, 59, 0, 0, time.UTC)
	got := resetsAt(now)
	want := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Errorf("resetsAt = %v, want %v", got, want)
	}
	if !got.After(now) {
		t.Errorf("resetsAt must be after now")
	}
}
