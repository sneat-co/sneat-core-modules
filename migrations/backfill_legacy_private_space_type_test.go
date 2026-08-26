// Copyright 2026 Sneat

package migrations_test

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/ext-contactus/backend/contactusmodels/briefs4contactus"
	"github.com/sneat-co/ext-contactus/backend/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-core-modules/migrations"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// legacyHomeSpaceDbo builds a SpaceDbo the way
// facade4auth.createDefaultUserSpacesTx wrote every user's home space before
// sneat-go-core commit 5ac2750 (2026-07-17): type "private", empty title,
// active status. Such a record fails its own Validate() today, because
// coretypes.IsValidSpaceType no longer recognises "private" at all.
func legacyHomeSpaceDbo() *dbo4spaceus.SpaceDbo {
	now := time.Now().UTC()
	return &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   migrations.LegacyPrivateSpaceType,
			Title:  "",
			Status: dbmodels.StatusActive,
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: "user1"},
		},
		WithUpdatedAndVersion: dbmodels.WithUpdatedAndVersion{
			UpdatedFields: with.UpdatedFields{UpdatedAt: now, UpdatedBy: "user1"},
			WithVersion:   dbmodels.WithVersion{Version: 1},
		},
	}
}

// legacyHomeUserSpaceBrief builds the matching embedded copy
// createDefaultUserSpacesTx wrote into the owning user's own `spaces` map in
// the SAME transaction as legacyHomeSpaceDbo.
func legacyHomeUserSpaceBrief() *dbo4userus.UserSpaceBrief {
	return &dbo4userus.UserSpaceBrief{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   migrations.LegacyPrivateSpaceType,
			Title:  "",
			Status: dbmodels.StatusActive,
		},
		UserContactID: "contact1",
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	}
}

func insertSpace(t *testing.T, ctx context.Context, db dal.DB, spaceID coretypes.SpaceID, data *dbo4spaceus.SpaceDbo) {
	t.Helper()
	entry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, data)
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return dal.WithoutValidation(tx).Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("failed to seed space %s: %v", spaceID, err)
	}
}

func insertUser(t *testing.T, ctx context.Context, db dal.DB, userID string, data *dbo4userus.UserDbo) {
	t.Helper()
	entry := dbo4userus.NewUserEntryWithDbo(userID, data)
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return dal.WithoutValidation(tx).Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("failed to seed user %s: %v", userID, err)
	}
}

func readSpace(t *testing.T, ctx context.Context, db dal.DB, spaceID coretypes.SpaceID) *dbo4spaceus.SpaceDbo {
	t.Helper()
	entry := dbo4spaceus.NewSpaceEntry(spaceID)
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatalf("failed to read back space %s: %v", spaceID, err)
	}
	return entry.Data
}

func readUser(t *testing.T, ctx context.Context, db dal.DB, userID string) *dbo4userus.UserDbo {
	t.Helper()
	entry := dbo4userus.NewUserEntry(userID)
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatalf("failed to read back user %s: %v", userID, err)
	}
	return entry.Data
}

// userWithLegacyHomeSpace builds a fully valid UserDbo (mirroring the
// minimal valid fixture in dbo4userus/test_user_dto.go, since a real
// account this migration would touch in production has a complete profile)
// carrying one legacy-shaped embedded space brief, with SpaceIDs kept
// consistent (validateSpaces() requires len(Spaces) == len(SpaceIDs)).
func userWithLegacyHomeSpace(spaceID string, brief *dbo4userus.UserSpaceBrief) *dbo4userus.UserDbo {
	now := time.Now().UTC()
	return &dbo4userus.UserDbo{
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: "user"},
		},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:   briefs4contactus.ContactTypePerson,
				Gender: "unknown",
				Names: &person.NameFields{
					FirstName: "Firstname",
					LastName:  "Lastname",
				},
				AgeGroup: "unknown",
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{
				HostOrApp:  "unit-test",
				RemoteAddr: "127.0.0.1",
			},
		},
		Spaces:   map[string]*dbo4userus.UserSpaceBrief{spaceID: brief},
		SpaceIDs: []string{spaceID},
	}
}

// TestBackfillLegacyPrivateSpaceType_RewritesBothLocations covers the core
// regression end to end: a legacy home space is rewritten from "private" to
// "personal" in BOTH the spaces document and the owning user's embedded
// copy, first reported (not written) in a dry run, then actually persisted,
// then confirmed idempotent on a second real run.
func TestBackfillLegacyPrivateSpaceType_RewritesBothLocations(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"
	const userID = "user1"

	broken := legacyHomeSpaceDbo()
	if err := broken.Validate(); err == nil {
		t.Fatal("test setup bug: legacyHomeSpaceDbo() unexpectedly already validates")
	}
	insertSpace(t, ctx, db, spaceID, broken)

	// Note: UserSpaceBrief.Validate() already tolerates the raw "private"
	// value on read (coretypes.CanonicalSpaceType), so this does NOT fail
	// Validate() the way the space document above does. That tolerance is
	// exactly why the stale value survives silently instead of being
	// caught — direct-comparison consumers (GetPersonalSpaceID,
	// coretypes.NewSpaceRef) still see the raw "private" string, which is
	// what this migration corrects.
	brokenBrief := legacyHomeUserSpaceBrief()
	insertUser(t, ctx, db, userID, userWithLegacyHomeSpace(string(spaceID), brokenBrief))

	// Dry run: reports the change but writes nothing.
	dry, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.MatchedSpaces != 1 || len(dry.ChangedSpaceIDs) != 1 || dry.ChangedSpaceIDs[0] != string(spaceID) {
		t.Errorf("dry run space result = %+v, want MatchedSpaces=1 ChangedSpaceIDs=[%s]", dry, spaceID)
	}
	if dry.MatchedUserSpaces != 1 || len(dry.ChangedUserSpaceIDs) != 1 || dry.ChangedUserSpaceIDs[0] != userID+"/"+string(spaceID) {
		t.Errorf("dry run user-space result = %+v, want MatchedUserSpaces=1 ChangedUserSpaceIDs=[%s/%s]", dry, userID, spaceID)
	}
	if len(dry.SkippedSpaces) != 0 || len(dry.SkippedUserSpaces) != 0 {
		t.Errorf("dry run unexpectedly skipped something: %+v", dry)
	}

	// Nothing was written yet.
	if got := readSpace(t, ctx, db, spaceID); got.Type != migrations.LegacyPrivateSpaceType {
		t.Fatalf("dry run persisted a space rewrite; type = %q", got.Type)
	}
	if got := readUser(t, ctx, db, userID); got.Spaces[string(spaceID)].Type != migrations.LegacyPrivateSpaceType {
		t.Fatalf("dry run persisted a user-space rewrite; type = %q", got.Spaces[string(spaceID)].Type)
	}

	// Real run: same conclusions, but persisted this time.
	live, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("real run: %v", err)
	}
	if live.MatchedSpaces != dry.MatchedSpaces || len(live.ChangedSpaceIDs) != len(dry.ChangedSpaceIDs) {
		t.Errorf("real run space result (%+v) disagrees with dry run (%+v)", live, dry)
	}
	if live.MatchedUserSpaces != dry.MatchedUserSpaces || len(live.ChangedUserSpaceIDs) != len(dry.ChangedUserSpaceIDs) {
		t.Errorf("real run user-space result (%+v) disagrees with dry run (%+v)", live, dry)
	}

	fixedSpace := readSpace(t, ctx, db, spaceID)
	if fixedSpace.Type != coretypes.SpaceTypePersonal {
		t.Errorf("space Type = %q, want %q", fixedSpace.Type, coretypes.SpaceTypePersonal)
	}
	if err := fixedSpace.Validate(); err != nil {
		t.Errorf("rewritten space still fails Validate(): %v", err)
	}

	fixedUser := readUser(t, ctx, db, userID)
	fixedBrief := fixedUser.Spaces[string(spaceID)]
	if fixedBrief.Type != coretypes.SpaceTypePersonal {
		t.Errorf("user's embedded space Type = %q, want %q", fixedBrief.Type, coretypes.SpaceTypePersonal)
	}
	if err := fixedBrief.Validate(); err != nil {
		t.Errorf("rewritten embedded brief still fails Validate(): %v", err)
	}

	// Idempotent: a second real run must not touch the now-valid records.
	second, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("second real run: %v", err)
	}
	if second.MatchedSpaces != 0 || second.MatchedUserSpaces != 0 {
		t.Errorf("second run matched %+v, want nothing (already fixed)", second)
	}
	if len(second.ChangedSpaceIDs) != 0 || len(second.ChangedUserSpaceIDs) != 0 {
		t.Errorf("second run changed %+v, want nothing (already fixed)", second)
	}
}

// TestBackfillLegacyPrivateSpaceType_AlreadyPersonal_NeverScanned covers
// idempotency at the query level directly: a space already of type
// "personal" is not even matched by the type=="private" filter, so it can
// never be touched, let alone rewritten.
func TestBackfillLegacyPrivateSpaceType_AlreadyPersonal_NeverScanned(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"

	valid := legacyHomeSpaceDbo()
	valid.Type = coretypes.SpaceTypePersonal
	if err := valid.Validate(); err != nil {
		t.Fatalf("test setup bug: valid personal space fails Validate(): %v", err)
	}
	insertSpace(t, ctx, db, spaceID, valid)

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}
	if result.ScannedSpaces != 0 || result.MatchedSpaces != 0 {
		t.Errorf("result = %+v, want a personal-typed space to never be scanned or matched", result)
	}

	if got := readSpace(t, ctx, db, spaceID); got.Type != coretypes.SpaceTypePersonal {
		t.Errorf("space Type changed unexpectedly: %q", got.Type)
	}
}

// TestBackfillLegacyPrivateSpaceType_NonEmptyTitle_SkippedNotRewritten
// covers the brief's explicit caution: a "private" record with a non-empty
// title does not look like the default home space
// createDefaultUserSpacesTx created, so it must be reported for a human
// decision, never silently rewritten.
func TestBackfillLegacyPrivateSpaceType_NonEmptyTitle_SkippedNotRewritten(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"
	const userID = "user1"

	titled := legacyHomeSpaceDbo()
	titled.Title = "My Custom Space"
	insertSpace(t, ctx, db, spaceID, titled)

	titledBrief := legacyHomeUserSpaceBrief()
	titledBrief.Title = "My Custom Space"
	insertUser(t, ctx, db, userID, userWithLegacyHomeSpace(string(spaceID), titledBrief))

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}

	if result.MatchedSpaces != 1 || len(result.ChangedSpaceIDs) != 0 {
		t.Errorf("space result = %+v, want matched but not changed", result)
	}
	if len(result.SkippedSpaces) != 1 || result.SkippedSpaces[0].ID != string(spaceID) || result.SkippedSpaces[0].Reason != migrations.SkipReasonNonEmptyTitle {
		t.Errorf("SkippedSpaces = %+v, want one entry for %s with reason %q", result.SkippedSpaces, spaceID, migrations.SkipReasonNonEmptyTitle)
	}

	if result.MatchedUserSpaces != 1 || len(result.ChangedUserSpaceIDs) != 0 {
		t.Errorf("user-space result = %+v, want matched but not changed", result)
	}
	wantUserSpaceID := userID + "/" + string(spaceID)
	if len(result.SkippedUserSpaces) != 1 || result.SkippedUserSpaces[0].ID != wantUserSpaceID || result.SkippedUserSpaces[0].Reason != migrations.SkipReasonNonEmptyTitle {
		t.Errorf("SkippedUserSpaces = %+v, want one entry for %s with reason %q", result.SkippedUserSpaces, wantUserSpaceID, migrations.SkipReasonNonEmptyTitle)
	}

	// Left exactly as found: still "private", still titled.
	untouchedSpace := readSpace(t, ctx, db, spaceID)
	if untouchedSpace.Type != migrations.LegacyPrivateSpaceType || untouchedSpace.Title != "My Custom Space" {
		t.Errorf("titled space was modified: %+v", untouchedSpace)
	}
	untouchedUser := readUser(t, ctx, db, userID)
	if brief := untouchedUser.Spaces[string(spaceID)]; brief.Type != migrations.LegacyPrivateSpaceType || brief.Title != "My Custom Space" {
		t.Errorf("titled user-space was modified: %+v", brief)
	}
}

// TestBackfillLegacyPrivateSpaceType_UnexpectedStatus_Skipped covers the
// other named example from the brief: an empty/unknown status also means
// "not the shape of a default home space" and must be reported, not guessed
// at.
func TestBackfillLegacyPrivateSpaceType_UnexpectedStatus_Skipped(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"

	noStatus := legacyHomeSpaceDbo()
	noStatus.Status = ""
	insertSpace(t, ctx, db, spaceID, noStatus)

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}
	if len(result.SkippedSpaces) != 1 || result.SkippedSpaces[0].Reason != migrations.SkipReasonUnexpectedStatus {
		t.Errorf("SkippedSpaces = %+v, want one entry with reason %q", result.SkippedSpaces, migrations.SkipReasonUnexpectedStatus)
	}
	if got := readSpace(t, ctx, db, spaceID); got.Type != migrations.LegacyPrivateSpaceType {
		t.Errorf("space with unexpected status was modified: %+v", got)
	}
}

// TestBackfillLegacyPrivateSpaceType_StillInvalidAfterRewrite_Skipped covers
// a "private" record that looks like a default home space (empty title,
// known status) but has some OTHER defect, so it would still fail
// Validate() even after the type is corrected. It must never be partially
// patched.
func TestBackfillLegacyPrivateSpaceType_StillInvalidAfterRewrite_Skipped(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"

	brokenBeyondType := legacyHomeSpaceDbo()
	brokenBeyondType.CreatedAt = time.Time{} // also missing createdAt: fixing type alone will not make it valid.
	insertSpace(t, ctx, db, spaceID, brokenBeyondType)

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}
	if len(result.ChangedSpaceIDs) != 0 {
		t.Errorf("ChangedSpaceIDs = %v, want none (record is still broken after the type fix)", result.ChangedSpaceIDs)
	}
	if len(result.SkippedSpaces) != 1 || result.SkippedSpaces[0].Reason != migrations.SkipReasonStillInvalidAfterRewrite {
		t.Errorf("SkippedSpaces = %+v, want one entry with reason %q", result.SkippedSpaces, migrations.SkipReasonStillInvalidAfterRewrite)
	}
	if got := readSpace(t, ctx, db, spaceID); got.Type != migrations.LegacyPrivateSpaceType {
		t.Errorf("still-invalid space was modified: %+v", got)
	}
}

// TestBackfillLegacyPrivateSpaceType_UserSpaceBrief_IndependentOfSpaceDoc
// covers a user's embedded copy drifting from the master space document:
// the space document is already "personal" (already fixed, or never
// legacy), but the user's own cached copy is still "private". The two
// locations are corrected independently.
func TestBackfillLegacyPrivateSpaceType_UserSpaceBrief_IndependentOfSpaceDoc(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const spaceID coretypes.SpaceID = "space1"
	const userID = "user1"

	alreadyFixedSpace := legacyHomeSpaceDbo()
	alreadyFixedSpace.Type = coretypes.SpaceTypePersonal
	insertSpace(t, ctx, db, spaceID, alreadyFixedSpace)

	staleBrief := legacyHomeUserSpaceBrief()
	insertUser(t, ctx, db, userID, userWithLegacyHomeSpace(string(spaceID), staleBrief))

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}
	if result.MatchedSpaces != 0 {
		t.Errorf("MatchedSpaces = %d, want 0 (space doc already fixed)", result.MatchedSpaces)
	}
	if result.MatchedUserSpaces != 1 || len(result.ChangedUserSpaceIDs) != 1 {
		t.Errorf("user-space result = %+v, want the stale embedded copy to be matched and changed", result)
	}

	fixedUser := readUser(t, ctx, db, userID)
	if got := fixedUser.Spaces[string(spaceID)].Type; got != coretypes.SpaceTypePersonal {
		t.Errorf("user's embedded space Type = %q, want %q", got, coretypes.SpaceTypePersonal)
	}
}

// TestBackfillLegacyPrivateSpaceType_UnrelatedUserDefect_AbortsWithPartialResult
// documents real, load-bearing behaviour: rewriteUserSpaceBriefs persists via
// tx.Set, which validates the WHOLE UserDbo before writing (the DAL's normal
// write path, not something this migration adds) — not just the rewritten
// brief. A user record broken for some OTHER reason (here: no ContactBase at
// all) fails that write and aborts the run, matching
// migrations.RepairStandardTrackerMaterialisation's precedent of failing
// fast on a write error rather than silently limping past it. Work already
// committed for an earlier, healthy user (processed first, in document-ID
// order) is not rolled back, and the partial Result is still returned
// alongside the error.
func TestBackfillLegacyPrivateSpaceType_UnrelatedUserDefect_AbortsWithPartialResult(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	const healthySpaceID coretypes.SpaceID = "spaceA"
	const brokenSpaceID coretypes.SpaceID = "spaceB"
	const healthyUserID = "user1-healthy" // sorts before the broken one.
	const brokenUserID = "user2-broken-contact-base"

	insertUser(t, ctx, db, healthyUserID, userWithLegacyHomeSpace(string(healthySpaceID), legacyHomeUserSpaceBrief()))

	// A user record with a legacy home-space brief but NO ContactBase at
	// all: correctable at the brief level, but the document as a whole will
	// never pass tx.Set's full-record validation.
	brokenUser := &dbo4userus.UserDbo{
		Spaces:   map[string]*dbo4userus.UserSpaceBrief{string(brokenSpaceID): legacyHomeUserSpaceBrief()},
		SpaceIDs: []string{string(brokenSpaceID)},
	}
	insertUser(t, ctx, db, brokenUserID, brokenUser)

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: true})
	if err == nil {
		t.Fatal("expected an error from the broken user's write, got nil")
	}

	// The healthy user, processed first, was still fixed and persisted.
	fixedHealthyUser := readUser(t, ctx, db, healthyUserID)
	if got := fixedHealthyUser.Spaces[string(healthySpaceID)].Type; got != coretypes.SpaceTypePersonal {
		t.Errorf("healthy user's embedded space Type = %q, want %q (should have been fixed before the abort)", got, coretypes.SpaceTypePersonal)
	}
	if len(result.ChangedUserSpaceIDs) == 0 {
		t.Errorf("Result = %+v, want the healthy user's fix reflected in the partial result", result)
	}

	// The broken user is untouched: the write never landed.
	untouchedBrokenUser := readUser(t, ctx, db, brokenUserID)
	if got := untouchedBrokenUser.Spaces[string(brokenSpaceID)].Type; got != migrations.LegacyPrivateSpaceType {
		t.Errorf("broken user's embedded space Type = %q, want it untouched at %q", got, migrations.LegacyPrivateSpaceType)
	}
}
