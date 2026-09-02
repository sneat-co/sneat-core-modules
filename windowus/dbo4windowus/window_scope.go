package dbo4windowus

import (
	"github.com/strongo/validation"
)

// WindowScope is one entry of a window's allow-list of what the holder may see.
//
// The vocabulary is CLOSED. A host product may not invent a value: an unknown
// scope must fail closed at parse and at the authority port, and a
// product-specific string would be indistinguishable from a typo. Extending the
// set is a platform change with a privacy-floor review, exactly like adding a
// role.
type WindowScope string

const (
	// WindowScopeCalendar is the ONLY projection scope: it is what causes the
	// subject's confirmed happenings to be copied into the holder's home Space.
	// Every other value gates a server endpoint and nothing else, so adding a
	// scope can never silently start copying data into a family Space.
	WindowScopeCalendar WindowScope = "calendar"

	// WindowScopeAttendance gates an endpoint returning the subject's own
	// attendance records.
	WindowScopeAttendance WindowScope = "attendance"

	// WindowScopeAssessment gates an endpoint returning the subject's own
	// grades and marks.
	WindowScopeAssessment WindowScope = "assessment"

	// WindowScopeBilling gates an endpoint returning invoices and fees for the
	// subject. No fee store exists yet, so the authority port denies it; the
	// value stays in the closed set so the vocabulary does not have to change
	// when one does.
	WindowScopeBilling WindowScope = "billing"

	// WindowScopeDocuments gates an endpoint returning documents the host has
	// shared with this subject's holders. Denied for the same reason as
	// WindowScopeBilling.
	WindowScopeDocuments WindowScope = "documents"
)

// knownWindowScopes is the closed set, in the order the model documents it.
var knownWindowScopes = []WindowScope{
	WindowScopeCalendar,
	WindowScopeAttendance,
	WindowScopeAssessment,
	WindowScopeBilling,
	WindowScopeDocuments,
}

// KnownWindowScopes returns a copy of the closed vocabulary.
func KnownWindowScopes() []WindowScope {
	return append(make([]WindowScope, 0, len(knownWindowScopes)), knownWindowScopes...)
}

// IsKnownWindowScope reports whether v is in the closed vocabulary.
func IsKnownWindowScope(v WindowScope) bool {
	for _, known := range knownWindowScopes {
		if v == known {
			return true
		}
	}
	return false
}

// ParseWindowScope turns an untrusted string into a WindowScope, FAILING CLOSED
// on anything the vocabulary does not contain. There is deliberately no
// tolerant path: an unrecognised scope is a refusal, never an ignored value.
func ParseWindowScope(s string) (WindowScope, error) {
	scope := WindowScope(s)
	if !IsKnownWindowScope(scope) {
		return "", validation.NewErrBadRequestFieldValue("scope", "unknown window scope: "+s)
	}
	return scope, nil
}

// ParseWindowScopes parses a whole allow-list, failing closed on the first
// unknown value and refusing duplicates and an empty list.
func ParseWindowScopes(values []string) ([]WindowScope, error) {
	if len(values) == 0 {
		return nil, validation.NewErrRequestIsMissingRequiredField("scope")
	}
	scopes := make([]WindowScope, 0, len(values))
	seen := make(map[WindowScope]bool, len(values))
	for _, value := range values {
		scope, err := ParseWindowScope(value)
		if err != nil {
			return nil, err
		}
		if seen[scope] {
			return nil, validation.NewErrBadRequestFieldValue("scope", "duplicate window scope: "+value)
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	return scopes, nil
}

// ValidateWindowScopes is the record-side counterpart of ParseWindowScopes.
func ValidateWindowScopes(scopes []WindowScope) error {
	if len(scopes) == 0 {
		return validation.NewErrRecordIsMissingRequiredField("scope")
	}
	seen := make(map[WindowScope]bool, len(scopes))
	for _, scope := range scopes {
		if !IsKnownWindowScope(scope) {
			return validation.NewErrBadRecordFieldValue("scope", "unknown window scope: "+string(scope))
		}
		if seen[scope] {
			return validation.NewErrBadRecordFieldValue("scope", "duplicate window scope: "+string(scope))
		}
		seen[scope] = true
	}
	return nil
}

// HasScope reports whether the allow-list grants scope.
func HasScope(scopes []WindowScope, scope WindowScope) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}
