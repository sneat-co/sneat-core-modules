package facade4windowus

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func syncMirror(t *testing.T, db dal.DB, windowID string, window *dbo4windowus.WindowDbo) {
	t.Helper()
	ctx := context.Background()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		sync, err := LoadGrantMirrorTx(ctx, tx, window.HomeSpaceID, windowID)
		if err != nil {
			return err
		}
		return sync.SaveTx(ctx, tx, GrantMirrorContent{
			Window:         window,
			HostSpaceTitle: "Bright Notes Music",
			SubjectTitle:   "Ann",
			Now:            testNow,
		})
	}); err != nil {
		t.Fatalf("sync mirror: %v", err)
	}
}

func loadMirror(t *testing.T, db dal.DB, homeSpaceID coretypes.SpaceID, windowID string) *dbo4windowus.WindowGrantMirrorDbo {
	t.Helper()
	key, err := dal4windowus.NewGrantMirrorKey(homeSpaceID, windowID)
	if err != nil {
		t.Fatalf("NewGrantMirrorKey: %v", err)
	}
	rec := dalrecord.NewRecordWithData(key, new(dbo4windowus.WindowGrantMirrorDbo))
	if err = db.Get(context.Background(), rec); err != nil {
		t.Fatalf("get mirror: %v", err)
	}
	return rec.Data().(*dbo4windowus.WindowGrantMirrorDbo)
}

func TestGrantMirrorIsBuiltFromTheRecord(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	mirror := loadMirror(t, db, testFamily, windowID)
	if mirror.WindowID != windowID {
		t.Fatalf("mirror windowID = %q", mirror.WindowID)
	}
	if mirror.HostSpaceID != testSchool || mirror.HostSpaceTitle != "Bright Notes Music" {
		t.Fatalf("mirror does not carry the host space: %+v", mirror)
	}
	if mirror.SubjectTitle != "Ann" {
		t.Fatalf("mirror does not carry the subject's display name: %+v", mirror)
	}
	if mirror.HolderUserID != "uid-mum" || mirror.Status != dbo4windowus.WindowStatusActive {
		t.Fatalf("mirror does not reflect the record: %+v", mirror)
	}
	if len(mirror.Scope) != 2 {
		t.Fatalf("mirror does not carry the granted scope: %+v", mirror.Scope)
	}
	if mirror.Suppressed {
		t.Fatal("a fresh mirror is suppressed")
	}
}

// TestOnlyTheHolderMaySuppress reads as a UI concern and is not one. A home
// Space may contain an ex-partner or a lodger. The privacy floor already warns
// they can SEE the projected schedule; they must not be able to cut the holder
// off from it.
func TestOnlyTheHolderMaySuppress(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-lodger")
	err := SetGrantSuppressed(ctx, testFamily, windowID, true)
	if err == nil {
		t.Fatal("a non-holder member of the home space suppressed the holder's projection")
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not a 403: %v", err)
	}
	if loadMirror(t, db, testFamily, windowID).Suppressed {
		t.Fatal("the refused write still landed")
	}

	holderCtx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	if err = SetGrantSuppressed(holderCtx, testFamily, windowID, true); err != nil {
		t.Fatalf("the holder could not suppress: %v", err)
	}
	if !loadMirror(t, db, testFamily, windowID).Suppressed {
		t.Fatal("the holder's suppression did not land")
	}
}

// TestSuppressingNeverWritesIntoTheHostSpace is security-floor item 8: the
// closed set of privileged cross-space writers stays unamended, so no
// family-side actor ever writes into the host Space.
//
// It snapshots the WHOLE of windowus' host-side surface -- every document under
// spaces/{S}/ext/windows/ plus the space's linkage record -- rather than four
// fields of one record. A review pointed out the earlier version would have
// passed unchanged if the code had written a DIFFERENT document in the host
// Space: an audit row, a subject-state doc, a counter.
func TestSuppressingNeverWritesIntoTheHostSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	before := snapshotHostSpace(t, db, testSchool)

	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	if err := SetGrantSuppressed(ctx, testFamily, windowID, true); err != nil {
		t.Fatalf("SetGrantSuppressed: %v", err)
	}

	after := snapshotHostSpace(t, db, testSchool)
	if before != after {
		t.Fatalf("suppressing changed the host space:\n before: %s\n after:  %s", before, after)
	}
}

// snapshotHostSpace serialises every document windowus can address inside one
// host Space, plus that Space's linkage record (which the mint writes and which
// a family-side actor must never touch). Any write anywhere in that surface
// changes the string.
func snapshotHostSpace(t *testing.T, db dal.DB, hostSpaceID coretypes.SpaceID) string {
	t.Helper()
	ctx := context.Background()
	parent := dbo4spaceus.NewSpaceModuleKey(hostSpaceID, const4windowus.ExtensionID)

	var parts []string
	for _, collection := range []string{
		const4windowus.WindowsCollection,
		const4windowus.SubjectsCollection,
		const4windowus.GrantsCollection, // never used host-side; here so an appearance is caught
	} {
		query := dal.From(dal.NewCollectionRef(collection, "", parent)).NewQuery().
			SelectIntoRecord(func() dalrecord.Record {
				return dalrecord.NewRecordWithData(
					dalrecord.NewIncompleteKey(collection, reflect.String, parent),
					new(map[string]any),
				).SetError(nil)
			})
		records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
		if err != nil {
			t.Fatalf("snapshot %s: %v", collection, err)
		}
		rows := make([]string, 0, len(records))
		for _, rec := range records {
			encoded, marshalErr := json.Marshal(rec.Data(), json.Deterministic(true))
			if marshalErr != nil {
				t.Fatalf("marshal %v: %v", rec.Key(), marshalErr)
			}
			rows = append(rows, fmt.Sprintf("%v=%s", rec.Key().ID, encoded))
		}
		sort.Strings(rows)
		parts = append(parts, fmt.Sprintf("%s[%s]", collection, strings.Join(rows, ",")))
	}

	// The windows space-module document itself.
	moduleDoc := dalrecord.NewRecordWithData(parent, new(map[string]any))
	switch err := db.Get(ctx, moduleDoc); {
	case dalrecord.IsNotFound(err):
		parts = append(parts, "module=<absent>")
	case err != nil:
		t.Fatalf("snapshot module doc: %v", err)
	default:
		encoded, _ := json.Marshal(moduleDoc.Data(), json.Deterministic(true))
		parts = append(parts, "module="+string(encoded))
	}

	// And the host Space's linkage record: the mint writes it, a family-side
	// actor must not.
	linkageDoc := dalrecord.NewRecordWithData(
		dbo4spaceus.NewSpaceModuleKey(hostSpaceID, const4linkage.ExtensionID), new(map[string]any))
	switch err := db.Get(ctx, linkageDoc); {
	case dalrecord.IsNotFound(err):
		parts = append(parts, "linkage=<absent>")
	case err != nil:
		t.Fatalf("snapshot linkage doc: %v", err)
	default:
		encoded, _ := json.Marshal(linkageDoc.Data(), json.Deterministic(true))
		parts = append(parts, "linkage="+string(encoded))
	}

	return strings.Join(parts, " | ")
}

// TestSnapshotHostSpaceIsNotVacuous proves the snapshot above actually
// discriminates: a real host-side write must change it. Without this the
// security assertion could pass by comparing two empty strings.
func TestSnapshotHostSpaceIsNotVacuous(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	empty := snapshotHostSpace(t, db, testSchool)

	window := parentWindow("child-a", "mum", "uid-mum")
	seedWindow(t, db, window)
	withRecord := snapshotHostSpace(t, db, testSchool)
	if withRecord == empty {
		t.Fatal("adding a window record did not change the host-space snapshot")
	}

	// A DIFFERENT document in the same space -- the shape the earlier
	// four-field comparison would have missed entirely.
	subjectStateID, err := dal4windowus.NewSubjectStateID()
	if err != nil {
		t.Fatalf("NewSubjectStateID: %v", err)
	}
	entry, err := dal4windowus.NewSubjectStateEntry(testSchool, subjectStateID, &dbo4windowus.SubjectStateDbo{
		HostSpaceID:      testSchool,
		SubjectContactID: "child-a",
		CreatedAt:        testNow,
		CreatedBy:        "uid-staff",
	})
	if err != nil {
		t.Fatalf("NewSubjectStateEntry: %v", err)
	}
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("insert subject state: %v", err)
	}
	if snapshotHostSpace(t, db, testSchool) == withRecord {
		t.Fatal("adding a subject-state document did not change the host-space snapshot")
	}
}

// TestRebuildingTheMirrorPreservesSuppressed: the mirror is derived from the
// record, but `suppressed` is the ONE field the family side owns. A rebuild
// that blanked it would silently re-start a projection the holder had stopped.
func TestRebuildingTheMirrorPreservesSuppressed(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	if err := SetGrantSuppressed(ctx, testFamily, windowID, true); err != nil {
		t.Fatalf("SetGrantSuppressed: %v", err)
	}

	// The host changes the grant, so the mirror is rebuilt from the record.
	window.Scope = []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar}
	syncMirror(t, db, windowID, window)

	mirror := loadMirror(t, db, testFamily, windowID)
	if !mirror.Suppressed {
		t.Fatal("rebuilding the mirror silently un-suppressed the projection")
	}
	if len(mirror.Scope) != 1 {
		t.Fatalf("the rebuild did not pick up the new scope: %+v", mirror.Scope)
	}
}

func TestMirrorFollowsTheRecordsStatus(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	window.Status = dbo4windowus.WindowStatusRevoked
	syncMirror(t, db, windowID, window)

	if got := loadMirror(t, db, testFamily, windowID).Status; got != dbo4windowus.WindowStatusRevoked {
		t.Fatalf("mirror status = %q, want revoked", got)
	}
}

func TestSetGrantSuppressedRefusesAnUnknownGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	err := SetGrantSuppressed(ctx, testFamily, "no-such-window", true)
	if err == nil {
		t.Fatal("suppressing an unknown grant was accepted")
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not a 403: %v", err)
	}
}

// TestSetGrantSuppressedRefusesAnotherFamilysMirrorUniformly: "no such grant"
// and "not your grant" must answer the same way here too, or the mirror
// collection becomes an oracle over other families' window ids.
func TestSetGrantSuppressedRefusesUniformly(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-stranger")
	notYours := SetGrantSuppressed(ctx, testFamily, windowID, true)
	noSuch := SetGrantSuppressed(ctx, testFamily, "0123456789abcdef", true)
	if notYours == nil || noSuch == nil {
		t.Fatal("expected both to be refused")
	}
	if notYours.Error() != noSuch.Error() {
		t.Fatalf("refusals are distinguishable:\n not-yours: %q\n no-such:   %q", notYours, noSuch)
	}
}

func TestSetGrantSuppressedRefusesMalformedInput(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	for _, tt := range []struct {
		name        string
		homeSpaceID coretypes.SpaceID
		windowID    string
	}{
		{"empty home space", "", "wid"},
		{"malformed home space", "Bad Space", "wid"},
		{"empty window id", testFamily, ""},
		{"window id with a separator", testFamily, "a/b"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked instead of refusing: %v", r)
				}
			}()
			if err := SetGrantSuppressed(ctx, tt.homeSpaceID, tt.windowID, true); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

func TestSetGrantSuppressedRequiresAnAuthenticatedCaller(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	// facade.NewContextWithUserID panics on an empty uid, so an unauthenticated
	// caller reaches the facade as a context carrying no UserContext at all.
	err := SetGrantSuppressed(facade.NewContextWithUser(ctxWithDB(db), nil), testFamily, windowID, true)
	if err == nil {
		t.Fatal("an unauthenticated caller was accepted")
	}
	if !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("an unauthenticated caller must be 401, got: %v", err)
	}
}

func TestSaveGrantMirrorRefusesMismatchedContent(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID, err := dal4windowus.NewWindowID(window.SubjectContactID, window.HolderContactID)
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}

	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		sync, loadErr := LoadGrantMirrorTx(ctx, tx, testOther, windowID) // NOT the window's home space
		if loadErr != nil {
			return loadErr
		}
		return sync.SaveTx(ctx, tx, GrantMirrorContent{
			Window:         window,
			HostSpaceTitle: "Bright Notes Music",
			SubjectTitle:   "Ann",
			Now:            testNow,
		})
	})
	if err == nil {
		t.Fatal("a mirror was written into a space that is not the window's home space")
	}
}

func TestSaveGrantMirrorRefusesIncompleteContent(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := "0123456789abcdef"

	for _, tt := range []struct {
		name    string
		content GrantMirrorContent
	}{
		{"nil window", GrantMirrorContent{HostSpaceTitle: "x", SubjectTitle: "y", Now: testNow}},
		{"no host title", GrantMirrorContent{Window: window, SubjectTitle: "y", Now: testNow}},
		{"no subject title", GrantMirrorContent{Window: window, HostSpaceTitle: "x", Now: testNow}},
		{"zero clock", GrantMirrorContent{Window: window, HostSpaceTitle: "x", SubjectTitle: "y"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				sync, loadErr := LoadGrantMirrorTx(ctx, tx, testFamily, windowID)
				if loadErr != nil {
					return loadErr
				}
				return sync.SaveTx(ctx, tx, tt.content)
			})
			if err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

func TestLoadGrantMirrorTxRefusesMalformedAddress(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, loadErr := LoadGrantMirrorTx(ctx, tx, "Bad Space", "wid")
		return loadErr
	})
	if err == nil {
		t.Fatal("a malformed home space id was accepted")
	}
}

func TestSaveTxRefusesWithoutLoad(t *testing.T) {
	// A zero GrantMirrorSync has never read the existing mirror, so saving
	// through it would blank the family-owned `suppressed` flag.
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var sync GrantMirrorSync
		return sync.SaveTx(ctx, tx, GrantMirrorContent{
			Window:         window,
			HostSpaceTitle: "x",
			SubjectTitle:   "y",
			Now:            testNow,
		})
	})
	if err == nil {
		t.Fatal("SaveTx succeeded without a preceding LoadGrantMirrorTx")
	}
}
