package api4linkage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/facade4windowus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// This file is the "do not swap the authorizer" guard for the Space-link path,
// and it lives here rather than in windowus because THIS is where the shared
// instance is: coreSpaceLinkFacade is a single sync.OnceValue wrapping
// SpaceLinkOwnerAuthorizer, and it backs the public route
// POST /linkage/apply_space_link.
//
// SpaceLinkFacade binds exactly one authorizer at construction and Linkage
// deliberately has no global policy registration, so the tempting shortcut for
// a module that needs different rules is to replace the authorizer on the
// shared instance. Doing that would hand the window path's approval rules to
// every caller of that public route -- the "widen SpaceLinkFacade globally"
// hazard in its most direct form.
//
// The test therefore imports windowus on purpose: it constructs windowus's own
// facade first, exactly as production wiring does, and then proves the Core
// route is unaffected.

func TestWindowusDoesNotSwapTheCoreSpaceLinkAuthorizer(t *testing.T) {
	const (
		hostSpaceID = "school1"
		homeSpaceID = "family1"
		holderUID   = "uid-mum"
	)

	db := sneatcoretesting.NewMemoryDB()

	// A real, valid window record: windowus's own authorizer accepts an edge
	// backed by this, so it is the sharpest possible probe.
	window := &dbo4windowus.WindowDbo{
		HostSpaceID:      hostSpaceID,
		SubjectContactID: "child-a",
		HolderContactID:  "mum",
		HolderUserID:     holderUID,
		Relation:         dbo4windowus.WindowRelationParent,
		HomeSpaceID:      homeSpaceID,
		Scope:            []dbo4windowus.WindowScope{dbo4windowus.WindowScopeCalendar},
		Status:           dbo4windowus.WindowStatusActive,
		GrantedAt:        time.Now().UTC().Add(-time.Hour),
		GrantedBy:        "uid-staff",
	}
	windowID, err := dal4windowus.NewWindowID(window.SubjectContactID, window.HolderContactID)
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	entry, err := dal4windowus.NewWindowEntry(window.HostSpaceID, windowID, window)
	if err != nil {
		t.Fatalf("NewWindowEntry: %v", err)
	}
	if err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed window: %v", err)
	}

	command := dto4linkage.SpaceLinkCommand{
		SourceSpaceID: hostSpaceID,
		TargetSpaceID: homeSpaceID,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: const4windowus.SpaceLinkRoleWindowHost,
			Target: const4windowus.SpaceLinkRoleWindowHome,
		},
		Proof: dto4linkage.SpaceLinkProof{ID: windowID},
	}
	newCtx := func() facade.ContextWithUser {
		return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), holderUID)
	}

	// Production wiring order: windowus builds its own facade.
	if err = facade4windowus.NewWindowSpaceLinkFacade().Apply(newCtx(), command); err != nil {
		t.Fatalf("windowus' own facade refused a window-backed edge: %v", err)
	}

	// The Core route must be completely unmoved by that. Its authorizer refuses
	// every external claim proof outright, and this assertion pins the exact
	// reason so a swap cannot hide behind a generic refusal.
	err = coreSpaceLinkFacade().Apply(newCtx(), command)
	if err == nil {
		t.Fatal("the Core Space link route authorized a window proof: its authorizer has been swapped")
	}
	if !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("Core route refusal is not SpaceLinkOwnerAuthorizer's: %v", err)
	}
	if !strings.Contains(err.Error(), "SpaceLinkOwnerAuthorizer") {
		t.Fatalf("the Core route is no longer backed by SpaceLinkOwnerAuthorizer: %v", err)
	}
	if !strings.Contains(err.Error(), "external claim proofs are not configured") {
		t.Fatalf("the Core route's refusal changed shape: %v", err)
	}
}
