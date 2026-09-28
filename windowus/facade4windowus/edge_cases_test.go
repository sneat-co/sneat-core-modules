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
	"github.com/sneat-co/sneat-go-core/coretypes"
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

type faultyTx struct {
	dal.ReadwriteTransaction
	failGet              bool
	failInsert           bool
	nilData              bool
	getCounts            int
	failOnGet            int
	failInsertCollection string
}

func (f *faultyTx) Get(ctx context.Context, record dalrecord.Record) error {
	f.getCounts++
	if f.failGet || (f.failOnGet > 0 && f.getCounts == f.failOnGet) {
		return errors.New("simulated tx.Get failure")
	}
	if f.nilData {
		return nil
	}
	return f.ReadwriteTransaction.Get(ctx, record)
}

func (f *faultyTx) Insert(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
	if f.failInsert || (f.failInsertCollection != "" && record.Key().Collection() == f.failInsertCollection) {
		return errors.New("simulated tx.Insert failure")
	}
	return f.ReadwriteTransaction.Insert(ctx, record, options...)
}

type faultyDB struct {
	dal.DB
	failGet              bool
	failInsert           bool
	failOnGet            int
	failInsertCollection string
}

func (f faultyDB) RunReadwriteTransaction(ctx context.Context, ftx func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		wrapped := &faultyTx{
			ReadwriteTransaction: tx,
			failGet:              f.failGet,
			failInsert:           f.failInsert,
			failOnGet:            f.failOnGet,
			failInsertCollection: f.failInsertCollection,
		}
		return ftx(txCtx, wrapped)
	}, options...)
}

func TestLoadGrantMirrorTx_GetError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ftx := &faultyTx{ReadwriteTransaction: tx, failGet: true}
		_, err := LoadGrantMirrorTx(ctx, ftx, testFamily, "wid")
		if err == nil {
			t.Fatal("expected error")
		}
		return nil
	})
}

func TestGrantMirrorSync_SaveTx_NilTx(t *testing.T) {
	sync := GrantMirrorSync{loaded: true}
	if err := sync.SaveTx(context.Background(), nil, GrantMirrorContent{Window: &dbo4windowus.WindowDbo{}}); err == nil {
		t.Fatal("expected error on nil tx")
	}
}

func TestGrantMirrorSync_SaveTx_InvalidWindow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		sync := GrantMirrorSync{loaded: true}
		if err := sync.SaveTx(ctx, tx, GrantMirrorContent{Window: &dbo4windowus.WindowDbo{}}); err == nil {
			t.Fatal("expected error on invalid window")
		}
		return nil
	})
}

func TestGrantMirrorSync_SaveTx_InvalidDbo(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		sync := GrantMirrorSync{loaded: true, homeSpaceID: testFamily, windowID: ""}
		if err := sync.SaveTx(ctx, tx, GrantMirrorContent{
			Window:         window,
			HostSpaceTitle: "School",
			SubjectTitle:   "Child",
			Now:            testNow,
		}); err == nil {
			t.Fatal("expected error on empty windowID")
		}
		return nil
	})
}

func TestGrantMirrorSync_SaveTx_InvalidEntry(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		sync := GrantMirrorSync{loaded: true, homeSpaceID: testFamily, windowID: "bad/id"}
		if err := sync.SaveTx(ctx, tx, GrantMirrorContent{
			Window:         window,
			HostSpaceTitle: "School",
			SubjectTitle:   "Child",
			Now:            testNow,
		}); err == nil {
			t.Fatal("expected error on invalid windowID")
		}
		return nil
	})
}

func TestSetGrantSuppressed_LoadMirrorError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	fdb := faultyDB{DB: db, failGet: true}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), fdb), "uid-mum")
	if err := SetGrantSuppressed(ctx, testFamily, "0123456789abcdef", true); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_NewWindowIDError(t *testing.T) {
	prev := newWindowID
	defer func() { newWindowID = prev }()
	newWindowID = func(s, h string) (string, error) {
		return "", errors.New("simulated newWindowID error")
	}
	db, minter := newMintWorld(t)
	ctx := mintCtx(db, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_ReadWindowTxError(t *testing.T) {
	db, minter := newMintWorld(t)
	fdb := faultyDB{DB: db, failGet: true}
	ctx := mintCtx(fdb, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_LoadGrantMirrorTxError(t *testing.T) {
	db, minter := newMintWorld(t)
	fdb := faultyDB{DB: db, failOnGet: 2}
	ctx := mintCtx(fdb, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_AssertHolderIsInHomeSpaceTxError(t *testing.T) {
	db, minter := newMintWorld(t)
	fdb := faultyDB{DB: db, failOnGet: 3}
	ctx := mintCtx(fdb, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_NewWindowEntryError(t *testing.T) {
	prev := newWindowEntry
	defer func() { newWindowEntry = prev }()
	newWindowEntry = func(h coretypes.SpaceID, w string, d *dbo4windowus.WindowDbo) (dal4windowus.WindowEntry, error) {
		return dal4windowus.WindowEntry{}, errors.New("simulated newWindowEntry error")
	}
	db, minter := newMintWorld(t)
	ctx := mintCtx(db, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestMintWindow_InsertError(t *testing.T) {
	db, minter := newMintWorld(t)
	fdb := faultyDB{DB: db, failInsertCollection: const4windowus.WindowsCollection}
	ctx := mintCtx(fdb, "uid-staff")
	if _, err := minter.Mint(ctx, selfMintRequest()); err == nil {
		t.Fatal("expected error")
	}
}

func TestReadWindowTx_StoredInvalid(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := "0123456789abcdef"
	entry, err := dal4windowus.NewWindowEntry(testSchool, windowID, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := dalrecord.NewRecordWithData(entry.Key, map[string]any{
		"hostSpaceID": string(testSchool),
	})
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, raw)
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, readErr := readWindowTx(ctx, tx, testSchool, windowID)
		if readErr == nil {
			t.Fatal("expected error for stored invalid window")
		}
		return nil
	})
}

func TestReadWindowTx_GetError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ftx := &faultyTx{ReadwriteTransaction: tx, failGet: true}
		_, _, err := readWindowTx(ctx, ftx, testSchool, "0123456789abcdef")
		if err == nil {
			t.Fatal("expected error")
		}
		return nil
	})
}

func TestMintWindowRequest_InvalidHomeSpace(t *testing.T) {
	req := selfMintRequest()
	req.HomeSpaceID = "invalid space with spaces"
	if _, err := req.newWindowDbo("uid-staff", time.Now()); err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowAuthority_ExecuteQueryError(t *testing.T) {
	prev := executeQueryAndReadAllToRecords
	defer func() { executeQueryAndReadAllToRecords = prev }()
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return nil, errors.New("simulated query error")
	}
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowAuthority_CorruptedData(t *testing.T) {
	prev := executeQueryAndReadAllToRecords
	defer func() { executeQueryAndReadAllToRecords = prev }()
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		rec := dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(const4windowus.WindowsCollection, "w1"), "not-a-window-dbo")
		return []dalrecord.Record{rec}, nil
	}
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowAuthority_NonStringKeyID(t *testing.T) {
	prev := executeQueryAndReadAllToRecords
	defer func() { executeQueryAndReadAllToRecords = prev }()
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		dbo := parentWindow("child-a", "mum", "uid-mum")
		rec := dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(const4windowus.WindowsCollection, 12345), dbo)
		return []dalrecord.Record{rec}, nil
	}
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	_, err := authority.WindowsFor(ctxWithDB(db), testSchool, "uid-mum")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowAuthority_AuthorizeSubjects_WindowsForError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	req := SubjectAccessRequest{
		HostSpaceID:  testSchool,
		CallerUserID: " uid-mum ",
		Scope:        dbo4windowus.WindowScopeCalendar,
	}
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), req)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowAuthority_AuthorizeSubjects_PermittedEmpty(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	authority := NewWindowAuthority(WithNow(fixedNow))
	req := SubjectAccessRequest{
		HostSpaceID:  testSchool,
		CallerUserID: "uid-mum",
		Scope:        dbo4windowus.WindowScopeCalendar,
	}
	_, err := authority.AuthorizeSubjects(ctxWithDB(db), req)
	if !errors.Is(err, ErrWindowAccessDenied) {
		t.Fatalf("expected ErrWindowAccessDenied, got %v", err)
	}
}

func TestAuthorizeSpaceLink_GetError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ftx := &faultyTx{ReadwriteTransaction: tx, failGet: true}
		err := WindowSpaceLinkAuthorizer{}.AuthorizeSpaceLink(ctx, ftx, facade4linkage.SpaceLinkAuthorizationRequest{
			ActorID:       "uid-mum",
			SourceSpaceID: testSchool,
			TargetSpaceID: testFamily,
			Action:        dto4linkage.SpaceLinkActionAdd,
			Roles: dto4linkage.SpaceLinkRolePair{
				Source: const4windowus.SpaceLinkRoleWindowHost,
				Target: const4windowus.SpaceLinkRoleWindowHome,
			},
			Proof: dto4linkage.SpaceLinkProof{ID: "0123456789abcdef"},
		})
		if err == nil {
			t.Fatal("expected error")
		}
		return nil
	})
}

func TestAuthorizeSpaceLink_NilData(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	prev := newWindowEntry
	defer func() { newWindowEntry = prev }()
	newWindowEntry = func(h coretypes.SpaceID, w string, d *dbo4windowus.WindowDbo) (dal4windowus.WindowEntry, error) {
		entry, _ := dal4windowus.NewWindowEntry(h, w, d)
		entry.Data = nil
		return entry, nil
	}
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := WindowSpaceLinkAuthorizer{}.AuthorizeSpaceLink(ctx, tx, facade4linkage.SpaceLinkAuthorizationRequest{
			ActorID:       "uid-mum",
			SourceSpaceID: testSchool,
			TargetSpaceID: testFamily,
			Action:        dto4linkage.SpaceLinkActionAdd,
			Roles: dto4linkage.SpaceLinkRolePair{
				Source: const4windowus.SpaceLinkRoleWindowHost,
				Target: const4windowus.SpaceLinkRoleWindowHome,
			},
			Proof: dto4linkage.SpaceLinkProof{ID: windowID},
		})
		if !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
			t.Fatalf("expected ErrSpaceLinkNotAuthorizedByAWindow, got %v", err)
		}
		return nil
	})
}
