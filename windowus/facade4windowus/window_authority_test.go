package facade4windowus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

const (
	testSchool = coretypes.SpaceID("school1")
	testFamily = coretypes.SpaceID("family1")
	testOther  = coretypes.SpaceID("family2")
)

var testNow = time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)

func fixedNow() time.Time { return testNow }

func ctxWithDB(db dal.DB) context.Context {
	return facade.WithSneatDB(context.Background(), db)
}

// seedWindow inserts an authoritative window record. Every read path in this
// package must consult THIS record, never a derived copy.
func seedWindow(t *testing.T, db dal.DB, dbo *dbo4windowus.WindowDbo) string {
	t.Helper()
	windowID, err := dal4windowus.NewWindowID(dbo.SubjectContactID, dbo.HolderContactID)
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	entry, err := dal4windowus.NewWindowEntry(dbo.HostSpaceID, windowID, dbo)
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed window: %v", err)
	}
	return windowID
}

func parentWindow(subject, holder, holderUID string) *dbo4windowus.WindowDbo {
	return &dbo4windowus.WindowDbo{
		HostSpaceID:      testSchool,
		SubjectContactID: subject,
		HolderContactID:  holder,
		HolderUserID:     holderUID,
		Relation:         dbo4windowus.WindowRelationParent,
		HomeSpaceID:      testFamily,
		Scope:            []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar, dbo4windowus.WindowScopeAttendance},
		Status:           dbo4windowus.WindowStatusActive,
		GrantedAt:        testNow.Add(-time.Hour),
		GrantedBy:        "uid-staff",
	}
}

func TestWindowsForReturnsOnlyTheCallersActiveWindows(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	seedWindow(t, db, parentWindow("child-b", "dad", "uid-dad"))

	revoked := parentWindow("child-c", "mum", "uid-mum")
	revoked.Status = dbo4windowus.WindowStatusRevoked
	seedWindow(t, db, revoked)

	pending := parentWindow("child-d", "mum", "uid-mum")
	pending.Status = dbo4windowus.WindowStatusPending
	seedWindow(t, db, pending)

	authority := NewWindowAuthority(WithNow(fixedNow))
	windows, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	if len(windows) != 1 {
		t.Fatalf("want 1 active window for uid-mum, got %d", len(windows))
	}
	if windows[0].Data.SubjectContactID != "child-a" {
		t.Fatalf("wrong window returned: %+v", windows[0].Data)
	}
}

func TestWindowsForDropsAnExpiredWindow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	expired := parentWindow("child-a", "mum", "uid-mum")
	expired.ExpiresAt = testNow.Add(-time.Minute)
	seedWindow(t, db, expired)

	authority := NewWindowAuthority(WithNow(fixedNow))
	windows, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	if len(windows) != 0 {
		t.Fatalf("an expired window is still in force: %+v", windows[0].Data)
	}
}

func TestWindowsForIsScopedToOneHostSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	elsewhere := parentWindow("child-e", "mum", "uid-mum")
	elsewhere.HostSpaceID = "school2"
	seedWindow(t, db, elsewhere)

	authority := NewWindowAuthority(WithNow(fixedNow))
	windows, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	if len(windows) != 1 || windows[0].Data.HostSpaceID != testSchool {
		t.Fatalf("windows leaked across host spaces: %+v", windows)
	}
}

func TestWindowsForRefusesMalformedInput(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	for _, tt := range []struct {
		name      string
		spaceID   coretypes.SpaceID
		userID    string
		wantPanic bool
	}{
		{name: "empty space id", spaceID: "", userID: "uid-mum"},
		{name: "malformed space id", spaceID: "Bad Space", userID: "uid-mum"},
		{name: "empty user id", spaceID: testSchool, userID: ""},
		{name: "padded user id", spaceID: testSchool, userID: " uid "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Malformed ids must produce an error, never a panic: the key
			// builders below this call panic on a bad space id, and a
			// request-shaped id reaching one is how a 500 happens.
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked instead of refusing: %v", r)
				}
			}()
			if _, err := authority.WindowsFor(ctxWithDB(db), tt.spaceID, tt.userID); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

// TestAuthorizeSubjectsRefusalsAreUniform is the acceptance criterion
// `parent-cannot-reach-another-family`: "no such student" and "not your
// student" must be indistinguishable, or the endpoint is an enumeration oracle
// over the school roll.
func TestAuthorizeSubjectsRefusalsAreUniform(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	seedWindow(t, db, parentWindow("child-b", "dad", "uid-dad"))

	authority := NewWindowAuthority(WithNow(fixedNow))
	ctx := ctxWithDB(db)

	notYourStudent, err := authority.AuthorizeSubjects(ctx, SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-b"}, // exists, but belongs to another family
	})
	if err == nil {
		t.Fatalf("a parent reached another family's child: %+v", notYourStudent)
	}

	_, noSuchStudent := authority.AuthorizeSubjects(ctx, SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-does-not-exist"},
	})
	if noSuchStudent == nil {
		t.Fatal("a nonexistent student was accepted")
	}

	if err.Error() != noSuchStudent.Error() {
		t.Fatalf("refusals are distinguishable:\n  not-yours: %q\n  no-such:   %q", err, noSuchStudent)
	}
	if !errors.Is(err, ErrWindowAccessDenied) || !errors.Is(noSuchStudent, ErrWindowAccessDenied) {
		t.Fatal("refusals do not carry the single uniform sentinel")
	}
}

// TestRefusalsAre403 keeps a policy refusal from signing an SPA out.
func TestRefusalsAre403(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-stranger",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-a"},
	})
	if err == nil {
		t.Fatal("expected a refusal")
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not facade.ErrForbidden: %v", err)
	}
	if errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("a policy refusal was reported as unauthorized (401): %v", err)
	}
}

// TestClientSuppliedIDsAreAFilterNotAnAuthority: an id inside the permitted set
// narrows the answer; an id outside it is REFUSED, never silently emptied.
func TestClientSuppliedIDsAreAFilterNotAnAuthority(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	seedWindow(t, db, parentWindow("child-c", "mum", "uid-mum"))

	authority := NewWindowAuthority(WithNow(fixedNow))
	ctx := ctxWithDB(db)

	all, err := authority.AuthorizeSubjects(ctx, SubjectAccessRequest{
		HostSpaceID:  testSchool,
		CallerUserID: "uid-mum",
		Scope:        dbo4windowus.WindowScopeCalendar,
	})
	if err != nil {
		t.Fatalf("unfiltered request: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("want both children, got %d", len(all))
	}

	narrowed, err := authority.AuthorizeSubjects(ctx, SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-c"},
	})
	if err != nil {
		t.Fatalf("filtered request: %v", err)
	}
	if len(narrowed) != 1 || narrowed[0].Data.SubjectContactID != "child-c" {
		t.Fatalf("filter did not narrow: %+v", narrowed)
	}

	mixed, err := authority.AuthorizeSubjects(ctx, SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-a", "child-b"},
	})
	if err == nil {
		t.Fatalf("a partly-permitted filter was silently emptied instead of refused: %+v", mixed)
	}
	if !errors.Is(err, ErrWindowAccessDenied) {
		t.Fatalf("wrong refusal: %v", err)
	}
}

func TestAuthorizeSubjectsRefusesAnUngrantedScope(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// The window grants calendar + attendance, not assessment.
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeAssessment,
		SubjectContactIDs: []string{"child-a"},
	})
	if !errors.Is(err, ErrWindowAccessDenied) {
		t.Fatalf("an ungranted scope was allowed: %v", err)
	}
}

// TestUnknownScopeFailsClosedAtTheAuthorityCheck is the second half of the
// record task's assertion 2: the refusal covers the parse AND the authority
// check.
func TestUnknownScopeFailsClosedAtTheAuthorityCheck(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             "everything",
		SubjectContactIDs: []string{"child-a"},
	})
	if err == nil {
		t.Fatal("an unknown scope was accepted by the authority port")
	}
}

// TestScopesWithNoStoreAreDeniedBeforeAnySubjectIsResolved: `billing` and
// `documents` are in the closed vocabulary so it never has to change, but
// nothing stores a fee or a document, so the port denies them. The refusal must
// come BEFORE any subject lookup, or it becomes a roll oracle of its own.
func TestScopesWithNoStoreAreDeniedBeforeAnySubjectIsResolved(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	billing := parentWindow("child-a", "mum", "uid-mum")
	billing.Scope = append(billing.Scope, dbo4windowus.WindowScopeBilling, dbo4windowus.WindowScopeDocuments)
	seedWindow(t, db, billing)

	authority := NewWindowAuthority(WithNow(fixedNow))
	for _, scope := range []dbo4windowus.WindowScope{dbo4windowus.WindowScopeBilling, dbo4windowus.WindowScopeDocuments} {
		granted, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
			HostSpaceID:       testSchool,
			CallerUserID:      "uid-mum",
			Scope:             scope,
			SubjectContactIDs: []string{"child-a"},
		})
		if err == nil {
			t.Fatalf("scope %q was granted with no store behind it: %+v", scope, granted)
		}
		if !errors.Is(err, ErrScopeHasNoStore) {
			t.Fatalf("scope %q: want ErrScopeHasNoStore, got %v", scope, err)
		}
		if !errors.Is(err, facade.ErrForbidden) {
			t.Fatalf("scope %q refusal is not a 403: %v", scope, err)
		}
	}

	// The same refusal for a caller with no window at all, so the answer
	// discloses nothing about whether a window exists.
	_, strangerErr := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-stranger",
		Scope:             dbo4windowus.WindowScopeBilling,
		SubjectContactIDs: []string{"child-a"},
	})
	if !errors.Is(strangerErr, ErrScopeHasNoStore) {
		t.Fatalf("a stranger got a different answer for an unavailable scope: %v", strangerErr)
	}
}

// TestEveryReadPathConsultsTheRecord: a derived copy may cause a MISSING
// display, never an unauthorised one. The mirror here says the grant is alive
// while the authoritative record says revoked; the record wins.
func TestEveryReadPathConsultsTheRecord(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	revoked := parentWindow("child-a", "mum", "uid-mum")
	revoked.Status = dbo4windowus.WindowStatusRevoked
	windowID := seedWindow(t, db, revoked)

	// A stale mirror still claiming the grant is active.
	mirror, err := dal4windowus.NewGrantMirrorEntry(testFamily, windowID, &dbo4windowus.WindowGrantMirrorDbo{
		WindowID:       windowID,
		HostSpaceID:    testSchool,
		HostSpaceTitle: "Bright Notes Music",
		SubjectTitle:   "Ann",
		Relation:       dbo4windowus.WindowRelationParent,
		Scope:          []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status:         dbo4windowus.WindowStatusActive,
		HolderUserID:   "uid-mum",
		UpdatedAt:      testNow,
	})
	if err != nil {
		t.Fatalf("NewGrantMirrorEntry: %v", err)
	}
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, mirror.Record)
	}); err != nil {
		t.Fatalf("seed mirror: %v", err)
	}

	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err = authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-a"},
	})
	if !errors.Is(err, ErrWindowAccessDenied) {
		t.Fatalf("a stale mirror kept a revoked grant alive: %v", err)
	}
}

func TestAuthorizeSubjectsRefusesMalformedSubjectIDs(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	authority := NewWindowAuthority(WithNow(fixedNow))
	for _, bad := range []string{"", " child-a", "child/a", "child%a"} {
		_, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
			HostSpaceID:       testSchool,
			CallerUserID:      "uid-mum",
			Scope:             dbo4windowus.WindowScopeCalendar,
			SubjectContactIDs: []string{bad},
		})
		if err == nil {
			t.Fatalf("subject id %q was accepted", bad)
		}
	}
}

func TestAuthorizeSubjectsRefusesADuplicatedSubjectID(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), SubjectAccessRequest{
		HostSpaceID:       testSchool,
		CallerUserID:      "uid-mum",
		Scope:             dbo4windowus.WindowScopeCalendar,
		SubjectContactIDs: []string{"child-a", "child-a"},
	})
	if err == nil {
		t.Fatal("a duplicated subject id was accepted")
	}
}

func TestWindowAuthorityDefaultsToWallClock(t *testing.T) {
	// NewWindowAuthority with no options must still work; the option exists for
	// deterministic tests, not because the clock is optional.
	authority := NewWindowAuthority()
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	windows, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	if len(windows) != 1 {
		t.Fatalf("want 1 window, got %d", len(windows))
	}
}

func TestWindowsForSurfacesADatabaseError(t *testing.T) {
	wantErr := errors.New("no database today")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, wantErr
	})
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.WindowsFor(ctx, testSchool, "uid-mum")
	if !errors.Is(err, wantErr) {
		t.Fatalf("a database error was swallowed: %v", err)
	}
}

var _ WindowAuthority = (*windowAuthority)(nil)
