package facade4windowus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestNilTransactionsAreRefusedNotDereferenced(t *testing.T) {
	ctx := context.Background()
	if _, err := LoadGrantMirrorTx(ctx, nil, testFamily, "wid"); err == nil {
		t.Fatal("LoadGrantMirrorTx accepted a nil read session")
	}
	var sync GrantMirrorSync
	if err := sync.SaveTx(ctx, nil, GrantMirrorContent{}); err == nil {
		t.Fatal("SaveTx accepted a nil transaction")
	}
	err := WindowSpaceLinkAuthorizer{}.AuthorizeSpaceLink(ctx, nil, facade4linkage.SpaceLinkAuthorizationRequest{})
	if err == nil {
		t.Fatal("AuthorizeSpaceLink accepted a nil transaction")
	}
}

func TestAuthorizeSpaceLinkRefusesAnEmptyActor(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return WindowSpaceLinkAuthorizer{}.AuthorizeSpaceLink(ctx, tx, facade4linkage.SpaceLinkAuthorizationRequest{
			SourceSpaceID: testSchool,
			TargetSpaceID: testFamily,
			Action:        dto4linkage.SpaceLinkActionAdd,
		})
	})
	if !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("an empty actor must be 401, got %v", err)
	}
}

func TestAuthorizeSpaceLinkRefusesAMalformedProofAddress(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return WindowSpaceLinkAuthorizer{}.AuthorizeSpaceLink(ctx, tx, facade4linkage.SpaceLinkAuthorizationRequest{
			ActorID:       "uid-mum",
			SourceSpaceID: "Bad Space",
			TargetSpaceID: testFamily,
			Action:        dto4linkage.SpaceLinkActionAdd,
			Roles: dto4linkage.SpaceLinkRolePair{
				Source: const4windowus.SpaceLinkRoleWindowHost,
				Target: const4windowus.SpaceLinkRoleWindowHome,
			},
			Proof: dto4linkage.SpaceLinkProof{ID: "wid"},
		})
	})
	if !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("a malformed host space id must be refused, got %v", err)
	}
}

func TestAuthorizeSpaceLinkRefusesAPaddedProof(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	command := windowLinkCommand(" " + windowID)
	if err := applyWindowLink(db, "uid-mum", command); err == nil {
		t.Fatal("a padded proof id was accepted")
	}
}

// TestAuthorizeSpaceLinkSurfacesACorruptedRecord: a stored record that no longer
// validates must fail loudly rather than be treated as "no window" (which would
// read as a policy refusal) or as a valid one.
func TestAuthorizeSpaceLinkSurfacesACorruptedRecord(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := "0123456789abcdef"
	entry, err := dal4windowus.NewWindowEntry(testSchool, windowID, &dbo4windowus.WindowDbo{
		HostSpaceID: testSchool, SubjectContactID: "child-a", HolderContactID: "mum",
		HolderUserID: "uid-mum", Relation: dbo4windowus.WindowRelationParent,
		HomeSpaceID: testFamily,
		// No scope at all: a record that cannot be valid.
		Status: dbo4windowus.WindowStatusActive, GrantedAt: testNow, GrantedBy: "uid-staff",
	})
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}
	// Write it past validation, the way a corrupted or hand-edited document
	// would arrive.
	raw := dalrecord.NewRecordWithData(entry.Key, map[string]any{
		"hostSpaceID": string(testSchool), "subjectContactID": "child-a",
		"holderContactID": "mum", "holderUserID": "uid-mum", "relation": "parent",
		"homeSpaceID": string(testFamily), "status": "active",
		"grantedAt": testNow, "grantedBy": "uid-staff",
	})
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, raw)
	}); err != nil {
		t.Fatalf("seed corrupted record: %v", err)
	}

	err = applyWindowLink(db, "uid-mum", windowLinkCommand(windowID))
	if err == nil {
		t.Fatal("a corrupted window record authorized a Space link")
	}
	if errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("a corrupted record was reported as a policy refusal: %v", err)
	}
}

// TestMintReportsARecordCommittedWithoutItsEdge is the failure mode the
// two-transaction ordering deliberately produces: never an edge without a
// grant. Here the edge cannot be applied because the two Spaces already carry a
// DIFFERENT directed role pair, which Linkage refuses to merge.
func TestMintReportsARecordCommittedWithoutItsEdge(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()

	// Somebody else's edge between the same two Spaces, with other roles.
	foreign := dto4linkage.SpaceLinkCommand{
		SourceSpaceID: testSchool,
		TargetSpaceID: testFamily,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles:         dto4linkage.SpaceLinkRolePair{Source: "someRole", Target: "otherRole"},
	}
	linker := facade4linkage.NewSpaceLinkFacade(alwaysAllowAuthorizer{})
	if err := linker.Apply(mintCtx(db, "uid-admin"), foreign); err != nil {
		t.Fatalf("seed foreign edge: %v", err)
	}

	_, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest())
	if err == nil {
		t.Fatal("the mint reported success although the edge could not be applied")
	}
	// The record must be there: the system fails TOWARDS the authoritative
	// grant, never towards a phantom one.
	if got := countWindows(t, db, testSchool); got != 1 {
		t.Fatalf("the record was not committed before the edge: %d windows", got)
	}
}

type alwaysAllowAuthorizer struct{}

func (alwaysAllowAuthorizer) AuthorizeSpaceLink(
	context.Context, dal.ReadwriteTransaction, facade4linkage.SpaceLinkAuthorizationRequest,
) error {
	return nil
}

// TestWindowsForIgnoresAMisParentedRow is defence in depth: the query is
// parent-scoped, but a row whose own hostSpaceID disagrees with the collection
// it sits in is corrupt, and a corrupt row must not disclose.
func TestWindowsForIgnoresAMisParentedRow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	misparented := parentWindow("child-a", "mum", "uid-mum")
	misparented.HostSpaceID = "school2" // stored under school1's collection below
	entry, err := dal4windowus.NewWindowEntry(testSchool, "0123456789abcdef", misparented)
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	authority := NewWindowAuthority(WithNow(fixedNow))
	windows, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	if len(windows) != 0 {
		t.Fatalf("a mis-parented row disclosed: %+v", windows[0].Data)
	}
}

func TestSetGrantSuppressedIsANoOpWhenAlreadyAtTheDesiredValue(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	windowID := seedWindow(t, db, window)
	syncMirror(t, db, windowID, window)

	ctx := facade.NewContextWithUserID(ctxWithDB(db), "uid-mum")
	if err := SetGrantSuppressed(ctx, testFamily, windowID, false); err != nil {
		t.Fatalf("a no-op suppression failed: %v", err)
	}
	if err := SetGrantSuppressed(ctx, testFamily, windowID, true); err != nil {
		t.Fatalf("suppress: %v", err)
	}
	before := loadMirror(t, db, testFamily, windowID).UpdatedAt
	time.Sleep(time.Millisecond)
	if err := SetGrantSuppressed(ctx, testFamily, windowID, true); err != nil {
		t.Fatalf("repeat suppress: %v", err)
	}
	if got := loadMirror(t, db, testFamily, windowID).UpdatedAt; !got.Equal(before) {
		t.Fatal("a no-op suppression still rewrote the mirror")
	}
}

func TestConflictWithNamesEveryIdentityField(t *testing.T) {
	base := func() *dbo4windowus.WindowDbo {
		return &dbo4windowus.WindowDbo{
			HostSpaceID: testSchool, SubjectContactID: "child-a", HolderContactID: "mum",
			HolderUserID: "uid-mum", Relation: dbo4windowus.WindowRelationParent,
			HomeSpaceID: testFamily, Scope: []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
			Status: dbo4windowus.WindowStatusActive, GrantedAt: testNow, GrantedBy: "uid-staff",
		}
	}
	if err := conflictWith(base(), base()); err != nil {
		t.Fatalf("identical grants conflicted: %v", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*dbo4windowus.WindowDbo)
	}{
		{"home space", func(v *dbo4windowus.WindowDbo) { v.HomeSpaceID = testOther }},
		{"relation", func(v *dbo4windowus.WindowDbo) { v.Relation = dbo4windowus.WindowRelationGuardian }},
		{"holder account", func(v *dbo4windowus.WindowDbo) { v.HolderUserID = "uid-other" }},
		{"host space", func(v *dbo4windowus.WindowDbo) { v.HostSpaceID = "school2" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			incoming := base()
			tt.mutate(incoming)
			if err := conflictWith(base(), incoming); err == nil {
				t.Fatalf("a changed %s did not conflict", tt.name)
			}
		})
	}
	// Scope and status are the host's to change through their own surfaces, so
	// they are deliberately NOT identity.
	changedScope := base()
	changedScope.Scope = append(changedScope.Scope, dbo4windowus.WindowScopeAttendance)
	changedScope.Status = dbo4windowus.WindowStatusSuspended
	if err := conflictWith(base(), changedScope); err != nil {
		t.Fatalf("scope/status must not be treated as identity: %v", err)
	}
}

func TestReadWindowTxRefusesAMalformedAddress(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, readErr := readWindowTx(ctx, tx, "Bad Space", "wid")
		return readErr
	})
	if err == nil {
		t.Fatal("readWindowTx accepted a malformed host space id")
	}
}
