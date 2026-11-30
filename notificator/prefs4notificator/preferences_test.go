package prefs4notificator

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// TestFilterChannels_InApp_CoveredByGate confirms the #725 preferences gate
// covers the Phase 5c in-app channel for free: FilterChannels is generic over any
// ChannelID, so a user who disables "in-app" has it removed from the chain before
// delivery, exactly like any other channel — no in-app-specific opt-out code.
func TestFilterChannels_InApp_CoveredByGate(t *testing.T) {
	tg, inApp := const4notificator.ChannelTelegram, const4notificator.ChannelInApp
	chain := []const4notificator.ChannelID{tg, inApp}
	p := NotificationPreferences{DisabledChannels: []const4notificator.ChannelID{inApp}}
	got := p.FilterChannels(chain)
	if len(got) != 1 || got[0] != tg {
		t.Fatalf("disabling in-app must drop only in-app: got %v", got)
	}
}

// IsChannelDisabled is the single-channel opt-out check used by the in-app tee.
func TestIsChannelDisabled(t *testing.T) {
	inApp, email := const4notificator.ChannelInApp, const4notificator.ChannelEmail

	var zero NotificationPreferences
	if zero.IsChannelDisabled(inApp) {
		t.Fatal("zero value must not report any channel disabled")
	}

	p := NotificationPreferences{DisabledChannels: []const4notificator.ChannelID{inApp}}
	if !p.IsChannelDisabled(inApp) {
		t.Fatal("in-app must report disabled when listed")
	}
	if p.IsChannelDisabled(email) {
		t.Fatal("email must not report disabled when only in-app is listed")
	}
}

// The load-bearing contract: the ZERO value means "everything on". These tests
// pin that so the preferences gate stays strictly additive — with no prefs set,
// delivery must behave exactly as it did before this package existed.

func TestZeroValue_IsFullyPermissive(t *testing.T) {
	var p NotificationPreferences // zero value = absent prefs doc

	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	if got := p.FilterChannels(chain); len(got) != len(chain) {
		t.Fatalf("zero value must not filter channels: got %v, want %v", got, chain)
	}
	if p.IsMuted("debtus", "receipt", "r1") {
		t.Fatal("zero value must never report muted")
	}
	if deferNow, _ := p.QuietHoursDeferral(time.Now()); deferNow {
		t.Fatal("zero value must never defer for quiet hours")
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("zero value must be valid: %v", err)
	}
}

func TestFilterChannels(t *testing.T) {
	tg, email, sms := const4notificator.ChannelTelegram, const4notificator.ChannelEmail, const4notificator.ChannelSMS
	chain := []const4notificator.ChannelID{tg, email, sms}

	tests := []struct {
		name     string
		disabled []const4notificator.ChannelID
		want     []const4notificator.ChannelID
	}{
		{"none disabled returns chain unchanged", nil, chain},
		{"drop exactly one, order preserved", []const4notificator.ChannelID{email}, []const4notificator.ChannelID{tg, sms}},
		{"drop middle+last", []const4notificator.ChannelID{email, sms}, []const4notificator.ChannelID{tg}},
		{"all disabled -> empty (caller treats as muted)", []const4notificator.ChannelID{tg, email, sms}, []const4notificator.ChannelID{}},
		{"disabling a channel not in chain is a no-op", []const4notificator.ChannelID{const4notificator.ChannelPush}, chain},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NotificationPreferences{DisabledChannels: tt.disabled}
			got := p.FilterChannels(chain)
			if len(got) != len(tt.want) {
				t.Fatalf("FilterChannels(%v) with disabled=%v = %v, want %v", chain, tt.disabled, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("FilterChannels order/content mismatch at %d: got %v, want %v", i, got, tt.want)
				}
			}
		})
	}
}

func TestIsMuted_Granularities(t *testing.T) {
	tests := []struct {
		name             string
		muted            []string
		ext, subj, event string
		want             bool
	}{
		{"no mutes", nil, "debtus", "receipt", "r1", false},
		{"whole extension muted", []string{MuteKey("debtus", "", "")}, "debtus", "receipt", "r1", true},
		{"subject-kind muted", []string{MuteKey("debtus", "receipt", "")}, "debtus", "receipt", "r1", true},
		{"specific event muted", []string{MuteKey("debtus", "receipt", "r1")}, "debtus", "receipt", "r1", true},
		{"subject-kind mute does NOT match a different kind", []string{MuteKey("debtus", "receipt", "")}, "debtus", "reminder", "x", false},
		{"event mute does NOT match a different event", []string{MuteKey("debtus", "receipt", "r1")}, "debtus", "receipt", "r2", false},
		{"extension mute does NOT bleed to another extension", []string{MuteKey("debtus", "", "")}, "eventius", "happening", "e1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NotificationPreferences{MutedTypes: tt.muted}
			if got := p.IsMuted(tt.ext, tt.subj, tt.event); got != tt.want {
				t.Fatalf("IsMuted(%q,%q,%q) = %v, want %v", tt.ext, tt.subj, tt.event, got, tt.want)
			}
		})
	}
}

func TestQuietHours_Contains(t *testing.T) {
	// A fixed reference day in UTC; only the clock time matters.
	at := func(hh, mm int) time.Time { return time.Date(2026, 7, 3, hh, mm, 0, 0, time.UTC) }
	const min = 60

	t.Run("same-day window [22:00? no -> use 09:00,17:00)", func(t *testing.T) {
		q := QuietHours{StartMinute: 9 * min, EndMinute: 17 * min}
		if in, until := q.Contains(at(12, 0)); !in || until != at(17, 0) {
			t.Fatalf("noon should be inside 09-17 until 17:00: in=%v until=%v", in, until)
		}
		if in, _ := q.Contains(at(8, 59)); in {
			t.Fatal("08:59 should be outside 09-17")
		}
		if in, _ := q.Contains(at(17, 0)); in {
			t.Fatal("17:00 is exclusive end, should be outside")
		}
	})

	t.Run("overnight wrap 22:00-07:00", func(t *testing.T) {
		q := QuietHours{StartMinute: 22 * min, EndMinute: 7 * min}
		// Before midnight: inside, closes at 07:00 NEXT day.
		if in, until := q.Contains(at(23, 0)); !in || until != at(7, 0).Add(24*time.Hour) {
			t.Fatalf("23:00 should be inside overnight until next-day 07:00: in=%v until=%v", in, until)
		}
		// After midnight but before end: inside, closes at 07:00 today.
		if in, until := q.Contains(at(3, 0)); !in || until != at(7, 0) {
			t.Fatalf("03:00 should be inside overnight until 07:00: in=%v until=%v", in, until)
		}
		// Midday: outside.
		if in, _ := q.Contains(at(12, 0)); in {
			t.Fatal("12:00 should be outside overnight 22-07")
		}
	})

	t.Run("degenerate start==end is never quiet", func(t *testing.T) {
		q := QuietHours{StartMinute: 9 * min, EndMinute: 9 * min}
		if in, _ := q.Contains(at(9, 0)); in {
			t.Fatal("start==end must be treated as never quiet")
		}
	})

	t.Run("timezone is honored", func(t *testing.T) {
		// 09:00-17:00 in Europe/London. At 12:00 UTC (=13:00 BST in July) -> inside.
		q := QuietHours{StartMinute: 9 * min, EndMinute: 17 * min, TimeZone: "Europe/London"}
		if in, _ := q.Contains(at(12, 0)); !in {
			t.Fatal("12:00 UTC = 13:00 BST should be inside 09-17 London window")
		}
		// At 17:30 UTC (=18:30 BST) -> outside.
		if in, _ := q.Contains(at(17, 30)); in {
			t.Fatal("17:30 UTC = 18:30 BST should be outside 09-17 London window")
		}
	})
}

func TestValidate(t *testing.T) {
	valid := []NotificationPreferences{
		{},
		{DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelSMS}},
		{MutedTypes: []string{"debtus/receipt"}},
		{QuietHours: &QuietHours{StartMinute: 0, EndMinute: 1439, TimeZone: "Europe/London"}},
	}
	for i, p := range valid {
		if err := p.Validate(); err != nil {
			t.Fatalf("valid[%d] should pass: %v", i, err)
		}
	}

	invalid := []NotificationPreferences{
		{DisabledChannels: []const4notificator.ChannelID{""}},
		{MutedTypes: []string{""}},
		{QuietHours: &QuietHours{StartMinute: -1, EndMinute: 100}},
		{QuietHours: &QuietHours{StartMinute: 0, EndMinute: 24 * 60}},
		{QuietHours: &QuietHours{StartMinute: 0, EndMinute: 100, TimeZone: "Not/AZone"}},
	}
	for i, p := range invalid {
		if err := p.Validate(); err == nil {
			t.Fatalf("invalid[%d] should fail validation", i)
		}
	}
}
