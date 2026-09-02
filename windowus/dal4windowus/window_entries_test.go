package dal4windowus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func newValidWindowDbo() *dbo4windowus.WindowDbo {
	return &dbo4windowus.WindowDbo{
		HostSpaceID:      "school1",
		SubjectContactID: "student1",
		HolderContactID:  "student1",
		HolderUserID:     "uid-student",
		Relation:         dbo4windowus.WindowRelationSelf,
		HomeSpaceID:      "family1",
		Scope:            []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status:           dbo4windowus.WindowStatusActive,
		GrantedAt:        time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
		GrantedBy:        "uid-staff",
	}
}

func TestWindowEntryRoundTrip(t *testing.T) {
	windowID, err := NewWindowID("student1", "student1")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	entry, err := NewWindowEntry("school1", windowID, newValidWindowDbo())
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}

	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	if err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	key, err := NewWindowKey("school1", windowID)
	if err != nil {
		t.Fatalf("NewWindowKey: %v", err)
	}
	loaded := dalrecord.NewRecordWithData(key, new(dbo4windowus.WindowDbo))
	if err = db.Get(ctx, loaded); err != nil {
		t.Fatalf("get: %v", err)
	}
	dbo, ok := loaded.Data().(*dbo4windowus.WindowDbo)
	if !ok {
		t.Fatalf("loaded record data is %T", loaded.Data())
	}
	if dbo.HolderUserID != "uid-student" || dbo.HomeSpaceID != "family1" {
		t.Fatalf("round-trip mismatch: %+v", dbo)
	}
}

func TestNewEntriesRefuseMalformedAddresses(t *testing.T) {
	if _, err := NewWindowEntry("", "wid", newValidWindowDbo()); err == nil {
		t.Fatal("NewWindowEntry accepted an empty hostSpaceID")
	}
	if _, err := NewWindowEntry("school1", "", newValidWindowDbo()); err == nil {
		t.Fatal("NewWindowEntry accepted an empty windowID")
	}
	if _, err := NewSubjectStateEntry("BAD SPACE", "sid", nil); err == nil {
		t.Fatal("NewSubjectStateEntry accepted a malformed hostSpaceID")
	}
	if _, err := NewGrantMirrorEntry("family1", "a/b", nil); err == nil {
		t.Fatal("NewGrantMirrorEntry accepted a windowID with a path separator")
	}
}

func TestNewEntriesAllocateWhenDboIsNil(t *testing.T) {
	entry, err := NewWindowEntry("school1", "wid", nil)
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}
	if entry.Data == nil {
		t.Fatal("a nil dbo must be replaced by an allocated one, not stored as nil")
	}
	subject, err := NewSubjectStateEntry("school1", "sid", nil)
	if err != nil {
		t.Fatalf("NewSubjectStateEntry: %v", err)
	}
	if subject.Data == nil {
		t.Fatal("nil subject-state dbo was stored")
	}
	mirror, err := NewGrantMirrorEntry("family1", "wid", nil)
	if err != nil {
		t.Fatalf("NewGrantMirrorEntry: %v", err)
	}
	if mirror.Data == nil {
		t.Fatal("nil mirror dbo was stored")
	}
}

func TestSubjectStateAndMirrorKeysLandInTheirOwnCollections(t *testing.T) {
	subjectKey, err := NewSubjectStateKey("school1", "s-abc")
	if err != nil {
		t.Fatalf("NewSubjectStateKey: %v", err)
	}
	if subjectKey.Collection() != "subjects" {
		t.Fatalf("subject state collection = %q", subjectKey.Collection())
	}
	mirrorKey, err := NewGrantMirrorKey("family1", "wid")
	if err != nil {
		t.Fatalf("NewGrantMirrorKey: %v", err)
	}
	if mirrorKey.Collection() != "grants" {
		t.Fatalf("mirror collection = %q", mirrorKey.Collection())
	}
}
