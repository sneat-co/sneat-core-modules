package dbo4windowus

import "github.com/strongo/validation"

// WindowStatus is the lifecycle state of one window grant.
type WindowStatus string

const (
	// WindowStatusPending means the grant has been requested but no host-side
	// decision has been made. It discloses nothing.
	WindowStatusPending WindowStatus = "pending"

	// WindowStatusActive means the grant is in force.
	WindowStatusActive WindowStatus = "active"

	// WindowStatusSuspended means the grant is temporarily withheld. It
	// discloses nothing while suspended, but is not an erasure.
	WindowStatusSuspended WindowStatus = "suspended"

	// WindowStatusRevoked means the grant has ended. Ending a grant also empties
	// the scope and deletes every projection, so every endpoint denies.
	WindowStatusRevoked WindowStatus = "revoked"
)

var knownWindowStatuses = []WindowStatus{
	WindowStatusPending,
	WindowStatusActive,
	WindowStatusSuspended,
	WindowStatusRevoked,
}

// KnownWindowStatuses returns a copy of the closed status vocabulary.
func KnownWindowStatuses() []WindowStatus {
	return append(make([]WindowStatus, 0, len(knownWindowStatuses)), knownWindowStatuses...)
}

// IsKnownWindowStatus reports whether v is a known status.
func IsKnownWindowStatus(v WindowStatus) bool {
	for _, known := range knownWindowStatuses {
		if v == known {
			return true
		}
	}
	return false
}

// ParseWindowStatus turns an untrusted string into a WindowStatus, failing
// closed on anything else.
func ParseWindowStatus(s string) (WindowStatus, error) {
	status := WindowStatus(s)
	if !IsKnownWindowStatus(status) {
		return "", validation.NewErrBadRequestFieldValue("status", "unknown window status: "+s)
	}
	return status, nil
}

// DisclosesData reports whether a window in this status may disclose anything
// at all. It is deliberately an allow-list: a status added later discloses
// nothing until this function says it does.
func (v WindowStatus) DisclosesData() bool {
	return v == WindowStatusActive
}
