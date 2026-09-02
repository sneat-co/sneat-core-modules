package facade4windowus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// The prepared authorizer is what makes the single-transaction mint possible: it
// authorizes against the record the caller's transaction already holds instead
// of re-reading it. It is unexported and only WindowMinter.Mint constructs it,
// so these tests are the only place its refusals are exercised directly.

func preparedRequest(windowID string) facade4linkage.SpaceLinkAuthorizationRequest {
	return facade4linkage.SpaceLinkAuthorizationRequest{
		ActorID:       "uid-staff",
		SourceSpaceID: testSchool,
		TargetSpaceID: testFamily,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: const4windowus.SpaceLinkRoleWindowHost,
			Target: const4windowus.SpaceLinkRoleWindowHome,
		},
		Proof: dto4linkage.SpaceLinkProof{ID: windowID},
		Now:   testNow,
	}
}

func authorizePrepared(
	t *testing.T,
	authorizer preparedWindowSpaceLinkAuthorizer,
	request facade4linkage.SpaceLinkAuthorizationRequest,
) error {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	var authErr error
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		authErr = authorizer.AuthorizeSpaceLink(ctx, tx, request)
		return nil
	}); err != nil {
		t.Fatalf("transaction: %v", err)
	}
	return authErr
}

func TestPreparedAuthorizerGrantsItsOwnRecord(t *testing.T) {
	window := parentWindow("child-a", "mum", "uid-mum")
	authorizer := preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: window}
	if err := authorizePrepared(t, authorizer, preparedRequest("w1")); err != nil {
		t.Fatalf("the prepared authorizer refused its own record: %v", err)
	}
}

// TestPreparedAuthorizerRefusesAProofForAnotherRecord: the command must be about
// the very record the authorizer was prepared with. Anything else means the mint
// built the command wrong, and a mismatch must never quietly authorize.
func TestPreparedAuthorizerRefusesAProofForAnotherRecord(t *testing.T) {
	window := parentWindow("child-a", "mum", "uid-mum")
	authorizer := preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: window}
	if err := authorizePrepared(t, authorizer, preparedRequest("w2")); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("a proof naming a different window was accepted: %v", err)
	}
}

func TestPreparedAuthorizerRefusesWhenItHasNoRecord(t *testing.T) {
	for name, authorizer := range map[string]preparedWindowSpaceLinkAuthorizer{
		"no window":   {windowID: "w1"},
		"no windowID": {window: parentWindow("child-a", "mum", "uid-mum")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := authorizePrepared(t, authorizer, preparedRequest("w1")); err == nil {
				t.Fatal("a prepared authorizer with no record authorized an edge")
			}
		})
	}
}

func TestPreparedAuthorizerRefusesANilTransactionAndAnEmptyActor(t *testing.T) {
	authorizer := preparedWindowSpaceLinkAuthorizer{
		windowID: "w1", window: parentWindow("child-a", "mum", "uid-mum")}
	if err := authorizer.AuthorizeSpaceLink(context.Background(), nil, preparedRequest("w1")); err == nil {
		t.Fatal("a nil transaction was accepted")
	}
	request := preparedRequest("w1")
	request.ActorID = " "
	if err := authorizePrepared(t, authorizer, request); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("an empty actor must be 401, got %v", err)
	}
}

func TestPreparedAuthorizerRefusesForeignRolesAndRemove(t *testing.T) {
	authorizer := preparedWindowSpaceLinkAuthorizer{
		windowID: "w1", window: parentWindow("child-a", "mum", "uid-mum")}

	foreignRoles := preparedRequest("w1")
	foreignRoles.Roles = dto4linkage.SpaceLinkRolePair{Source: "owner", Target: "member"}
	if err := authorizePrepared(t, authorizer, foreignRoles); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("a foreign role pair was accepted: %v", err)
	}

	remove := preparedRequest("w1")
	remove.Action = dto4linkage.SpaceLinkActionRemove
	err := authorizePrepared(t, authorizer, remove)
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("remove must fail closed with a reason, got %v", err)
	}
}

func TestPreparedAuthorizerRefusesAnInvalidRecord(t *testing.T) {
	broken := parentWindow("child-a", "mum", "uid-mum")
	broken.Scope = nil // cannot be valid
	authorizer := preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: broken}
	err := authorizePrepared(t, authorizer, preparedRequest("w1"))
	if err == nil {
		t.Fatal("an invalid record authorized an edge")
	}
	if errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("an invalid record was reported as a policy refusal: %v", err)
	}
}

func TestPreparedAuthorizerRefusesMismatchedEndpointsAndDeadGrants(t *testing.T) {
	base := parentWindow("child-a", "mum", "uid-mum")

	wrongHome := preparedRequest("w1")
	wrongHome.TargetSpaceID = testOther
	if err := authorizePrepared(t,
		preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: base}, wrongHome,
	); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("an edge to a space that is not the record's home space was accepted: %v", err)
	}

	for _, status := range []dbo4windowus.WindowStatus{
		dbo4windowus.WindowStatusSuspended,
		dbo4windowus.WindowStatusRevoked,
	} {
		dead := parentWindow("child-a", "mum", "uid-mum")
		dead.Status = status
		if err := authorizePrepared(t,
			preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: dead}, preparedRequest("w1"),
		); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
			t.Fatalf("a %s grant authorized an edge: %v", status, err)
		}
	}

	expired := parentWindow("child-a", "mum", "uid-mum")
	expired.ExpiresAt = testNow.Add(-time.Minute)
	if err := authorizePrepared(t,
		preparedWindowSpaceLinkAuthorizer{windowID: "w1", window: expired}, preparedRequest("w1"),
	); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("an expired grant authorized an edge: %v", err)
	}
}

// TestCheckWindowAuthorizesLinkDefaultsTheClock: an authorization request with
// no clock must not treat every expiry as unreached.
func TestCheckWindowAuthorizesLinkDefaultsTheClock(t *testing.T) {
	expired := parentWindow("child-a", "mum", "uid-mum")
	expired.ExpiresAt = time.Now().UTC().Add(-time.Hour)
	request := preparedRequest("w1")
	request.Now = time.Time{}
	if err := checkWindowAuthorizesLink(expired, request); !errors.Is(err, ErrSpaceLinkNotAuthorizedByAWindow) {
		t.Fatalf("an expired grant passed with no clock supplied: %v", err)
	}
}

// TestTheExportedAuthorizerStillRequiresTheActorToBeTheHolder keeps the two
// authorizers from converging by accident. The standalone path has no host
// authority behind it, so the actor BEING the holder is the only family-side
// attestation it has.
func TestTheExportedAuthorizerStillRequiresTheActorToBeTheHolder(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	windowID := seedWindow(t, db, parentWindow("child-a", "mum", "uid-mum"))
	if err := applyWindowLink(db, "uid-staff", windowLinkCommand(windowID)); err == nil {
		t.Fatal("the standalone authorizer accepted an actor who is not the holder")
	}
	if err := applyWindowLink(db, "uid-mum", windowLinkCommand(windowID)); err != nil {
		t.Fatalf("the standalone authorizer refused the holder: %v", err)
	}
}
