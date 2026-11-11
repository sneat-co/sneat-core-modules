package facade4linkage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// accessAuthorityStub records every authorization question asked of it and
// answers from a per-Space script. Anything not scripted is refused, so a
// test can never pass because the authorizer forgot to ask.
type accessAuthorityStub struct {
	allow map[coretypes.SpaceID]bool
	asked []authorizationQuestion
	err   error
}

type authorizationQuestion struct {
	spaceID coretypes.SpaceID
	actorID string
	roles   []string
}

func (s *accessAuthorityStub) VerifyActiveOrdinarySpace(context.Context, coretypes.SpaceID, string) error {
	return errors.New("VerifyActiveOrdinarySpace must not be called by the link authorizer")
}

func (s *accessAuthorityStub) AuthorizeCurrentRoles(_ context.Context, spaceID coretypes.SpaceID, actorID string, roles []string) error {
	s.asked = append(s.asked, authorizationQuestion{spaceID: spaceID, actorID: actorID, roles: roles})
	if s.err != nil {
		return s.err
	}
	if s.allow[spaceID] {
		return nil
	}
	return facade.ErrUnauthorized
}

const (
	sourceSpace = coretypes.SpaceID("source_space")
	targetSpace = coretypes.SpaceID("target_space")
	actor       = "actor-user"
)

func ownerRequest() SpaceLinkAuthorizationRequest {
	return SpaceLinkAuthorizationRequest{
		ActorID:       actor,
		SourceSpaceID: sourceSpace,
		TargetSpaceID: targetSpace,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Now:           time.Now(),
	}
}

func authorize(t *testing.T, stub *accessAuthorityStub, request SpaceLinkAuthorizationRequest) error {
	t.Helper()
	memDB := sneatcoretesting.NewMemoryDB()
	seedSpace := func(id coretypes.SpaceID) dbo4spaceus.SpaceEntry {
		now := time.Now()
		dbo := &dbo4spaceus.SpaceDbo{}
		dbo.Type = coretypes.SpaceTypeTeam
		dbo.Title = string(id)
		dbo.Status = dbmodels.StatusActive
		dbo.UserIDs = []string{actor}
		dbo.CreatedBy = actor
		dbo.CreatedAt = now
		dbo.UpdatedBy = actor
		dbo.UpdatedAt = now
		dbo.Version = 1
		return dbo4spaceus.NewSpaceEntryWithDbo(id, dbo)
	}
	ctx := context.Background()
	if err := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, seedSpace(sourceSpace).Record); err != nil {
			return err
		}
		return tx.Set(c, seedSpace(targetSpace).Record)
	}); err != nil {
		t.Fatalf("failed to seed test spaces: %v", err)
	}
	var authErr error
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		authErr = NewSpaceLinkOwnerAuthorizer(stub).AuthorizeSpaceLink(c, tx, request)
		return nil
	})
	return authErr
}

func TestSpaceLinkOwnerAuthorizerRequiresOwnerOnBothEndpoints(t *testing.T) {
	for _, tt := range []struct {
		name  string
		allow map[coretypes.SpaceID]bool
		want  bool // want authorized
	}{
		{name: "owner of both", allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}, want: true},
		{name: "owner of source only", allow: map[coretypes.SpaceID]bool{sourceSpace: true}},
		{name: "owner of target only", allow: map[coretypes.SpaceID]bool{targetSpace: true}},
		{name: "owner of neither", allow: map[coretypes.SpaceID]bool{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stub := &accessAuthorityStub{allow: tt.allow}
			err := authorize(t, stub, ownerRequest())
			if tt.want {
				if err != nil {
					t.Fatalf("AuthorizeSpaceLink() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, facade.ErrUnauthorized) {
				t.Fatalf("AuthorizeSpaceLink() = %v, want facade.ErrUnauthorized", err)
			}
		})
	}
}

// The two endpoints are not interchangeable in the error message: an operator
// reading a production log has to be able to tell which Space the caller
// lacked authority over without reproducing the call.
func TestSpaceLinkOwnerAuthorizerNamesTheEndpointThatFailed(t *testing.T) {
	sourceOnly := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{targetSpace: true}}
	if err := authorize(t, sourceOnly, ownerRequest()); err == nil || !strings.Contains(err.Error(), "source Space") {
		t.Fatalf("missing source authority reported as %v", err)
	}
	targetOnly := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true}}
	if err := authorize(t, targetOnly, ownerRequest()); err == nil || !strings.Contains(err.Error(), "target Space") {
		t.Fatalf("missing target authority reported as %v", err)
	}
}

// Both endpoints must be asked about with the exact canonical owner role and
// the request's own actor. A regression that asked about "member", or that
// authorized the same Space twice, would still satisfy the pass/fail tests
// above against a stub that allows everything.
func TestSpaceLinkOwnerAuthorizerAsksAboutBothSpacesWithTheOwnerRole(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	if err := authorize(t, stub, ownerRequest()); err != nil {
		t.Fatal(err)
	}
	if len(stub.asked) != 2 {
		t.Fatalf("asked %d authorization questions, want 2: %+v", len(stub.asked), stub.asked)
	}
	if stub.asked[0].spaceID != sourceSpace || stub.asked[1].spaceID != targetSpace {
		t.Fatalf("questions asked about %v, want source then target", stub.asked)
	}
	for _, question := range stub.asked {
		if question.actorID != actor {
			t.Fatalf("asked about actor %q, want %q", question.actorID, actor)
		}
		if len(question.roles) != 1 || question.roles[0] != const4contactus.SpaceMemberRoleOwner {
			t.Fatalf("asked about roles %v, want exactly [%s]", question.roles, const4contactus.SpaceMemberRoleOwner)
		}
	}
}

// Fail closed and fail early: an empty actor is refused before any Space is
// read, so an unauthenticated caller cannot probe which Spaces exist.
func TestSpaceLinkOwnerAuthorizerRefusesAnEmptyActorWithoutReadingAnySpace(t *testing.T) {
	for _, actorID := range []string{"", "   ", "\t"} {
		stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
		request := ownerRequest()
		request.ActorID = actorID
		err := authorize(t, stub, request)
		if !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("actor %q: AuthorizeSpaceLink() = %v, want facade.ErrUnauthorized", actorID, err)
		}
		if len(stub.asked) != 0 {
			t.Fatalf("actor %q: read %d Spaces before refusing", actorID, len(stub.asked))
		}
	}
}

// This authorizer covers only the "empty Proof.ID" branch of
// dto4linkage.SpaceLinkProof. There is no Core claim registry, so a non-empty
// proof ID must be refused outright rather than ignored — ignoring it would
// silently authorize a claim-based link on dual-owner authority the claim was
// meant to stand in for.
func TestSpaceLinkOwnerAuthorizerRefusesAnyExternalClaimProof(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	request := ownerRequest()
	request.Proof = dto4linkage.SpaceLinkProof{ID: "claim-123"}
	err := authorize(t, stub, request)
	if !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("AuthorizeSpaceLink() = %v, want facade.ErrUnauthorized", err)
	}
	if len(stub.asked) != 0 {
		t.Fatalf("read %d Spaces before refusing an unsupported proof", len(stub.asked))
	}
}

// A proof carrying no ID is the direct-dual-authority branch and must still be
// authorized — the refusal above keys on the ID, not on the proof being set.
func TestSpaceLinkOwnerAuthorizerAcceptsAProofWithNoID(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	request := ownerRequest()
	request.Proof = dto4linkage.SpaceLinkProof{}
	if err := authorize(t, stub, request); err != nil {
		t.Fatalf("AuthorizeSpaceLink() = %v, want nil", err)
	}
}

// Removing a link is as structural as adding one and gets the same gate. A
// regression that authorized removal on weaker authority would be invisible to
// every add-only test.
func TestSpaceLinkOwnerAuthorizerGatesRemovalIdenticallyToAddition(t *testing.T) {
	for _, action := range []dto4linkage.SpaceLinkAction{dto4linkage.SpaceLinkActionAdd, dto4linkage.SpaceLinkActionRemove} {
		request := ownerRequest()
		request.Action = action

		allowed := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
		if err := authorize(t, allowed, request); err != nil {
			t.Fatalf("action %q: AuthorizeSpaceLink() = %v, want nil", action, err)
		}
		refused := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true}}
		if err := authorize(t, refused, request); !errors.Is(err, facade.ErrUnauthorized) {
			t.Fatalf("action %q: AuthorizeSpaceLink() = %v, want facade.ErrUnauthorized", action, err)
		}
	}
}

// An AccessAuthority that is broken rather than merely unauthorized must not
// be reported as an authorization decision: a caller retrying on
// ErrUnauthorized would be told "you may not" when the truth is "we could not
// tell".
func TestSpaceLinkOwnerAuthorizerPropagatesAnAuthorityFailure(t *testing.T) {
	boom := errors.New("space directory unavailable")
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}, err: boom}
	err := authorize(t, stub, ownerRequest())
	if !errors.Is(err, boom) {
		t.Fatalf("AuthorizeSpaceLink() = %v, want it to wrap %v", err, boom)
	}
}

func TestNewSpaceLinkOwnerAuthorizerRejectsANilAuthority(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewSpaceLinkOwnerAuthorizer(nil) did not panic")
		}
	}()
	NewSpaceLinkOwnerAuthorizer(nil)
}

func TestSpaceLinkOwnerAuthorizerRefusesUnknownAction(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	req := ownerRequest()
	req.Action = "invalid_action"
	err := authorize(t, stub, req)
	if err == nil || !strings.Contains(err.Error(), "unknown space link action") {
		t.Fatalf("expected unknown action error, got: %v", err)
	}
}

func TestSpaceLinkOwnerAuthorizerRefusesNilTransaction(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	err := NewSpaceLinkOwnerAuthorizer(stub).AuthorizeSpaceLink(context.Background(), nil, ownerRequest())
	if err == nil || !strings.Contains(err.Error(), "transaction is nil") {
		t.Fatalf("expected nil transaction error, got: %v", err)
	}
}

func TestSpaceLinkOwnerAuthorizerPropagatesSpaceReadError(t *testing.T) {
	stub := &accessAuthorityStub{allow: map[coretypes.SpaceID]bool{sourceSpace: true, targetSpace: true}}
	authorizer := NewSpaceLinkOwnerAuthorizer(stub)
	memDB := sneatcoretesting.NewMemoryDB()
	seedSpace := func(id coretypes.SpaceID) dbo4spaceus.SpaceEntry {
		now := time.Now()
		dbo := &dbo4spaceus.SpaceDbo{}
		dbo.Type = coretypes.SpaceTypeTeam
		dbo.Title = string(id)
		dbo.Status = dbmodels.StatusActive
		dbo.UserIDs = []string{actor}
		dbo.CreatedBy = actor
		dbo.CreatedAt = now
		dbo.UpdatedBy = actor
		dbo.UpdatedAt = now
		dbo.Version = 1
		return dbo4spaceus.NewSpaceEntryWithDbo(id, dbo)
	}

	// 1. Source space missing in tx
	ctx := context.Background()
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		err := authorizer.AuthorizeSpaceLink(c, tx, ownerRequest())
		if err == nil || !strings.Contains(err.Error(), "failed to read source space") {
			t.Fatalf("expected source space read failure, got: %v", err)
		}
		return nil
	})

	// 2. Seed source, target space missing in tx
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, seedSpace(sourceSpace).Record)
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		err := authorizer.AuthorizeSpaceLink(c, tx, ownerRequest())
		if err == nil || !strings.Contains(err.Error(), "failed to read target space") {
			t.Fatalf("expected target space read failure, got: %v", err)
		}
		return nil
	})
}

// The struct is exported with an unexported field, so any package can build
// its zero value and bypass the constructor's nil check. That path must fail
// closed rather than panic or, worse, authorize.
func TestSpaceLinkOwnerAuthorizerZeroValueFailsClosed(t *testing.T) {
	err := SpaceLinkOwnerAuthorizer{}.AuthorizeSpaceLink(context.Background(), dal.ReadwriteTransaction(nil), ownerRequest())
	if err == nil {
		t.Fatal("zero-value SpaceLinkOwnerAuthorizer authorized a link")
	}
}
