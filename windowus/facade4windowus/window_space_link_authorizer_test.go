package facade4windowus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func windowLinkCommand(windowID string) dto4linkage.SpaceLinkCommand {
	return dto4linkage.SpaceLinkCommand{
		SourceSpaceID: testSchool,
		TargetSpaceID: testFamily,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: const4windowus.SpaceLinkRoleWindowHost,
			Target: const4windowus.SpaceLinkRoleWindowHome,
		},
		Proof: dto4linkage.SpaceLinkProof{ID: windowID},
	}
}

func applyWindowLink(db dal.DB, actorID string, command dto4linkage.SpaceLinkCommand) error {
	linker := NewWindowSpaceLinkFacade()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	return linker.Apply(ctx, command)
}

func spaceLinkExists(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) bool {
	t.Helper()
	data := new(dbo4linkage.WithRelatedAndIDs)
	rec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID), data)
	err := db.Get(context.Background(), rec)
	if dalrecord.IsNotFound(err) {
		return false
	}
	if err != nil {
		t.Fatalf("load linkage record for %s: %v", spaceID, err)
	}
	return true
}

// TestFamilyAssertedLinkIsNotAuthority is the acceptance criterion this task
// exists for. `SpaceLinkOwnerAuthorizer` refuses the family because they hold
// `owner` on neither Space; the Window's authorizer must refuse them for the
// right reason -- no host-side record backs the edge -- and must not accept a
// caller's own assertion that the link is legitimate.
func TestFamilyAssertedLinkIsNotAuthority(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	// No window record at all: the family simply asserts the link.
	err := applyWindowLink(db, "uid-mum", windowLinkCommand("0123456789abcdef0123456789abcdef"))
	if err == nil {
		t.Fatal("a family-asserted link with no host record was authorized")
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not a 403: %v", err)
	}
	if spaceLinkExists(t, db, testSchool) || spaceLinkExists(t, db, testFamily) {
		t.Fatal("a refused link still wrote an endpoint record")
	}
}

func TestWindowLinkIsAuthorizedByTheHostRecord(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err != nil {
		t.Fatalf("a window-backed link was refused: %v", err)
	}
	if !spaceLinkExists(t, db, testSchool) || !spaceLinkExists(t, db, testFamily) {
		t.Fatal("the authorized link did not write both endpoint records")
	}
}

func TestWindowLinkRefusesAMismatchedActor(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	// A different signed-in user quoting somebody else's window id.
	err := applyWindowLink(db, "uid-stranger", windowLinkCommand(windowID))
	if err == nil {
		t.Fatal("a stranger linked two spaces using another holder's window")
	}
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("refusal is not a 403: %v", err)
	}
}

func TestWindowLinkRefusesAMismatchedHomeSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))

	command := windowLinkCommand(windowID)
	command.TargetSpaceID = testOther // the holder's window names family1, not family2
	if err := applyWindowLink(db, "uid-mum", command); err == nil {
		t.Fatal("a window authorized an edge to a space that is not its home space")
	}
}

func TestWindowLinkRefusesAMismatchedHostSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	window.HostSpaceID = "school2"
	window.HomeSpaceID = testFamily
	windowID := seedWindow(t, db, window)

	// The record lives under school2; quoting it while linking school1 must
	// find nothing there.
	if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err == nil {
		t.Fatal("a window in another host space authorized this edge")
	}
}

func TestWindowLinkRefusesAGrantThatIsNotInForce(t *testing.T) {
	for _, status := range []dbo4windowus.WindowStatus{
		dbo4windowus.WindowStatusSuspended,
		dbo4windowus.WindowStatusRevoked,
	} {
		t.Run(string(status), func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			window := parentWindow("child-a", "mum", "uid-mum")
			window.Status = status
			windowID := seedWindow(t, db, window)
			if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err == nil {
				t.Fatalf("a %s grant authorized a link", status)
			}
		})
	}
}

// A `pending` grant MAY open the edge: the edge only says the two Spaces are
// connected, and the per-subject disclosure stays governed by the record, which
// discloses nothing while pending.
func TestWindowLinkAcceptsAPendingGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	window.Status = dbo4windowus.WindowStatusPending
	windowID := seedWindow(t, db, window)
	if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err != nil {
		t.Fatalf("a pending grant could not open the edge: %v", err)
	}
}

func TestWindowLinkRefusesAnExpiredGrant(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	window := parentWindow("child-a", "mum", "uid-mum")
	window.ExpiresAt = time.Now().UTC().Add(-time.Hour)
	windowID := seedWindow(t, db, window)
	if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err == nil {
		t.Fatal("an expired grant authorized a link")
	}
}

func TestWindowLinkRefusesAnEmptyProof(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	command := windowLinkCommand("")
	command.Proof.ID = ""
	if err := applyWindowLink(db, "uid-mum", command); err == nil {
		t.Fatal("an edge with no proof was authorized")
	}
}

func TestWindowLinkRefusesForeignRoles(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	command := windowLinkCommand(windowID)
	command.Roles = dto4linkage.SpaceLinkRolePair{Source: "owner", Target: "member"}
	if err := applyWindowLink(db, "uid-mum", command); err == nil {
		t.Fatal("a window proof authorized an edge with roles windowus does not own")
	}
}

func TestWindowLinkRefusesRemoveInV1(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	command := windowLinkCommand(windowID)
	command.Action = dto4linkage.SpaceLinkActionRemove
	err := applyWindowLink(db, "uid-mum", command)
	if err == nil {
		t.Fatal("removing the edge was authorized before the revocation path exists")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("the refusal does not say why: %v", err)
	}
}

func TestWindowLinkIsIdempotent(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	command := windowLinkCommand(windowID)
	if err := applyWindowLink(db, "uid-mum", command); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if err := applyWindowLink(db, "uid-mum", command); err != nil {
		t.Fatalf("re-applying the same edge is not a null action: %v", err)
	}
}

// TestWindowusOwnsItsOwnSpaceLinkFacadeInstance is half of the "do not swap the
// authorizer" rule. The other half -- that the CORE route's authorizer is still
// SpaceLinkOwnerAuthorizer after windowus has built its own facade -- is
// asserted in linkage/api4linkage, because that is where the shared instance
// lives.
func TestWindowusOwnsItsOwnSpaceLinkFacadeInstance(t *testing.T) {
	// SpaceLinkFacade binds exactly one authorizer at construction and there is
	// no registry, so "own instance" is proved by behaviour rather than by
	// pointer identity: SpaceLinkOwnerAuthorizer refuses ANY non-empty proof id
	// outright ("external claim proofs are not configured") and demands `owner`
	// on both Spaces, while this facade requires a window proof and no roles at
	// all. A facade wired to the Core authorizer could not pass this.
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "uid-mum")

	windowusFacade := NewWindowSpaceLinkFacade()
	if err := windowusFacade.Apply(ctx, windowLinkCommand(windowID)); err != nil {
		t.Fatalf("windowus facade refused its own proof: %v", err)
	}

	// And each call returns a facade of its own rather than mutating a shared
	// one: a second construction still behaves the same way on a fresh db.
	db2 := sneatcoretesting.NewMemoryDB()
	windowID2 := seedWindow(t, db2, parentWindow("child-a", "mum", "uid-mum"))
	ctx2 := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db2), "uid-mum")
	if err := NewWindowSpaceLinkFacade().Apply(ctx2, windowLinkCommand(windowID2)); err != nil {
		t.Fatalf("a second windowus facade behaves differently: %v", err)
	}
}

var _ facade4linkage.SpaceLinkAuthorizer = WindowSpaceLinkAuthorizer{}
