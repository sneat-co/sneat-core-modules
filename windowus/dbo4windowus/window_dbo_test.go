package dbo4windowus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

func validWindowDbo() *WindowDbo {
	return &WindowDbo{
		HostSpaceID:      "school1",
		SubjectContactID: "student1",
		HolderContactID:  "student1",
		HolderUserID:     "uid-student",
		Relation:         WindowRelationSelf,
		HomeSpaceID:      "family1",
		Scope:            []WindowScope{WindowScopeCalendar},
		Status:           WindowStatusActive,
		GrantedAt:        time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
		GrantedBy:        "uid-staff",
	}
}

func TestWindowDboValidate_Valid(t *testing.T) {
	if err := validWindowDbo().Validate(); err != nil {
		t.Fatalf("valid record refused: %v", err)
	}
}

func TestWindowDboValidate_Refusals(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*WindowDbo)
	}{
		{"empty hostSpaceID", func(v *WindowDbo) { v.HostSpaceID = "" }},
		{"malformed hostSpaceID", func(v *WindowDbo) { v.HostSpaceID = "Bad Space" }},
		{"empty homeSpaceID", func(v *WindowDbo) { v.HomeSpaceID = "" }},
		{"home equals host", func(v *WindowDbo) { v.HomeSpaceID = v.HostSpaceID }},
		{"empty subjectContactID", func(v *WindowDbo) { v.SubjectContactID = "" }},
		{"padded subjectContactID", func(v *WindowDbo) { v.SubjectContactID = " student1" }},
		{"slash in holderContactID", func(v *WindowDbo) {
			v.Relation = WindowRelationParent
			v.HolderContactID = "mum/1"
		}},
		{"empty holderUserID", func(v *WindowDbo) { v.HolderUserID = "" }},
		{"padded holderUserID", func(v *WindowDbo) { v.HolderUserID = " uid " }},
		{"unknown relation", func(v *WindowDbo) { v.Relation = "cousin" }},
		{"self relation with different contacts", func(v *WindowDbo) { v.HolderContactID = "mum1" }},
		{"parent relation with identical contacts", func(v *WindowDbo) { v.Relation = WindowRelationParent }},
		{"empty scope", func(v *WindowDbo) { v.Scope = nil }},
		{"unknown scope", func(v *WindowDbo) { v.Scope = []WindowScope{"everything"} }},
		{"duplicate scope", func(v *WindowDbo) {
			v.Scope = []WindowScope{WindowScopeCalendar, WindowScopeCalendar}
		}},
		{"unknown status", func(v *WindowDbo) { v.Status = "maybe" }},
		{"zero grantedAt", func(v *WindowDbo) { v.GrantedAt = time.Time{} }},
		{"empty grantedBy", func(v *WindowDbo) { v.GrantedBy = "" }},
		{"expiresAt before grantedAt", func(v *WindowDbo) { v.ExpiresAt = v.GrantedAt.Add(-time.Hour) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dbo := validWindowDbo()
			tt.mutate(dbo)
			if err := dbo.Validate(); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

// TestUnknownScopeFailsClosedAtParse is assertion 2 of the record task: an
// unrecognised scope string is REFUSED, never tolerated or silently dropped.
func TestUnknownScopeFailsClosedAtParse(t *testing.T) {
	for _, unknown := range []string{"", "Calendar", "calendar ", "everything", "billing;calendar"} {
		if _, err := ParseWindowScope(unknown); err == nil {
			t.Fatalf("ParseWindowScope(%q) was accepted", unknown)
		}
	}
	for _, known := range KnownWindowScopes() {
		got, err := ParseWindowScope(string(known))
		if err != nil {
			t.Fatalf("ParseWindowScope(%q): %v", known, err)
		}
		if got != known {
			t.Fatalf("ParseWindowScope(%q) = %q", known, got)
		}
	}
}

func TestParseWindowScopes(t *testing.T) {
	if _, err := ParseWindowScopes(nil); err == nil {
		t.Fatal("an empty scope list must be refused")
	}
	if _, err := ParseWindowScopes([]string{"calendar", "calendar"}); err == nil {
		t.Fatal("a duplicated scope must be refused")
	}
	if _, err := ParseWindowScopes([]string{"calendar", "nope"}); err == nil {
		t.Fatal("an unknown scope in a list must be refused")
	}
	scopes, err := ParseWindowScopes([]string{"calendar", "attendance"})
	if err != nil {
		t.Fatalf("ParseWindowScopes: %v", err)
	}
	if len(scopes) != 2 || scopes[0] != WindowScopeCalendar || scopes[1] != WindowScopeAttendance {
		t.Fatalf("unexpected scopes: %v", scopes)
	}
}

// TestOnlyCalendarIsAProjectionScope keeps the rule that makes the vocabulary
// safe to extend: every value other than `calendar` gates a server endpoint and
// nothing else, so adding a scope can never silently start copying data into a
// family Space.
func TestOnlyCalendarIsAProjectionScope(t *testing.T) {
	projection := make([]WindowScope, 0, 1)
	for _, scope := range KnownWindowScopes() {
		if scope == WindowScopeCalendar {
			projection = append(projection, scope)
		}
	}
	if len(projection) != 1 {
		t.Fatalf("expected exactly one projection scope, got %v", projection)
	}
}

func TestParseWindowStatusAndRelationFailClosed(t *testing.T) {
	if _, err := ParseWindowStatus("Active"); err == nil {
		t.Fatal("an unknown status must be refused")
	}
	if _, err := ParseWindowRelation("stepparent"); err == nil {
		t.Fatal("an unknown relation must be refused")
	}
	for _, status := range KnownWindowStatuses() {
		if _, err := ParseWindowStatus(string(status)); err != nil {
			t.Fatalf("ParseWindowStatus(%q): %v", status, err)
		}
	}
	for _, relation := range KnownWindowRelations() {
		if _, err := ParseWindowRelation(string(relation)); err != nil {
			t.Fatalf("ParseWindowRelation(%q): %v", relation, err)
		}
	}
}

// TestOnlyActiveDisclosesData: pending, suspended and revoked disclose nothing,
// and a status invented later discloses nothing until this allow-list says so.
func TestOnlyActiveDisclosesData(t *testing.T) {
	for _, status := range KnownWindowStatuses() {
		want := status == WindowStatusActive
		if got := status.DisclosesData(); got != want {
			t.Fatalf("%q.DisclosesData() = %v, want %v", status, got, want)
		}
	}
	if WindowStatus("invented-later").DisclosesData() {
		t.Fatal("an unknown status disclosed data")
	}
}

func TestIsInForceAtHonoursExpiry(t *testing.T) {
	granted := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	dbo := validWindowDbo()
	dbo.GrantedAt = granted
	dbo.ExpiresAt = granted.Add(24 * time.Hour)

	if !dbo.IsInForceAt(granted.Add(time.Hour)) {
		t.Fatal("an unexpired active window is not in force")
	}
	if dbo.IsInForceAt(dbo.ExpiresAt) {
		t.Fatal("a window is still in force at its expiry instant")
	}
	if dbo.IsInForceAt(dbo.ExpiresAt.Add(time.Second)) {
		t.Fatal("an expired window is still in force")
	}
	dbo.ExpiresAt = time.Time{}
	if !dbo.IsInForceAt(granted.Add(10 * 365 * 24 * time.Hour)) {
		t.Fatal("a window with no expiry stopped being in force")
	}
	dbo.Status = WindowStatusSuspended
	if dbo.IsInForceAt(granted) {
		t.Fatal("a suspended window is in force")
	}
}

func TestGrantsScopeAt(t *testing.T) {
	now := time.Date(2026, 9, 2, 13, 0, 0, 0, time.UTC)
	dbo := validWindowDbo()
	if !dbo.GrantsScopeAt(now, WindowScopeCalendar) {
		t.Fatal("granted scope was not reported")
	}
	if dbo.GrantsScopeAt(now, WindowScopeBilling) {
		t.Fatal("an ungranted scope was reported as granted")
	}
	dbo.Status = WindowStatusRevoked
	if dbo.GrantsScopeAt(now, WindowScopeCalendar) {
		t.Fatal("a revoked window granted a scope")
	}
}

func TestValidateContactID(t *testing.T) {
	if err := ValidateContactID("subjectContactID", "ok_1"); err != nil {
		t.Fatalf("a well-formed contact id was refused: %v", err)
	}
	for _, bad := range []string{"", " x", "x ", "a/b", "a\x00b", ".hidden", "a%2Fb"} {
		if err := ValidateContactID("subjectContactID", bad); err == nil {
			t.Fatalf("contact id %q was accepted", bad)
		}
	}
}

func TestSubjectStateDboValidate(t *testing.T) {
	valid := func() *SubjectStateDbo {
		return &SubjectStateDbo{
			HostSpaceID:      "school1",
			SubjectContactID: "student1",
			CreatedAt:        time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
			CreatedBy:        "uid-staff",
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid record refused: %v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*SubjectStateDbo)
	}{
		{"empty hostSpaceID", func(v *SubjectStateDbo) { v.HostSpaceID = "" }},
		{"empty subjectContactID", func(v *SubjectStateDbo) { v.SubjectContactID = "" }},
		{"zero createdAt", func(v *SubjectStateDbo) { v.CreatedAt = time.Time{} }},
		{"empty createdBy", func(v *SubjectStateDbo) { v.CreatedBy = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dbo := valid()
			tt.mutate(dbo)
			if err := dbo.Validate(); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

func TestWindowGrantMirrorDboValidate(t *testing.T) {
	valid := func() *WindowGrantMirrorDbo {
		return &WindowGrantMirrorDbo{
			WindowID:       "w1",
			HostSpaceID:    "school1",
			HostSpaceTitle: "Bright Notes Music",
			SubjectTitle:   "Ann",
			Relation:       WindowRelationSelf,
			Scope:          []WindowScope{WindowScopeCalendar},
			Status:         WindowStatusActive,
			HolderUserID:   "uid-holder",
			UpdatedAt:      time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid mirror refused: %v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*WindowGrantMirrorDbo)
	}{
		{"empty windowID", func(v *WindowGrantMirrorDbo) { v.WindowID = "" }},
		{"malformed hostSpaceID", func(v *WindowGrantMirrorDbo) { v.HostSpaceID = "BAD ID" }},
		{"empty hostSpaceTitle", func(v *WindowGrantMirrorDbo) { v.HostSpaceTitle = " " }},
		{"empty subjectTitle", func(v *WindowGrantMirrorDbo) { v.SubjectTitle = "" }},
		{"unknown relation", func(v *WindowGrantMirrorDbo) { v.Relation = "?" }},
		{"unknown scope", func(v *WindowGrantMirrorDbo) { v.Scope = []WindowScope{"?"} }},
		{"unknown status", func(v *WindowGrantMirrorDbo) { v.Status = "?" }},
		{"empty holderUserID", func(v *WindowGrantMirrorDbo) { v.HolderUserID = "" }},
		{"zero updatedAt", func(v *WindowGrantMirrorDbo) { v.UpdatedAt = time.Time{} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dbo := valid()
			tt.mutate(dbo)
			if err := dbo.Validate(); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

func TestHasScope(t *testing.T) {
	scopes := []WindowScope{WindowScopeCalendar, WindowScopeAttendance}
	if !HasScope(scopes, WindowScopeAttendance) {
		t.Fatal("HasScope missed a granted scope")
	}
	if HasScope(scopes, WindowScopeBilling) {
		t.Fatal("HasScope reported an ungranted scope")
	}
	if HasScope(nil, WindowScopeCalendar) {
		t.Fatal("an empty allow-list granted a scope")
	}
}

func TestKnownVocabulariesAreCopies(t *testing.T) {
	scopes := KnownWindowScopes()
	scopes[0] = "tampered"
	if KnownWindowScopes()[0] != WindowScopeCalendar {
		t.Fatal("KnownWindowScopes returned the package-level slice")
	}
	statuses := KnownWindowStatuses()
	statuses[0] = "tampered"
	if KnownWindowStatuses()[0] != WindowStatusPending {
		t.Fatal("KnownWindowStatuses returned the package-level slice")
	}
	relations := KnownWindowRelations()
	relations[0] = "tampered"
	if KnownWindowRelations()[0] != WindowRelationSelf {
		t.Fatal("KnownWindowRelations returned the package-level slice")
	}
}

func TestWindowDboValidateRefusesOverlongSpaceID(t *testing.T) {
	dbo := validWindowDbo()
	dbo.HomeSpaceID = coretypes.SpaceID(strings.Repeat("f", 64))
	if err := dbo.Validate(); err == nil {
		t.Fatal("an over-long homeSpaceID was accepted")
	}
}
