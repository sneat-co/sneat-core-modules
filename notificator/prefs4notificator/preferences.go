// Package prefs4notificator holds the per-user NotificationPreferences model and
// its dalgo-backed store. It is a NEW sub-model under notificator (design §2.3,
// decision 4: prefs live next to the engine that reads them, NOT inside userus or
// contactus).
//
// The zero value is the load-bearing contract: an ABSENT preferences document (or
// an empty NotificationPreferences) means "everything on" — all channels allowed,
// nothing muted, no quiet hours. This keeps the preferences gate strictly additive:
// with no prefs set, delivery behaves exactly as it did before this package existed.
package prefs4notificator

import (
	"time"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/strongo/validation"
)

// NotificationPreferences is one user's delivery preferences (design §2.3). Every
// field is optional; the zero value means "all allowed" so absence is always safe.
type NotificationPreferences struct {
	// DisabledChannels are channels the user opted out of entirely (e.g. "no
	// email", "no SMS"). A channel listed here is dropped from a notification's
	// delivery chain before the fallback walk (design §2.4).
	DisabledChannels []const4notificator.ChannelID `json:"disabledChannels,omitempty" firestore:"disabledChannels,omitempty"`

	// MutedTypes are notification-type identities the user muted. Each entry is a
	// key produced by MuteKey; a match at any granularity (whole extension, a
	// subject kind, or a single event) mutes the notification for this user.
	MutedTypes []string `json:"mutedTypes,omitempty" firestore:"mutedTypes,omitempty"`

	// QuietHours optionally defers non-urgent delivery to the window's end rather
	// than dropping it. Nil means no quiet hours.
	QuietHours *QuietHours `json:"quietHours,omitempty" firestore:"quietHours,omitempty"`
}

// QuietHours is a daily time window during which delivery is DEFERRED (not
// dropped) to the window's end. Minutes are counted from local midnight in
// TimeZone. A window may wrap past midnight (StartMinute > EndMinute).
type QuietHours struct {
	// StartMinute is the window start, minutes from midnight, [0,1440).
	StartMinute int `json:"startMinute" firestore:"startMinute"`
	// EndMinute is the window end, minutes from midnight, [0,1440).
	EndMinute int `json:"endMinute" firestore:"endMinute"`
	// TimeZone is an IANA tz name (e.g. "Europe/London"). Empty means UTC.
	TimeZone string `json:"timeZone,omitempty" firestore:"timeZone,omitempty"`
}

// Validate checks the preferences are well-formed. The zero value is valid.
func (p NotificationPreferences) Validate() error {
	for _, ch := range p.DisabledChannels {
		if ch == "" {
			return validation.NewErrBadRecordFieldValue("disabledChannels", "contains an empty channel id")
		}
	}
	for _, m := range p.MutedTypes {
		if m == "" {
			return validation.NewErrBadRecordFieldValue("mutedTypes", "contains an empty entry")
		}
	}
	if p.QuietHours != nil {
		if err := p.QuietHours.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks the quiet-hours window is in range.
func (q QuietHours) Validate() error {
	if q.StartMinute < 0 || q.StartMinute >= 24*60 {
		return validation.NewErrBadRecordFieldValue("quietHours.startMinute", "must be in [0,1440)")
	}
	if q.EndMinute < 0 || q.EndMinute >= 24*60 {
		return validation.NewErrBadRecordFieldValue("quietHours.endMinute", "must be in [0,1440)")
	}
	if q.TimeZone != "" {
		if _, err := time.LoadLocation(q.TimeZone); err != nil {
			return validation.NewErrBadRecordFieldValue("quietHours.timeZone", "not a valid IANA time zone: "+err.Error())
		}
	}
	return nil
}

// FilterChannels returns chain with the user's DisabledChannels removed, order
// preserved. With no disabled channels it returns chain unchanged (a nil/empty
// result only when the user truly opted out of every channel in the chain — the
// caller treats that as a legitimate "muted" outcome, not an error).
func (p NotificationPreferences) FilterChannels(chain []const4notificator.ChannelID) []const4notificator.ChannelID {
	if len(p.DisabledChannels) == 0 {
		return chain
	}
	disabled := make(map[const4notificator.ChannelID]bool, len(p.DisabledChannels))
	for _, ch := range p.DisabledChannels {
		disabled[ch] = true
	}
	out := make([]const4notificator.ChannelID, 0, len(chain))
	for _, ch := range chain {
		if !disabled[ch] {
			out = append(out, ch)
		}
	}
	return out
}

// IsChannelDisabled reports whether the user opted out of the given channel
// entirely (i.e. ch is in DisabledChannels). It is the single-channel counterpart
// of FilterChannels and is used by the in-app inbox "tee" to honour an in-app
// opt-out without walking the whole chain (design §5 item 7). The zero value has
// no disabled channels, so absence is always "not disabled".
func (p NotificationPreferences) IsChannelDisabled(ch const4notificator.ChannelID) bool {
	for _, d := range p.DisabledChannels {
		if d == ch {
			return true
		}
	}
	return false
}

// MuteKey builds the canonical mute identity for a notification type. The engine
// checks three granularities so a user can mute a single event, a whole subject
// kind, or an entire extension:
//
//	MuteKey(ext, "", "")           → mute the whole extension
//	MuteKey(ext, subjType, "")     → mute a subject kind within the extension
//	MuteKey(ext, subjType, event)  → mute one specific event
func MuteKey(extID, subjType, eventID string) string {
	key := extID
	if subjType != "" {
		key += "/" + subjType
		if eventID != "" {
			key += "/" + eventID
		}
	}
	return key
}

// IsMuted reports whether the given notification type is muted for this user at
// any granularity (whole extension, subject kind, or specific event).
func (p NotificationPreferences) IsMuted(extID, subjType, eventID string) bool {
	if len(p.MutedTypes) == 0 {
		return false
	}
	candidates := map[string]bool{
		MuteKey(extID, "", ""):            true,
		MuteKey(extID, subjType, ""):      true,
		MuteKey(extID, subjType, eventID): true,
	}
	for _, m := range p.MutedTypes {
		if candidates[m] {
			return true
		}
	}
	return false
}

// QuietHoursDeferral reports whether delivery should be deferred right now and,
// if so, the time to defer until (the window's end). It returns (false, zero) when
// there are no quiet hours or now is outside the window — the common path, so
// absence of quiet hours never changes behavior.
func (p NotificationPreferences) QuietHoursDeferral(now time.Time) (defer_ bool, until time.Time) {
	if p.QuietHours == nil {
		return false, time.Time{}
	}
	return p.QuietHours.Contains(now)
}

// Contains reports whether now falls inside the quiet window and, if so, the next
// window-end instant (in now's own location-adjusted timeline). A degenerate
// window (Start == End) is treated as "never quiet".
func (q QuietHours) Contains(now time.Time) (inWindow bool, until time.Time) {
	if q.StartMinute == q.EndMinute {
		return false, time.Time{}
	}
	loc := time.UTC
	if q.TimeZone != "" {
		if l, err := time.LoadLocation(q.TimeZone); err == nil {
			loc = l
		}
	}
	n := now.In(loc)
	minutes := n.Hour()*60 + n.Minute()
	midnight := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	endToday := midnight.Add(time.Duration(q.EndMinute) * time.Minute)

	if q.StartMinute < q.EndMinute {
		// Same-day window [Start, End).
		if minutes >= q.StartMinute && minutes < q.EndMinute {
			return true, endToday
		}
		return false, time.Time{}
	}
	// Overnight window: quiet if at/after Start (until midnight) or before End.
	if minutes >= q.StartMinute {
		// Before midnight: the window closes at End the NEXT day.
		return true, endToday.Add(24 * time.Hour)
	}
	if minutes < q.EndMinute {
		return true, endToday
	}
	return false, time.Time{}
}
