package facade4windowus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"

	dalrecord "github.com/dal-go/record"
)

func selfMintRequest() MintWindowRequest {
	return MintWindowRequest{
		HostSpaceID:      testSchool,
		SubjectContactID: "student1",
		HolderContactID:  "student1",
		HolderUserID:     "uid-student",
		Relation:         dbo4windowus.WindowRelationSelf,
		HomeSpaceID:      testFamily,
		Scope:            []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status:           dbo4windowus.WindowStatusActive,
		HostSpaceTitle:   "Bright Notes Music",
		SubjectTitle:     "Ann",
	}
}

func mintCtx(db dal.DB, uid string) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), uid)
}

func countWindows(t *testing.T, db dal.DB, hostSpaceID coretypes.SpaceID) int {
	t.Helper()
	authority := NewWindowAuthority(WithNow(func() time.Time { return time.Now().UTC() }))
	windows, err := authority.WindowsFor(ctxWithDB(db), hostSpaceID, "uid-student")
	if err != nil {
		t.Fatalf("WindowsFor: %v", err)
	}
	return len(windows)
}

func windowEdgeRoles(t *testing.T, db dal.DB, spaceID, relatedSpaceID coretypes.SpaceID) *dbo4linkage.RelatedItem {
	t.Helper()
	data := new(dbo4linkage.WithRelatedAndIDs)
	rec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID), data)
	if err := db.Get(context.Background(), rec); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil
		}
		t.Fatalf("load linkage record: %v", err)
	}
	return dbo4linkage.GetRelatedItemByRef(data.Related, facade4linkage.NewLinkedSpaceItemRef(relatedSpaceID), false)
}

func TestMintWindowCreatesRecordMirrorAndEdge(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	result, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest())
	if err != nil {
		t.Fatalf("MintWindow: %v", err)
	}
	if !result.Created {
		t.Fatal("a first mint did not report Created")
	}

	wantID, err := dal4windowus.NewWindowID("student1", "student1")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	if result.WindowID != wantID {
		t.Fatalf("windowID = %q, want the deterministic id %q", result.WindowID, wantID)
	}
	if result.Window == nil || result.Window.GrantedBy != "uid-staff" {
		t.Fatalf("the record does not record who granted it: %+v", result.Window)
	}
	if result.Window.GrantedAt.IsZero() {
		t.Fatal("grantedAt was not stamped")
	}

	if got := countWindows(t, db, testSchool); got != 1 {
		t.Fatalf("want 1 window, got %d", got)
	}
	mirror := loadMirror(t, db, testFamily, result.WindowID)
	if mirror.HolderUserID != "uid-student" || mirror.Status != dbo4windowus.WindowStatusActive {
		t.Fatalf("mirror was not written from the record: %+v", mirror)
	}
	if edge := windowEdgeRoles(t, db, testSchool, testFamily); edge == nil {
		t.Fatal("the school<->family edge was not applied")
	}
	if edge := windowEdgeRoles(t, db, testFamily, testSchool); edge == nil {
		t.Fatal("the family end of the edge was not applied")
	}
}

// TestMintWindowIsIdempotentOnReClaim is this task's acceptance criterion. A
// double-claimed invite must yield ONE window, not two. The deterministic
// windowID does half of it; reading before inserting does the other half.
func TestMintWindowIsIdempotentOnReClaim(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	first, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest())
	if err != nil {
		t.Fatalf("first mint: %v", err)
	}
	second, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest())
	if err != nil {
		t.Fatalf("re-claim: %v", err)
	}
	if second.WindowID != first.WindowID {
		t.Fatalf("a re-claim produced a second windowID: %q vs %q", second.WindowID, first.WindowID)
	}
	if second.Created {
		t.Fatal("a re-claim reported Created")
	}
	if !second.Window.GrantedAt.Equal(first.Window.GrantedAt) {
		t.Fatal("a re-claim restamped the original grant's audit")
	}
	if got := countWindows(t, db, testSchool); got != 1 {
		t.Fatalf("a re-claim produced %d windows", got)
	}
}

// TestSeveralHoldersOfOneSubjectCoexist is the other half of the deterministic
// id: two guardians can hold one student without colliding.
func TestSeveralHoldersOfOneSubjectCoexist(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	mum := MintWindowRequest{
		HostSpaceID: testSchool, SubjectContactID: "child-a", HolderContactID: "mum",
		HolderUserID: "uid-mum", Relation: dbo4windowus.WindowRelationParent,
		HomeSpaceID: testFamily, Scope: []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status: dbo4windowus.WindowStatusActive, HostSpaceTitle: "Bright Notes", SubjectTitle: "Ann",
	}
	dad := mum
	dad.HolderContactID = "dad"
	dad.HolderUserID = "uid-dad"
	dad.HomeSpaceID = testOther

	mumResult, err := MintWindow(mintCtx(db, "uid-staff"), mum)
	if err != nil {
		t.Fatalf("mint for mum: %v", err)
	}
	dadResult, err := MintWindow(mintCtx(db, "uid-staff"), dad)
	if err != nil {
		t.Fatalf("mint for dad: %v", err)
	}
	if mumResult.WindowID == dadResult.WindowID {
		t.Fatal("two holders of one subject collided on one window")
	}

	authority := NewWindowAuthority()
	for uid, wantSubject := range map[string]string{"uid-mum": "child-a", "uid-dad": "child-a"} {
		windows, listErr := authority.WindowsFor(ctxWithDB(db), testSchool, uid)
		if listErr != nil {
			t.Fatalf("WindowsFor(%s): %v", uid, listErr)
		}
		if len(windows) != 1 || windows[0].Data.SubjectContactID != wantSubject {
			t.Fatalf("%s sees %d windows: %+v", uid, len(windows), windows)
		}
	}
}

// TestMintWindowIsRelationAgnostic: the mint is the ONE place a window is
// created, so it must not be limited to the relation this wave's consumer
// happens to need. Resolving a parent/guardian relation from contact edges is a
// separate task; MINTING one is not.
func TestMintWindowIsRelationAgnostic(t *testing.T) {
	for _, relation := range dbo4windowus.KnownWindowRelations() {
		t.Run(string(relation), func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			request := selfMintRequest()
			request.Relation = relation
			if relation != dbo4windowus.WindowRelationSelf {
				request.HolderContactID = "grown-up"
				request.HolderUserID = "uid-grown-up"
			}
			if _, err := MintWindow(mintCtx(db, "uid-staff"), request); err != nil {
				t.Fatalf("the mint refused relation %q: %v", relation, err)
			}
		})
	}
}

// TestMintWindowRefusesToDeriveTheHomeSpace: the projection target is CHOSEN,
// never derived. Defaulting to "the caller's first family space" iterates a Go
// map and is not even deterministic across runs.
func TestMintWindowRefusesToDeriveTheHomeSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	request := selfMintRequest()
	request.HomeSpaceID = ""
	if _, err := MintWindow(mintCtx(db, "uid-staff"), request); err == nil {
		t.Fatal("a window was minted with no chosen home space")
	}
	if got := countWindows(t, db, testSchool); got != 0 {
		t.Fatalf("a refused mint still wrote %d records", got)
	}
}

func TestMintWindowRefusesMalformedRequests(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*MintWindowRequest)
	}{
		{"malformed host space", func(r *MintWindowRequest) { r.HostSpaceID = "Bad Space" }},
		{"home equals host", func(r *MintWindowRequest) { r.HomeSpaceID = r.HostSpaceID }},
		{"empty subject", func(r *MintWindowRequest) { r.SubjectContactID = "" }},
		{"subject with a separator", func(r *MintWindowRequest) { r.SubjectContactID = "a/b" }},
		{"empty holder contact", func(r *MintWindowRequest) { r.HolderContactID = "" }},
		{"empty holder uid", func(r *MintWindowRequest) { r.HolderUserID = "" }},
		{"unknown relation", func(r *MintWindowRequest) { r.Relation = "cousin" }},
		{"unknown scope", func(r *MintWindowRequest) { r.Scope = []dbo4windowus.WindowScope{"everything"} }},
		{"empty scope", func(r *MintWindowRequest) { r.Scope = nil }},
		{"revoked at birth", func(r *MintWindowRequest) { r.Status = dbo4windowus.WindowStatusRevoked }},
		{"unknown status", func(r *MintWindowRequest) { r.Status = "maybe" }},
		{"no host title", func(r *MintWindowRequest) { r.HostSpaceTitle = "" }},
		{"no subject title", func(r *MintWindowRequest) { r.SubjectTitle = " " }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked instead of refusing: %v", r)
				}
			}()
			db := sneatcoretesting.NewMemoryDB()
			request := selfMintRequest()
			tt.mutate(&request)
			if _, err := MintWindow(mintCtx(db, "uid-staff"), request); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

func TestMintWindowRequiresAnAuthenticatedGranter(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	if _, err := MintWindow(facade.NewContextWithUser(ctxWithDB(db), nil), selfMintRequest()); err == nil {
		t.Fatal("an unauthenticated granter was accepted")
	}
}

// TestMintWindowRefusesToRepointAnExistingGrant: a re-claim is an UPSERT of the
// same grant, not a way to silently move a child's projection into a different
// family Space. Re-targeting is a deliberate host-side act with its own
// surface.
func TestMintWindowRefusesToRepointAnExistingGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	if _, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest()); err != nil {
		t.Fatalf("first mint: %v", err)
	}
	repoint := selfMintRequest()
	repoint.HomeSpaceID = testOther
	if _, err := MintWindow(mintCtx(db, "uid-staff"), repoint); err == nil {
		t.Fatal("a re-claim silently repointed the projection at another space")
	}
	if loadMirror(t, db, testFamily, mustWindowID(t, "student1", "student1")).HostSpaceID != testSchool {
		t.Fatal("the original mirror was disturbed")
	}
}

func TestMintWindowRefusesToChangeTheRelationOfAnExistingGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	request := MintWindowRequest{
		HostSpaceID: testSchool, SubjectContactID: "child-a", HolderContactID: "mum",
		HolderUserID: "uid-mum", Relation: dbo4windowus.WindowRelationParent,
		HomeSpaceID: testFamily, Scope: []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status: dbo4windowus.WindowStatusActive, HostSpaceTitle: "Bright Notes", SubjectTitle: "Ann",
	}
	if _, err := MintWindow(mintCtx(db, "uid-staff"), request); err != nil {
		t.Fatalf("first mint: %v", err)
	}
	request.Relation = dbo4windowus.WindowRelationGuardian
	if _, err := MintWindow(mintCtx(db, "uid-staff"), request); err == nil {
		t.Fatal("a re-claim silently changed the relation of an existing grant")
	}
}

func TestMintWindowRefusesAHolderUserIDThatDiffersFromTheExistingGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	if _, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest()); err != nil {
		t.Fatalf("first mint: %v", err)
	}
	hijack := selfMintRequest()
	hijack.HolderUserID = "uid-someone-else"
	if _, err := MintWindow(mintCtx(db, "uid-staff"), hijack); err == nil {
		t.Fatal("a re-claim moved an existing grant to a different account")
	}
}

// TestMintWindowConvergesAfterAPartialFailure: the record commits before the
// edge, so a failure between them leaves a grant with no edge -- never an edge
// with no grant. Re-running the mint must converge rather than duplicate.
func TestMintWindowConvergesAfterAPartialFailure(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// Exactly the state a mid-mint failure leaves: the authoritative record is
	// there, the edge is not.
	windowID := seedWindow(t, db, &dbo4windowus.WindowDbo{
		HostSpaceID: testSchool, SubjectContactID: "student1", HolderContactID: "student1",
		HolderUserID: "uid-student", Relation: dbo4windowus.WindowRelationSelf,
		HomeSpaceID: testFamily, Scope: []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status: dbo4windowus.WindowStatusActive, GrantedAt: testNow, GrantedBy: "uid-staff",
	})
	if windowEdgeRoles(t, db, testSchool, testFamily) != nil {
		t.Fatal("the fixture already has an edge")
	}

	result, err := MintWindow(mintCtx(db, "uid-staff"), selfMintRequest())
	if err != nil {
		t.Fatalf("converging mint: %v", err)
	}
	if result.Created {
		t.Fatal("the converging mint created a second record")
	}
	if result.WindowID != windowID {
		t.Fatalf("windowID changed: %q vs %q", result.WindowID, windowID)
	}
	if windowEdgeRoles(t, db, testSchool, testFamily) == nil {
		t.Fatal("re-running the mint did not converge the missing edge")
	}
	loadMirror(t, db, testFamily, windowID) // fails the test if the mirror is missing
	if got := countWindows(t, db, testSchool); got != 1 {
		t.Fatalf("converging produced %d windows", got)
	}
}

func TestMintWindowStampsExpiry(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	request := selfMintRequest()
	request.ExpiresAt = time.Now().UTC().Add(48 * time.Hour)
	result, err := MintWindow(mintCtx(db, "uid-staff"), request)
	if err != nil {
		t.Fatalf("MintWindow: %v", err)
	}
	if !result.Window.ExpiresAt.Equal(request.ExpiresAt) {
		t.Fatalf("expiry was not stored: %v", result.Window.ExpiresAt)
	}
}

func TestMintWindowAcceptsAPendingGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	request := selfMintRequest()
	request.Status = dbo4windowus.WindowStatusPending
	result, err := MintWindow(mintCtx(db, "uid-staff"), request)
	if err != nil {
		t.Fatalf("MintWindow: %v", err)
	}
	if result.Window.Status != dbo4windowus.WindowStatusPending {
		t.Fatalf("status = %q", result.Window.Status)
	}
	// A pending grant discloses nothing.
	if got := countWindows(t, db, testSchool); got != 0 {
		t.Fatalf("a pending grant disclosed through the authority port (%d windows)", got)
	}
}

func TestMintWindowDefaultsStatusToPending(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	request := selfMintRequest()
	request.Status = ""
	result, err := MintWindow(mintCtx(db, "uid-staff"), request)
	if err != nil {
		t.Fatalf("MintWindow: %v", err)
	}
	if result.Window.Status != dbo4windowus.WindowStatusPending {
		t.Fatalf("an unspecified status must fail SAFE (pending), got %q", result.Window.Status)
	}
}

func mustWindowID(t *testing.T, subject, holder string) string {
	t.Helper()
	id, err := dal4windowus.NewWindowID(subject, holder)
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	return id
}
