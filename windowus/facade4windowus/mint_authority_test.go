package facade4windowus

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// spaceRoleAuthority is a real in-memory implementation of the SAME contract
// production uses (contract4spaceus.AccessAuthority), reading the space records
// this test seeds. It is not a mock of the code under test: it stands in for
// facade4spaceus.CurrentSpaceAccessAuthority, which lives in another package and
// needs full user records, and it answers from actual seeded state rather than
// from a script.
type spaceRoleAuthority struct {
	db dal.DB
	// roles is spaceID -> uid -> roles held.
	roles map[coretypes.SpaceID]map[string][]string
}

func newSpaceRoleAuthority(db dal.DB) *spaceRoleAuthority {
	return &spaceRoleAuthority{db: db, roles: map[coretypes.SpaceID]map[string][]string{}}
}

func (a *spaceRoleAuthority) grant(spaceID coretypes.SpaceID, uid string, roles ...string) {
	if a.roles[spaceID] == nil {
		a.roles[spaceID] = map[string][]string{}
	}
	a.roles[spaceID][uid] = append(a.roles[spaceID][uid], roles...)
}

func (a *spaceRoleAuthority) VerifyActiveOrdinarySpace(context.Context, coretypes.SpaceID, string) error {
	return nil
}

func (a *spaceRoleAuthority) AuthorizeCurrentRoles(
	_ context.Context, spaceID coretypes.SpaceID, actorID string, required []string,
) error {
	held := a.roles[spaceID][actorID]
	for _, want := range required {
		for _, got := range held {
			if got == want {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %q holds none of %v on %s", facade.ErrUnauthorized, actorID, required, spaceID)
}

var _ contract4spaceus.AccessAuthority = (*spaceRoleAuthority)(nil)

// seedSpace inserts a space record whose userIDs are the given members. The
// home-side authority check reads exactly this.
func seedSpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, members ...string) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	space.Data.Type = coretypes.SpaceTypeFamily
	space.Data.Status = dbmodels.StatusActive
	space.Data.Title = string(spaceID)
	space.Data.UserIDs = members
	space.Data.CreatedAt = testNow
	space.Data.CreatedBy = members[0]
	space.Data.UpdatedAt = testNow
	space.Data.UpdatedBy = members[0]
	space.Data.Version = 1
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, space.Record)
	}); err != nil {
		t.Fatalf("seed space %s: %v", spaceID, err)
	}
}

// newAuthorizedMintWorld builds the ordinary happy-path world: a school whose
// owner is uid-staff, and a family space the holder is a member of.
func newAuthorizedMintWorld(t *testing.T, holderUID string) (dal.DB, WindowMinter) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, testFamily, holderUID)
	authority := newSpaceRoleAuthority(db)
	authority.grant(testSchool, "uid-staff", const4contactus.SpaceMemberRoleOwner)
	return db, NewWindowMinter(authority)
}

// TestMintRefusesACallerWithNoHostAuthority is merge-blocking finding B1's first
// half. Before the fix, a caller who held no role, contact or membership
// anywhere in the host Space minted a window successfully, because the only
// check was "somebody is signed in" and the guarantee lived in a docstring.
func TestMintRefusesACallerWithNoHostAuthority(t *testing.T) {
	db, minter := newAuthorizedMintWorld(t, "uid-student")

	_, err := minter.Mint(mintCtx(db, "uid-total-stranger"), selfMintRequest())
	if err == nil {
		t.Fatal("a caller with no authority in the host space minted a window")
	}
	assertHostAuthorityRefusalIsA403(t, err)
	if got := countWindows(t, db, testSchool); got != 0 {
		t.Fatalf("the refused mint wrote %d records", got)
	}
	if windowEdgeRoles(t, db, testSchool, testFamily) != nil {
		t.Fatal("the refused mint wrote a Space edge")
	}
}

// TestMintRefusesAHostRoleThatIsNotOwner keeps the host check honest: holding
// SOME role is not holding the granting role.
func TestMintRefusesAHostRoleThatIsNotOwner(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, testFamily, "uid-student")
	authority := newSpaceRoleAuthority(db)
	authority.grant(testSchool, "uid-teaching-assistant", const4contactus.SpaceMemberRoleMember)

	_, err := NewWindowMinter(authority).Mint(mintCtx(db, "uid-teaching-assistant"), selfMintRequest())
	if err == nil {
		t.Fatal("a non-owner granted a window over a child's data")
	}
	assertHostAuthorityRefusalIsA403(t, err)
	if countWindows(t, db, testSchool) != 0 {
		t.Fatal("the refused mint wrote a record")
	}
}

// TestMintRefusesAHomeSpaceTheHolderIsNotIn is merge-blocking finding B1's
// second half, and the one that matters most once the projector ships.
//
// Before the fix, a mint naming an arbitrary Space id wrote a mirror there --
// carrying two CALLER-SUPPLIED display strings the family app renders -- and a
// windowHost/windowHome edge in that same stranger Space. WINDOW-MODEL §3
// defines the home Space as "the holder's own Space"; nothing checked it.
func TestMintRefusesAHomeSpaceTheHolderIsNotIn(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, testFamily, "uid-student")
	seedSpace(t, db, testOther, "uid-someone-else") // a real space, but not the holder's
	authority := newSpaceRoleAuthority(db)
	authority.grant(testSchool, "uid-staff", const4contactus.SpaceMemberRoleOwner)

	request := selfMintRequest()
	request.HomeSpaceID = testOther
	request.HostSpaceTitle = "Totally Legit School <phish>"
	request.SubjectTitle = "Click here"

	_, err := NewWindowMinter(authority).Mint(mintCtx(db, "uid-staff"), request)
	if err == nil {
		t.Fatal("a window was aimed at a space the holder has no relationship with")
	}
	if !errors.Is(err, ErrHomeSpaceIsNotTheHolders) {
		t.Fatalf("wrong refusal: %v", err)
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not a 403: %v", err)
	}
	assertNoMirror(t, db, testOther, mustWindowID(t, "student1", "student1"))
	if windowEdgeRoles(t, db, testOther, testSchool) != nil {
		t.Fatal("a Space edge was written into a stranger's space")
	}
	if countWindows(t, db, testSchool) != 0 {
		t.Fatal("the refused mint wrote a record")
	}
}

// TestMintRefusesAHomeSpaceThatDoesNotExist: the refusal is the same one, so it
// discloses nothing about which Space ids are real.
func TestMintRefusesAHomeSpaceThatDoesNotExist(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, testFamily, "uid-student")
	seedSpace(t, db, testOther, "uid-someone-else")
	authority := newSpaceRoleAuthority(db)
	authority.grant(testSchool, "uid-staff", const4contactus.SpaceMemberRoleOwner)

	notYours := selfMintRequest()
	notYours.HomeSpaceID = testOther
	_, notYoursErr := NewWindowMinter(authority).Mint(mintCtx(db, "uid-staff"), notYours)

	noSuch := selfMintRequest()
	noSuch.HomeSpaceID = "nosuchspace"
	_, noSuchErr := NewWindowMinter(authority).Mint(mintCtx(db, "uid-staff"), noSuch)

	if notYoursErr == nil || noSuchErr == nil {
		t.Fatal("expected both to be refused")
	}
	if notYoursErr.Error() != noSuchErr.Error() {
		t.Fatalf("refusals are distinguishable:\n not-yours: %q\n no-such:   %q", notYoursErr, noSuchErr)
	}
}

// TestMintReadsHomeMembershipInsideTheTransaction: removing the holder from the
// home Space stops the next mint, so the check is against live state rather
// than a value cached at wiring time.
func TestMintReadsHomeMembershipInsideTheTransaction(t *testing.T) {
	db, minter := newAuthorizedMintWorld(t, "uid-student")
	if _, err := minter.Mint(mintCtx(db, "uid-staff"), selfMintRequest()); err != nil {
		t.Fatalf("first mint: %v", err)
	}

	// The holder leaves the family space.
	space := dbo4spaceus.NewSpaceEntry(testFamily)
	if err := db.Get(context.Background(), space.Record); err != nil {
		t.Fatalf("get space: %v", err)
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("userIDs", []string{"uid-someone-else"})})
	}); err != nil {
		t.Fatalf("update space: %v", err)
	}

	if _, err := minter.Mint(mintCtx(db, "uid-staff"), selfMintRequest()); !errors.Is(err, ErrHomeSpaceIsNotTheHolders) {
		t.Fatalf("a re-claim ignored the holder leaving the home space: %v", err)
	}
}

func TestNewWindowMinterRefusesANilAuthority(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("NewWindowMinter accepted a nil AccessAuthority")
		}
	}()
	_ = NewWindowMinter(nil)
}

func TestMintWithoutAnAuthorityIsRefusedNotDereferenced(t *testing.T) {
	db, _ := newAuthorizedMintWorld(t, "uid-student")
	var zero WindowMinter // never built through the constructor
	if _, err := zero.Mint(mintCtx(db, "uid-staff"), selfMintRequest()); err == nil {
		t.Fatal("a zero-value minter minted a window")
	}
}

func assertNoMirror(t *testing.T, db dal.DB, homeSpaceID coretypes.SpaceID, windowID string) {
	t.Helper()
	if hasGrantMirror(t, db, homeSpaceID, windowID) {
		t.Fatalf("a mirror was written into %s", homeSpaceID)
	}
}

var _ = dbo4windowus.WindowStatusActive

// TestAssertHolderIsInHomeSpaceRefusesMalformedInput exercises the home-side
// guard's own validate-before-deref branches directly. Mint validates the home
// space id before reaching it, so these are defensive -- and defensive checks
// that nothing ever runs are the ones that turn out to be wrong.
func TestAssertHolderIsInHomeSpaceRefusesMalformedInput(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	for _, tt := range []struct {
		name        string
		homeSpaceID coretypes.SpaceID
		holderUID   string
	}{
		{"empty home space", "", "uid-mum"},
		{"malformed home space", "Bad Space", "uid-mum"},
		{"empty holder uid", testFamily, ""},
		{"padded holder uid", testFamily, "  "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panicked instead of refusing: %v", r)
				}
			}()
			err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return assertHolderIsInHomeSpaceTx(ctx, tx, tt.homeSpaceID, tt.holderUID)
			})
			if err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

// TestAssertHolderIsInHomeSpaceAcceptsAMember is the positive half, so the
// guard cannot pass by refusing everything.
func TestAssertHolderIsInHomeSpaceAcceptsAMember(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, testFamily, "uid-mum", "uid-dad")
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return assertHolderIsInHomeSpaceTx(ctx, tx, testFamily, "uid-dad")
	}); err != nil {
		t.Fatalf("a real member of the home space was refused: %v", err)
	}
}

// assertHostAuthorityRefusalIsA403 carries the property BOTH host-authority
// tests exist to defend, and the negative half is the load-bearing one.
//
// contract4spaceus.AccessAuthority refuses with facade.ErrUnauthorized. An
// earlier revision wrapped that error alongside facade.ErrForbidden, and Go's
// multi-%w makes such a result satisfy errors.Is for BOTH -- so
// apicore.ReturnJSON, which tests ErrUnauthorized FIRST, served this policy
// refusal as a 401 and signed the SPA out. Asserting only the positive
// (`errors.Is(err, ErrForbidden)`) passed the whole time.
func assertHostAuthorityRefusalIsA403(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrHostAuthorityRequired) {
		t.Fatalf("host-authority refusal does not carry its own sentinel: %v", err)
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("host-authority refusal is not a 403: %v", err)
	}
	if errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("host-authority refusal also satisfies ErrUnauthorized, so it is served as 401: %v", err)
	}
	// The upstream detail names the actor, the required role and the space id.
	// None of that belongs in a response to somebody who may not act.
	for _, leaked := range []string{"uid-total-stranger", "uid-teaching-assistant", "owner", "school1"} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("the refusal echoes %q back to the caller: %v", leaked, err)
		}
	}
}

// TestHostAuthorityRefusalIsServedAs403 closes the loop through the REAL
// response writer, because every errors.Is assertion above is about the error
// value and the defect was about what the HTTP layer does with it.
func TestHostAuthorityRefusalIsServedAs403(t *testing.T) {
	db, minter := newAuthorizedMintWorld(t, "uid-student")
	_, mintErr := minter.Mint(mintCtx(db, "uid-total-stranger"), selfMintRequest())
	if mintErr == nil {
		t.Fatal("expected a refusal")
	}

	status := statusFromReturnJSON(t, mintErr)
	if status == http.StatusUnauthorized {
		t.Fatalf("the host-authority refusal is served as 401, which signs the SPA out on a policy refusal")
	}
	if status != http.StatusForbidden {
		t.Fatalf("host-authority refusal served as %d, want 403", status)
	}

	// Controls: the module's other refusals already behaved, and must keep to.
	for name, err := range map[string]error{
		"ErrHomeSpaceIsNotTheHolders":        ErrHomeSpaceIsNotTheHolders,
		"ErrWindowAccessDenied":              ErrWindowAccessDenied,
		"ErrGrantMirrorAccessDenied":         ErrGrantMirrorAccessDenied,
		"ErrSpaceLinkNotAuthorizedByAWindow": ErrSpaceLinkNotAuthorizedByAWindow,
		"ErrScopeHasNoStore":                 ErrScopeHasNoStore,
	} {
		if got := statusFromReturnJSON(t, err); got != http.StatusForbidden {
			t.Fatalf("%s is served as %d, want 403", name, got)
		}
	}
}

func statusFromReturnJSON(t *testing.T, err error) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/windowus/mint", nil)
	apicore.ReturnJSON(context.Background(), recorder, request, http.StatusOK, err, nil)
	return recorder.Code
}
