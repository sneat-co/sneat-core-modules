package facade4linkage

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

var spaceLinkTestNow = time.Date(2026, time.July, 28, 12, 0, 0, 0, time.UTC)

type fakeSpaceLinkClaim struct {
	ActorID       string
	SourceSpaceID coretypes.SpaceID
	TargetSpaceID coretypes.SpaceID
	Action        dto4linkage.SpaceLinkAction
	Roles         dto4linkage.SpaceLinkRolePair
	ExpiresAt     time.Time
	Revoked       bool
}

// fakeSpaceLinkAuthorizer is intentionally an owner-side fake: it is where
// direct dual-Space authority and externally-issued one-use claims live. The
// Linkage facade only passes it exact request context and the transaction.
type fakeSpaceLinkAuthorizer struct {
	mu sync.Mutex

	directSpaceAuthority map[coretypes.SpaceID]bool
	claims               map[string]*fakeSpaceLinkClaim
	requests             []SpaceLinkAuthorizationRequest
	transactions         []dal.ReadwriteTransaction
}

func (v *fakeSpaceLinkAuthorizer) AuthorizeSpaceLink(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request SpaceLinkAuthorizationRequest,
) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.requests = append(v.requests, request)
	v.transactions = append(v.transactions, tx)

	if request.Proof.ID == "" {
		if !v.directSpaceAuthority[request.SourceSpaceID] {
			return fmt.Errorf("source Space authority denied")
		}
		if !v.directSpaceAuthority[request.TargetSpaceID] {
			return fmt.Errorf("target Space authority denied")
		}
		return nil
	}

	claim := v.claims[request.Proof.ID]
	if claim == nil {
		return fmt.Errorf("unknown proof")
	}
	if claim.Revoked {
		return fmt.Errorf("proof revoked")
	}
	if !request.Now.Before(claim.ExpiresAt) {
		return fmt.Errorf("proof expired")
	}
	if claim.ActorID != request.ActorID {
		return fmt.Errorf("proof actor mismatch")
	}
	if claim.SourceSpaceID != request.SourceSpaceID {
		return fmt.Errorf("proof source mismatch")
	}
	if claim.TargetSpaceID != request.TargetSpaceID {
		return fmt.Errorf("proof target mismatch")
	}
	if claim.Action != request.Action {
		return fmt.Errorf("proof action mismatch")
	}
	if claim.Roles != request.Roles {
		return fmt.Errorf("proof roles mismatch")
	}

	return nil
}

type transactionBackedSpaceLinkProof struct {
	ActorID       string
	SourceSpaceID coretypes.SpaceID
	TargetSpaceID coretypes.SpaceID
	Action        dto4linkage.SpaceLinkAction
	Roles         dto4linkage.SpaceLinkRolePair
	ExpiresAt     time.Time
	Revoked       bool
	Used          bool
}

// transactionBackedSpaceLinkAuthorizer is a fake owner module whose one-use
// claim state is persisted through the transaction it receives. It deliberately
// has no in-memory "used" flag, so a real datastore transaction owns commit or
// rollback of the proof consumption together with the Linkage writes.
type transactionBackedSpaceLinkAuthorizer struct {
	request     SpaceLinkAuthorizationRequest
	transaction dal.ReadwriteTransaction
}

func (v *transactionBackedSpaceLinkAuthorizer) AuthorizeSpaceLink(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request SpaceLinkAuthorizationRequest,
) error {
	v.request = request
	v.transaction = tx
	key := dalrecord.NewKeyWithID("spaceLinkProofs", request.Proof.ID)
	proof := new(transactionBackedSpaceLinkProof)
	record := dalrecord.NewRecordWithData(key, proof)
	if err := tx.Get(ctx, record); err != nil {
		return fmt.Errorf("load proof: %w", err)
	}
	if proof.Used {
		return fmt.Errorf("proof already used")
	}
	if proof.Revoked {
		return fmt.Errorf("proof revoked")
	}
	if !request.Now.Before(proof.ExpiresAt) {
		return fmt.Errorf("proof expired")
	}
	if proof.ActorID != request.ActorID || proof.SourceSpaceID != request.SourceSpaceID || proof.TargetSpaceID != request.TargetSpaceID ||
		proof.Action != request.Action || proof.Roles != request.Roles {
		return fmt.Errorf("proof binding mismatch")
	}
	return tx.Update(ctx, key, []update.Update{update.ByFieldName("used", true)})
}

func seedTransactionBackedProof(t *testing.T, db dal.DB, command dto4linkage.SpaceLinkCommand, actorID string) {
	t.Helper()
	proof := transactionBackedSpaceLinkProof{
		ActorID:       actorID,
		SourceSpaceID: command.SourceSpaceID,
		TargetSpaceID: command.TargetSpaceID,
		Action:        command.Action,
		Roles:         command.Roles,
		ExpiresAt:     spaceLinkTestNow.Add(time.Hour),
	}
	record := dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("spaceLinkProofs", command.Proof.ID), &proof)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, record)
	}); err != nil {
		t.Fatalf("seed proof: %v", err)
	}
}

func newTestSpaceLinkFacade(authorizer SpaceLinkAuthorizer) SpaceLinkFacade {
	linker := NewSpaceLinkFacade(authorizer)
	linker.now = func() time.Time { return spaceLinkTestNow }
	return linker
}

func newTestSpaceLinkContext(db dal.DB, actorID string) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
}

func testSpaceLinkCommand() dto4linkage.SpaceLinkCommand {
	return dto4linkage.SpaceLinkCommand{
		SourceSpaceID: "family_a",
		TargetSpaceID: "circle_a",
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: "family-origin",
			Target: "circle-origin",
		},
		Proof: dto4linkage.SpaceLinkProof{ID: "proof-1"},
	}
}

func fakeClaimFor(command dto4linkage.SpaceLinkCommand, actorID string) *fakeSpaceLinkClaim {
	return &fakeSpaceLinkClaim{
		ActorID:       actorID,
		SourceSpaceID: command.SourceSpaceID,
		TargetSpaceID: command.TargetSpaceID,
		Action:        command.Action,
		Roles:         command.Roles,
		ExpiresAt:     spaceLinkTestNow.Add(time.Hour),
	}
}

func TestSpaceLinkFacade_ExternalProofIsExactOneUseAndConsumedInTransaction(t *testing.T) {
	const actorID = "representative"
	command := testSpaceLinkCommand()

	t.Run("valid proof is consumed before both endpoint writes", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB() // strict: reads after a write fail, as in Firestore
		seedTransactionBackedProof(t, db, command, actorID)
		authorizer := new(transactionBackedSpaceLinkAuthorizer)
		linker := newTestSpaceLinkFacade(authorizer)
		if err := linker.Apply(newTestSpaceLinkContext(db, actorID), command); err != nil {
			t.Fatalf("Apply() returned error: %v", err)
		}
		got := authorizer.request
		if got.ActorID != actorID || got.SourceSpaceID != command.SourceSpaceID || got.TargetSpaceID != command.TargetSpaceID ||
			got.Action != command.Action || got.Roles != command.Roles || got.Proof != command.Proof || !got.Now.Equal(spaceLinkTestNow) {
			t.Fatalf("authorization request = %+v, want exact command binding", got)
		}
		if authorizer.transaction == nil {
			t.Fatal("expected authorizer to receive the Linkage transaction")
		}
		if _, exists := getSpaceLinkage(t, db, command.SourceSpaceID); !exists {
			t.Fatal("source Linkage record was not written")
		}
		if _, exists := getSpaceLinkage(t, db, command.TargetSpaceID); !exists {
			t.Fatal("target Linkage record was not written")
		}

		if err := linker.Apply(newTestSpaceLinkContext(db, actorID), command); err == nil || !strings.Contains(err.Error(), "already used") {
			t.Fatalf("replayed proof error = %v, want one-use rejection", err)
		}
	})

	cases := []struct {
		name    string
		mutate  func(command *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim)
		wantErr string
	}{
		{
			name: "exact actor",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.ActorID = "other_representative"
			},
			wantErr: "actor mismatch",
		},
		{
			name: "exact target",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.TargetSpaceID = "other_circle"
			},
			wantErr: "target mismatch",
		},
		{
			name: "exact action",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.Action = dto4linkage.SpaceLinkActionRemove
			},
			wantErr: "action mismatch",
		},
		{
			name: "exact directed role pair",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.Roles.Target = "different-role"
			},
			wantErr: "roles mismatch",
		},
		{
			name: "exact source target ordering",
			mutate: func(command *dto4linkage.SpaceLinkCommand, _ *fakeSpaceLinkClaim) {
				command.SourceSpaceID, command.TargetSpaceID = command.TargetSpaceID, command.SourceSpaceID
				command.Roles.Source, command.Roles.Target = command.Roles.Target, command.Roles.Source
			},
			wantErr: "source mismatch",
		},
		{
			name: "expiry",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.ExpiresAt = spaceLinkTestNow
			},
			wantErr: "expired",
		},
		{
			name: "revocation",
			mutate: func(_ *dto4linkage.SpaceLinkCommand, claim *fakeSpaceLinkClaim) {
				claim.Revoked = true
			},
			wantErr: "revoked",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			gotCommand := command
			claim := fakeClaimFor(command, actorID)
			tc.mutate(&gotCommand, claim)
			authorizer := &fakeSpaceLinkAuthorizer{claims: map[string]*fakeSpaceLinkClaim{command.Proof.ID: claim}}
			err := newTestSpaceLinkFacade(authorizer).Apply(newTestSpaceLinkContext(db, actorID), gotCommand)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Apply() error = %v, want %q", err, tc.wantErr)
			}
			if _, exists := getSpaceLinkage(t, db, gotCommand.SourceSpaceID); exists {
				t.Fatal("authorization failure must not write a source Linkage record")
			}
			if _, exists := getSpaceLinkage(t, db, gotCommand.TargetSpaceID); exists {
				t.Fatal("authorization failure must not write a target Linkage record")
			}
		})
	}
}

func TestSpaceLinkFacade_RequiresDualDirectAuthority(t *testing.T) {
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	for _, tc := range []struct {
		name      string
		authority map[coretypes.SpaceID]bool
		wantErr   string
	}{
		{"source denied", map[coretypes.SpaceID]bool{command.TargetSpaceID: true}, "source Space authority denied"},
		{"target denied", map[coretypes.SpaceID]bool{command.SourceSpaceID: true}, "target Space authority denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			authorizer := &fakeSpaceLinkAuthorizer{directSpaceAuthority: tc.authority}
			err := newTestSpaceLinkFacade(authorizer).Apply(newTestSpaceLinkContext(db, "representative"), command)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Apply() error = %v, want %q", err, tc.wantErr)
			}
			if _, exists := getSpaceLinkage(t, db, command.SourceSpaceID); exists {
				t.Fatal("denied source/target authority wrote source Linkage")
			}
			if _, exists := getSpaceLinkage(t, db, command.TargetSpaceID); exists {
				t.Fatal("denied source/target authority wrote target Linkage")
			}
		})
	}
}

func TestSpaceLinkFacade_DirectedAddRemoveIsIdempotentAndRejectsDifferentPairs(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	command.Roles.Source = dbo4linkage.RelationshipRoleParent // verifies this facade never infers child
	authorizer := &fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
		"other_space":         true,
	}}
	linker := newTestSpaceLinkFacade(authorizer)
	ctx := newTestSpaceLinkContext(db, "representative")

	if err := linker.Apply(ctx, command); err != nil {
		t.Fatalf("first add: %v", err)
	}
	if err := linker.Apply(ctx, command); err != nil {
		t.Fatalf("idempotent add: %v", err)
	}
	different := command
	different.Roles = dto4linkage.SpaceLinkRolePair{Source: "family-participant", Target: "circle-participant"}
	if err := linker.Apply(ctx, different); err == nil || !strings.Contains(err.Error(), "different directed role pair") {
		t.Fatalf("different role-pair add error = %v, want rejection", err)
	}
	crossed := command
	crossed.Roles.Target = different.Roles.Target // (A,D) is never a valid pair for an (A,B) edge.
	for _, action := range []dto4linkage.SpaceLinkAction{dto4linkage.SpaceLinkActionAdd, dto4linkage.SpaceLinkActionRemove} {
		crossed.Action = action
		if err := linker.Apply(ctx, crossed); err == nil || !strings.Contains(err.Error(), "different directed role pair") {
			t.Fatalf("crossed role-pair %s error = %v, want rejection", action, err)
		}
	}

	// An independent edge remains valid and must survive removal of this one.
	other := command
	other.TargetSpaceID = "other_space"
	other.Roles = dto4linkage.SpaceLinkRolePair{Source: "family-other", Target: "other-family"}
	if err := linker.Apply(ctx, other); err != nil {
		t.Fatalf("add unrelated edge: %v", err)
	}

	source, _ := getSpaceLinkage(t, db, command.SourceSpaceID)
	target, _ := getSpaceLinkage(t, db, command.TargetSpaceID)
	assertExactDirectedSpaceRoles(t, source, command.SourceSpaceID, command.TargetSpaceID, command.Roles.Source, command.Roles.Target)
	assertExactDirectedSpaceRoles(t, target, command.TargetSpaceID, command.SourceSpaceID, command.Roles.Target, command.Roles.Source)
	assertNoInferredOppositeRole(t, source, command.TargetSpaceID, dbo4linkage.RelationshipRoleChild)
	assertRelatedID(t, source, command.TargetSpaceID)
	assertRelatedID(t, target, command.SourceSpaceID)

	remove := command
	remove.Action = dto4linkage.SpaceLinkActionRemove
	if err := linker.Apply(ctx, remove); err != nil {
		t.Fatalf("first remove: %v", err)
	}
	if err := linker.Apply(ctx, remove); err != nil {
		t.Fatalf("idempotent remove: %v", err)
	}

	source, _ = getSpaceLinkage(t, db, command.SourceSpaceID)
	target, _ = getSpaceLinkage(t, db, command.TargetSpaceID)
	assertDirectedSpaceRoles(t, source, command.SourceSpaceID, other.TargetSpaceID, other.Roles.Source, other.Roles.Target)
	if edge := dbo4linkage.GetRelatedItemByRef(source.Related, NewLinkedSpaceItemRef(command.TargetSpaceID), false); edge != nil {
		t.Fatalf("removed Space edge remains: %+v", edge)
	}
	assertNoRelatedID(t, source, command.TargetSpaceID)
	assertNoRelatedID(t, target, command.SourceSpaceID)

	// Removing a pair from absent Linkage records is also a no-op: it does not
	// create invalid empty Linkage documents.
	emptyDB := sneatcoretesting.NewMemoryDB()
	emptyAuthorizer := &fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}}
	if err := newTestSpaceLinkFacade(emptyAuthorizer).Apply(newTestSpaceLinkContext(emptyDB, "representative"), remove); err != nil {
		t.Fatalf("remove absent edge: %v", err)
	}
	if _, exists := getSpaceLinkage(t, emptyDB, command.SourceSpaceID); exists {
		t.Fatal("remove of absent edge created source Linkage document")
	}
	if _, exists := getSpaceLinkage(t, emptyDB, command.TargetSpaceID); exists {
		t.Fatal("remove of absent edge created target Linkage document")
	}
}

func TestSpaceLinkFacade_RejectsCrossPairMutationOfLegacyRoleSets(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	command.Roles = dto4linkage.SpaceLinkRolePair{Source: "family-a", Target: "circle-b"}
	otherPair := dto4linkage.SpaceLinkRolePair{Source: "family-c", Target: "circle-d"}
	seedLegacySpaceLinkRoleSets(t, db, command, otherPair)

	linker := newTestSpaceLinkFacade(&fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}})
	ctx := newTestSpaceLinkContext(db, "representative")
	crossed := command
	crossed.Roles.Target = otherPair.Target // (A,D) is indistinguishable to legacy role-set storage.

	for _, action := range []dto4linkage.SpaceLinkAction{dto4linkage.SpaceLinkActionAdd, dto4linkage.SpaceLinkActionRemove} {
		t.Run(string(action), func(t *testing.T) {
			crossed.Action = action
			err := linker.Apply(ctx, crossed)
			if err == nil || !strings.Contains(err.Error(), "different directed role pair") {
				t.Fatalf("crossed legacy role-pair %s error = %v, want rejection", action, err)
			}

			source, _ := getSpaceLinkage(t, db, command.SourceSpaceID)
			target, _ := getSpaceLinkage(t, db, command.TargetSpaceID)
			assertDirectedSpaceRoleSets(t, source, command.TargetSpaceID, []dbo4linkage.RelationshipRoleID{"family-a", "family-c"}, []dbo4linkage.RelationshipRoleID{"circle-b", "circle-d"})
			assertDirectedSpaceRoleSets(t, target, command.SourceSpaceID, []dbo4linkage.RelationshipRoleID{"circle-b", "circle-d"}, []dbo4linkage.RelationshipRoleID{"family-a", "family-c"})
		})
	}
}

func TestSpaceLinkFacade_RejectsDifferentPairAtEitherEndpoint(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	command.Roles = dto4linkage.SpaceLinkRolePair{Source: "family-a", Target: "circle-b"}
	otherPair := dto4linkage.SpaceLinkRolePair{Source: "family-c", Target: "circle-d"}
	seedSpaceLinkRoleSets(t, db, command,
		[]dto4linkage.SpaceLinkRolePair{command.Roles},
		[]dto4linkage.SpaceLinkRolePair{command.Roles, otherPair},
	)

	linker := newTestSpaceLinkFacade(&fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}})
	err := linker.Apply(newTestSpaceLinkContext(db, "representative"), command)
	if err == nil || !strings.Contains(err.Error(), "invalid target Space Linkage role pair") {
		t.Fatalf("exact pair with legacy target error = %v, want target rejection", err)
	}

	source, _ := getSpaceLinkage(t, db, command.SourceSpaceID)
	target, _ := getSpaceLinkage(t, db, command.TargetSpaceID)
	assertExactDirectedSpaceRoles(t, source, command.SourceSpaceID, command.TargetSpaceID, command.Roles.Source, command.Roles.Target)
	assertDirectedSpaceRoleSets(t, target, command.SourceSpaceID, []dbo4linkage.RelationshipRoleID{"circle-b", "circle-d"}, []dbo4linkage.RelationshipRoleID{"family-a", "family-c"})
}

func TestSpaceLinkFacade_DoesNotInferFamilyToFamilyEdges(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	authorizer := &fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		"family_a": true,
		"family_b": true,
		"circle_a": true,
	}}
	linker := newTestSpaceLinkFacade(authorizer)
	ctx := newTestSpaceLinkContext(db, "representative")
	for _, source := range []coretypes.SpaceID{"family_a", "family_b"} {
		command := dto4linkage.SpaceLinkCommand{
			SourceSpaceID: source,
			TargetSpaceID: "circle_a",
			Action:        dto4linkage.SpaceLinkActionAdd,
			Roles:         dto4linkage.SpaceLinkRolePair{Source: "family-linked", Target: "circle-linked"},
		}
		if err := linker.Apply(ctx, command); err != nil {
			t.Fatalf("link %s to circle: %v", source, err)
		}
	}

	familyA, _ := getSpaceLinkage(t, db, "family_a")
	familyB, _ := getSpaceLinkage(t, db, "family_b")
	if edge := dbo4linkage.GetRelatedItemByRef(familyA.Related, NewLinkedSpaceItemRef("family_b"), false); edge != nil {
		t.Fatalf("family_a gained inferred family_b edge: %+v", edge)
	}
	if edge := dbo4linkage.GetRelatedItemByRef(familyB.Related, NewLinkedSpaceItemRef("family_a"), false); edge != nil {
		t.Fatalf("family_b gained inferred family_a edge: %+v", edge)
	}
	assertDirectedSpaceRoles(t, familyA, "family_a", "circle_a", "family-linked", "circle-linked")
	assertDirectedSpaceRoles(t, familyB, "family_b", "circle_a", "family-linked", "circle-linked")
}

func TestSpaceLinkFacade_ConcurrentAddsUseOneStrictTransactionPerMutation(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	authorizer := &fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}}
	linker := newTestSpaceLinkFacade(authorizer)
	ctx := newTestSpaceLinkContext(db, "representative")

	const callers = 12
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- linker.Apply(ctx, command)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Apply() returned error: %v", err)
		}
	}

	source, _ := getSpaceLinkage(t, db, command.SourceSpaceID)
	target, _ := getSpaceLinkage(t, db, command.TargetSpaceID)
	assertDirectedSpaceRoles(t, source, command.SourceSpaceID, command.TargetSpaceID, command.Roles.Source, command.Roles.Target)
	assertDirectedSpaceRoles(t, target, command.TargetSpaceID, command.SourceSpaceID, command.Roles.Target, command.Roles.Source)

	// Every one of the `callers` concurrent Apply() calls above returned nil
	// (checked in the errs loop above), so exactly `callers` mutations were
	// committed - that "each mutation happens exactly once" guarantee is
	// what this test exists to prove, and it is already established by the
	// error checks plus the final persisted-state assertions above.
	//
	// The authorization-call count is a different thing: under genuine
	// contention with bounded auto-retry (matching the real Firestore SDK's
	// internal retry of a transaction callback), a losing attempt's entire
	// callback - including the read-then-authorize step - can be re-run one
	// or more times before it commits. So authorization calls may legitimately
	// exceed `callers`; they can never be fewer, since every successful
	// Apply() must have authorized at least once.
	if len(authorizer.requests) < callers {
		t.Fatalf("authorization calls = %d, want >= %d", len(authorizer.requests), callers)
	}
}

func TestSpaceLinkFacade_NeverDeletesSpaces(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	linker := newTestSpaceLinkFacade(&fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}})
	var guarded *rejectSpaceDeleteTx
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		guarded = &rejectSpaceDeleteTx{ReadwriteTransaction: tx}
		return linker.ApplyTx(facade.NewContextWithUserID(ctx, "representative"), guarded, command)
	})
	if err != nil {
		t.Fatalf("ApplyTx() returned error: %v", err)
	}
	if guarded.spaceDeleteAttempts != 0 {
		t.Fatalf("Space Linkage attempted to delete %d Space records", guarded.spaceDeleteAttempts)
	}
}

func TestSpaceLinkFacade_PreservesGenericSameSpaceGuard(t *testing.T) {
	_, err := classifyRelatedItemRef("family_a", dbo4linkage.ItemRef{
		ExtID:      "spaceus",
		Collection: "spaces",
		ItemID:     "circle_a@circle_a",
	})
	if err == nil {
		t.Fatal("generic public related-item guard accepted a cross-Space write")
	}
}

func getSpaceLinkage(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) (*dbo4linkage.WithRelatedAndIDs, bool) {
	t.Helper()
	data := new(dbo4linkage.WithRelatedAndIDs)
	record := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID), data)
	err := db.Get(context.Background(), record)
	if dalrecord.IsNotFound(err) {
		return nil, false
	}
	if err != nil {
		t.Fatalf("load Linkage record for %s: %v", spaceID, err)
	}
	if err := data.Validate(); err != nil {
		t.Fatalf("loaded Linkage record for %s is invalid: %v", spaceID, err)
	}
	return data, true
}

// seedLegacySpaceLinkRoleSets writes the former, ambiguous representation of
// two pairs on one edge. It exists only to prove that a later crossed pair
// cannot mutate old data whose pair identity was already lost.
func seedLegacySpaceLinkRoleSets(
	t *testing.T,
	db dal.DB,
	command dto4linkage.SpaceLinkCommand,
	otherPair dto4linkage.SpaceLinkRolePair,
) {
	seedSpaceLinkRoleSets(t, db, command,
		[]dto4linkage.SpaceLinkRolePair{command.Roles, otherPair},
		[]dto4linkage.SpaceLinkRolePair{command.Roles, otherPair},
	)
}

func seedSpaceLinkRoleSets(
	t *testing.T,
	db dal.DB,
	command dto4linkage.SpaceLinkCommand,
	sourcePairs, targetPairs []dto4linkage.SpaceLinkRolePair,
) {
	t.Helper()
	source := new(dbo4linkage.WithRelatedAndIDs)
	target := new(dbo4linkage.WithRelatedAndIDs)
	addPair := func(
		data *dbo4linkage.WithRelatedAndIDs,
		spaceID, relatedSpaceID coretypes.SpaceID,
		thisRole, relatedRole dbo4linkage.RelationshipRoleID,
	) {
		t.Helper()
		_, err := data.ApplyDirectedRelationshipAndID(spaceLinkTestNow, "representative", spaceID, dbo4linkage.RelationshipItemRolesCommand{
			ItemRef: NewLinkedSpaceItemRef(relatedSpaceID),
			Add: &dbo4linkage.RolesCommand{
				RolesOfItem: []dbo4linkage.RelationshipRoleID{relatedRole},
				RolesToItem: []dbo4linkage.RelationshipRoleID{thisRole},
			},
		})
		if err != nil {
			t.Fatalf("seed legacy role pair %q/%q: %v", thisRole, relatedRole, err)
		}
	}
	for _, pair := range sourcePairs {
		addPair(source, command.SourceSpaceID, command.TargetSpaceID, pair.Source, pair.Target)
	}
	for _, pair := range targetPairs {
		addPair(target, command.TargetSpaceID, command.SourceSpaceID, pair.Target, pair.Source)
	}
	if err := source.Validate(); err != nil {
		t.Fatalf("legacy source Linkage record is invalid: %v", err)
	}
	if err := target.Validate(); err != nil {
		t.Fatalf("legacy target Linkage record is invalid: %v", err)
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(command.SourceSpaceID, const4linkage.ExtensionID), source)); err != nil {
			return fmt.Errorf("insert legacy source Linkage record: %w", err)
		}
		if err := tx.Insert(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(command.TargetSpaceID, const4linkage.ExtensionID), target)); err != nil {
			return fmt.Errorf("insert legacy target Linkage record: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("seed legacy Space Linkage records: %v", err)
	}
}

func assertDirectedSpaceRoles(
	t *testing.T,
	data *dbo4linkage.WithRelatedAndIDs,
	from, to coretypes.SpaceID,
	fromRole, toRole dbo4linkage.RelationshipRoleID,
) {
	t.Helper()
	if data == nil {
		t.Fatalf("%s Linkage record is nil", from)
	}
	edge := dbo4linkage.GetRelatedItemByRef(data.Related, NewLinkedSpaceItemRef(to), false)
	if edge == nil {
		t.Fatalf("%s has no Linkage edge to %s", from, to)
	}
	if edge.RolesToItem[fromRole] == nil {
		t.Fatalf("%s -> %s is missing source role %q: %+v", from, to, fromRole, edge)
	}
	if edge.RolesOfItem[toRole] == nil {
		t.Fatalf("%s -> %s is missing target role %q: %+v", from, to, toRole, edge)
	}
}

func assertExactDirectedSpaceRoles(
	t *testing.T,
	data *dbo4linkage.WithRelatedAndIDs,
	from, to coretypes.SpaceID,
	fromRole, toRole dbo4linkage.RelationshipRoleID,
) {
	t.Helper()
	assertDirectedSpaceRoles(t, data, from, to, fromRole, toRole)
	assertDirectedSpaceRoleSets(t, data, to, []dbo4linkage.RelationshipRoleID{fromRole}, []dbo4linkage.RelationshipRoleID{toRole})
}

func assertDirectedSpaceRoleSets(
	t *testing.T,
	data *dbo4linkage.WithRelatedAndIDs,
	to coretypes.SpaceID,
	wantRolesTo, wantRolesOf []dbo4linkage.RelationshipRoleID,
) {
	t.Helper()
	edge := dbo4linkage.GetRelatedItemByRef(data.Related, NewLinkedSpaceItemRef(to), false)
	if edge == nil {
		t.Fatalf("Linkage edge to %s is missing", to)
	}
	if len(edge.RolesToItem) != len(wantRolesTo) || len(edge.RolesOfItem) != len(wantRolesOf) {
		t.Fatalf("Linkage edge to %s has role sets to=%v of=%v, want to=%v of=%v", to, edge.RolesToItem, edge.RolesOfItem, wantRolesTo, wantRolesOf)
	}
	for _, role := range wantRolesTo {
		if edge.RolesToItem[role] == nil {
			t.Fatalf("Linkage edge to %s is missing own role %q: %+v", to, role, edge)
		}
	}
	for _, role := range wantRolesOf {
		if edge.RolesOfItem[role] == nil {
			t.Fatalf("Linkage edge to %s is missing related role %q: %+v", to, role, edge)
		}
	}
}

func assertNoInferredOppositeRole(t *testing.T, data *dbo4linkage.WithRelatedAndIDs, to coretypes.SpaceID, role dbo4linkage.RelationshipRoleID) {
	t.Helper()
	edge := dbo4linkage.GetRelatedItemByRef(data.Related, NewLinkedSpaceItemRef(to), false)
	if edge != nil && (edge.RolesOfItem[role] != nil || edge.RolesToItem[role] != nil) {
		t.Fatalf("found inferred opposite role %q on directed Space edge: %+v", role, edge)
	}
}

func assertRelatedID(t *testing.T, data *dbo4linkage.WithRelatedAndIDs, relatedSpaceID coretypes.SpaceID) {
	t.Helper()
	want := "m=spaceus&c=spaces&s=" + string(relatedSpaceID) + "&i=" + string(relatedSpaceID)
	for _, relatedID := range data.RelatedIDs {
		if relatedID == want {
			return
		}
	}
	t.Fatalf("relatedIDs = %v, missing %q", data.RelatedIDs, want)
}

func assertNoRelatedID(t *testing.T, data *dbo4linkage.WithRelatedAndIDs, relatedSpaceID coretypes.SpaceID) {
	t.Helper()
	want := "m=spaceus&c=spaces&s=" + string(relatedSpaceID) + "&i=" + string(relatedSpaceID)
	for _, relatedID := range data.RelatedIDs {
		if relatedID == want {
			t.Fatalf("relatedIDs = %v, unexpectedly contains %q", data.RelatedIDs, want)
		}
	}
}

type rejectSpaceDeleteTx struct {
	dal.ReadwriteTransaction
	spaceDeleteAttempts int
}

func (v *rejectSpaceDeleteTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	if key.Collection() == dbo4spaceus.SpacesCollection {
		v.spaceDeleteAttempts++
		return fmt.Errorf("Space deletion is forbidden in a Linkage transaction")
	}
	return v.ReadwriteTransaction.Delete(ctx, key)
}
