package facade4spaceus

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// TestUpdateSpaceTitle_GatedWritePolicy verifies that UpdateSpaceTitle honors process
// gate policy: registered deny overrides context-allow, asserting unchanged Space and
// user brief titles, with authorized and legacy successes.
func TestUpdateSpaceTitle_GatedWritePolicy(t *testing.T) {
	const (
		managerID = "mgr-title-1"
		memberID  = "mbr-title-1"
		denyGate  = "test.gate.update_title.deny"
		allowGate = "test.gate.update_title.allow"
	)

	// Register process denial
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionUpdateSpaceTitle {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))

	// Register process allow
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("spgatedtitle1")
	space := newSpaceForRename(spaceID, "Original Title", managerID, memberID)
	space.Data.InviteGate = denyGate
	manager := newUserForRename(managerID, space, const4contactus.SpaceMemberRoleOwner)
	member := newUserForRename(memberID, space, const4contactus.SpaceMemberRoleMember)
	insertRenameFixtures(t, db, space.Record, manager.Record, member.Record)

	// 1. Process-registered deny must win against context-allow attempt
	allowingAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	ctxWithAllow := facade.NewContextWithUserID(
		contract4spaceus.WithOptedInGate(facade.WithSneatDB(context.Background(), db), denyGate, allowingAuth),
		managerID,
	)

	req := dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "Attempted Gated Title",
	}
	_, err := UpdateSpaceTitle(ctxWithAllow, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// Readback: assert unchanged space and user brief records
	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	reloadedManager := dbo4userus.NewUserEntry(managerID)
	reloadedMember := dbo4userus.NewUserEntry(memberID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	require.NoError(t, db.Get(context.Background(), reloadedManager.Record))
	require.NoError(t, db.Get(context.Background(), reloadedMember.Record))
	assert.Equal(t, "Original Title", reloadedSpace.Data.Title)
	assert.Equal(t, "Original Title", reloadedManager.Data.Spaces[string(spaceID)].Title)
	assert.Equal(t, "Original Title", reloadedMember.Data.Spaces[string(spaceID)].Title)

	// 2. Authorized success
	space.Data.InviteGate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}))
	ctxAllowed := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), managerID)
	reqAllowed := dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "Authorized Renamed Title",
	}
	got, err := UpdateSpaceTitle(ctxAllowed, reqAllowed)
	require.NoError(t, err)
	assert.Equal(t, "Authorized Renamed Title", got.Data.Title)

	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	require.NoError(t, db.Get(context.Background(), reloadedManager.Record))
	require.NoError(t, db.Get(context.Background(), reloadedMember.Record))
	assert.Equal(t, "Authorized Renamed Title", reloadedSpace.Data.Title)
	assert.Equal(t, "Authorized Renamed Title", reloadedManager.Data.Spaces[string(spaceID)].Title)
	assert.Equal(t, "Authorized Renamed Title", reloadedMember.Data.Spaces[string(spaceID)].Title)

	// 3. Legacy ungated success
	space.Data.InviteGate = ""
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}))
	reqLegacy := dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "Legacy Renamed Title",
	}
	gotLegacy, err := UpdateSpaceTitle(ctxAllowed, reqLegacy)
	require.NoError(t, err)
	assert.Equal(t, "Legacy Renamed Title", gotLegacy.Data.Title)
}

// TestClaimPublicSlug_GatedWritePolicy verifies that ClaimPublicSlug honors process
// gate policy: registered deny overrides context-allow, asserting no slug claim is written
// and space publicSlug remains nil.
func TestClaimPublicSlug_GatedWritePolicy(t *testing.T) {
	const (
		userID    = "usr-claim-slug"
		denyGate  = "test.gate.claim_slug.deny"
		allowGate = "test.gate.claim_slug.allow"
	)

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionClaimPublicSlug {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("spgatedclaim1")
	space := newSpaceForPublicSlug(spaceID, userID)
	space.Data.InviteGate = denyGate
	insertPublicSlugFixtures(t, db, space.Record)

	allowingAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	ctxWithAllow := facade.NewContextWithUserID(
		contract4spaceus.WithOptedInGate(facade.WithSneatDB(context.Background(), db), denyGate, allowingAuth),
		userID,
	)

	// 1. Process deny overrides context allow
	req := dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "Denied Slug Title",
	}
	_, err := ClaimPublicSlug(ctxWithAllow, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// Readback: space public slug remains nil, slug record does not exist
	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	assert.Nil(t, reloadedSpace.Data.PublicSlug, "space publicSlug must remain nil on denial")

	_, resolveErr := slugs.Resolve(context.Background(), db, publicSlugNamespace, "denied-slug-title")
	assert.Error(t, resolveErr, "denied slug must not resolve")

	// 2. Authorized success
	space.Data.InviteGate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}))
	ctxAllowed := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	reqAllowed := dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "Allowed Slug Title",
	}
	gotAllowed, err := ClaimPublicSlug(ctxAllowed, reqAllowed)
	require.NoError(t, err)
	require.NotNil(t, gotAllowed.Data.PublicSlug)
	assert.Equal(t, slugs.Slug("allowed-slug-title"), gotAllowed.Data.PublicSlug.Slug)

	// 3. Legacy ungated success
	spaceID2 := coretypes.SpaceID("spungatedclaim2")
	space2 := newSpaceForPublicSlug(spaceID2, userID)
	space2.Data.InviteGate = ""
	insertPublicSlugFixtures(t, db, space2.Record)
	reqLegacy := dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID2},
		Namespace:    publicSlugNamespace,
		Slug:         "Legacy Slug Title",
	}
	gotLegacy, err := ClaimPublicSlug(ctxAllowed, reqLegacy)
	require.NoError(t, err)
	require.NotNil(t, gotLegacy.Data.PublicSlug)
	assert.Equal(t, slugs.Slug("legacy-slug-title"), gotLegacy.Data.PublicSlug.Slug)
}

// TestRenamePublicSlug_GatedWritePolicy verifies that RenamePublicSlug honors process
// gate policy: registered deny overrides context-allow, asserting old slug remains active,
// new slug is not claimed, and space publicSlug is unchanged.
func TestRenamePublicSlug_GatedWritePolicy(t *testing.T) {
	const (
		userID    = "usr-rename-slug"
		denyGate  = "test.gate.rename_slug.deny"
		allowGate = "test.gate.rename_slug.allow"
	)

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionRenamePublicSlug {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("spgatedrename1")
	space := newSpaceForPublicSlug(spaceID, userID)
	space.Data.InviteGate = denyGate
	insertPublicSlugFixtures(t, db, space.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	// Seed initial slug directly through dal/slugs
	var initialClaim slugs.Slug
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		var claimErr error
		initialClaim, claimErr = slugs.Claim(
			c, tx, publicSlugNamespace, "initial-slug",
			string(spaceID), dbo4spaceus.PublicSlugTargetKind, slugs.WithClaimedBy(userID),
		)
		return claimErr
	}))
	space.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Scope: publicSlugNamespace, Slug: initialClaim}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	}))

	// 1. Process deny overrides context allow
	allowingAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	ctxWithAllow := facade.NewContextWithUserID(
		contract4spaceus.WithOptedInGate(facade.WithSneatDB(context.Background(), db), denyGate, allowingAuth),
		userID,
	)

	renameReq := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "denied-new-slug",
	}
	_, err := RenamePublicSlug(ctxWithAllow, renameReq)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// Readback: old slug still active, new slug not claimed, space unchanged
	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	assert.Equal(t, slugs.Slug("initial-slug"), reloadedSpace.Data.PublicSlug.Slug)

	resolved, err := slugs.Resolve(context.Background(), db, publicSlugNamespace, "initial-slug")
	require.NoError(t, err)
	assert.Equal(t, string(spaceID), resolved.TargetID)

	_, resolveErr := slugs.Resolve(context.Background(), db, publicSlugNamespace, "denied-new-slug")
	assert.Error(t, resolveErr, "denied new slug must not exist")

	// 2. Authorized success
	space.Data.InviteGate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	}))
	reqAllowed := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "allowed-new-slug",
	}
	gotAllowed, err := RenamePublicSlug(ctx, reqAllowed)
	require.NoError(t, err)
	assert.Equal(t, slugs.Slug("allowed-new-slug"), gotAllowed.Data.PublicSlug.Slug)

	// Old slug is tombstoned pointing to new slug
	resolvedOld, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "initial-slug")
	require.NoError(t, err)
	assert.True(t, resolvedOld.Tombstoned)
	assert.Equal(t, slugs.Slug("allowed-new-slug"), resolvedOld.SuccessorSlug)

	// 3. Legacy ungated success
	space.Data.InviteGate = ""
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	}))
	reqLegacy := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "legacy-new-slug",
	}
	gotLegacy, err := RenamePublicSlug(ctx, reqLegacy)
	require.NoError(t, err)
	assert.Equal(t, slugs.Slug("legacy-new-slug"), gotLegacy.Data.PublicSlug.Slug)
}

// TestRegisterSpace_GatedWritePolicy verifies that RegisterSpace configureRegisteredSpace phase
// honors process gate policy:
// 1. Initial creation commits valid child/receipt first.
// 2. Denied configuration refuses, but initial space and receipt are honestly retained in DB.
// 3. Space modules, countryID, and publicSlug remain unconfigured.
// 4. Replay with same request re-runs configure phase: refuses if still denied, succeeds if allowed.
// 5. Legacy ungated space registers completely.
func TestRegisterSpace_GatedWritePolicy(t *testing.T) {
	const (
		denyGate  = "gametable.register_deny"
		allowGate = "gametable.register_allow"
		regUID    = "usrreggated1"
	)

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionRegisterSpace {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	userCtx := setupRegisterSpace(t)
	db, dbErr := facade.GetSneatDB(userCtx)
	require.NoError(t, dbErr)
	ctx := userCtx

	// Seed registered contactus contributor that creates canonical contact
	RegisterContactusSpaceContributor(&mockContributor{})

	owner := TrustedGateOwner{
		GateValue:          denyGate,
		ModuleValue:        string(gametableExtID),
		CreatorUserIDValue: regUID,
		OperationIDValue:   "op-reg-1",
		SystemCreator:      true,
	}

	allowingAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	ctxWithAllow := facade.NewContextWithUserID(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, denyGate, allowingAuth), owner),
		regUID,
	)

	// Seed user in memory DB
	userEntry := dbo4userus.NewUserEntry(regUID)
	userEntry.Data.Type = briefs4contactus.ContactTypePerson
	userEntry.Data.Status = dbmodels.StatusActive
	userEntry.Data.Names = &person.NameFields{FirstName: "Reg", LastName: "User"}
	userEntry.Data.Gender = "unknown"
	userEntry.Data.AgeGroup = "unknown"
	userEntry.Data.CountryID = with.UnknownCountryID
	userEntry.Data.CreatedAt = time.Now()
	userEntry.Data.CreatedBy = regUID
	userEntry.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	userEntry.Data.Spaces = make(map[string]*dbo4userus.UserSpaceBrief)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, userEntry.Record)
	}))

	req := dto4spaceus.RegisterSpaceRequest{
		ExtensionID: gametableExtID,
		Title:       "Gated Gaming Table",
		RequestID:   "req-reg-deny-1",
		CountryID:   "US",
		Slug:        "gated-gaming-table",
	}

	// 1. Initial register attempt with process deny: Phase 1 creates space/receipt, Phase 2 fails on config
	resp, err := RegisterSpace(ctxWithAllow, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	assert.NotEmpty(t, resp.SpaceID, "space ID was allocated in phase 1")

	// Verify Phase 1 effects ARE honestly retained in DB:
	// Child space exists
	reloadedSpace := dbo4spaceus.NewSpaceEntry(resp.SpaceID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	assert.Equal(t, denyGate, reloadedSpace.Data.InviteGate)

	// Receipt exists
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(SystemChildReceiptKey(resp.SpaceID), &receipt)))
	assert.Equal(t, string(resp.SpaceID), receipt.SpaceID)
	assert.Equal(t, denyGate, receipt.Gate)

	// Phase 2 effects are NOT applied:
	// Modules do NOT contain gametable
	assert.False(t, slices.Contains(reloadedSpace.Data.Modules, string(gametableExtID)), "extension module marker must not be configured on denial")
	// CountryID is not set to US
	assert.NotEqual(t, "US", reloadedSpace.Data.CountryID, "countryID must not be configured to US on denial")
	// Public slug is nil
	assert.Nil(t, reloadedSpace.Data.PublicSlug, "publicSlug must not be configured on denial")

	// 2. Replay with same RequestID while policy still denies:
	// Phase 1 replays onto existing space/receipt, Phase 2 refuses again
	_, replayDenyErr := RegisterSpace(ctxWithAllow, req)
	require.Error(t, replayDenyErr)
	assert.ErrorIs(t, replayDenyErr, contract4spaceus.ErrGatedWriteDenied)

	// 3. Replay with allowed gate policy:
	// Update space gate to allowGate and owner gate to allowGate
	ownerAllowed := owner
	ownerAllowed.GateValue = allowGate
	reloadedSpace.Data.InviteGate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, reloadedSpace.Record)
	}))
	// Also update receipt gate so replay matches
	receipt.Gate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(SystemChildReceiptKey(resp.SpaceID), &receipt))
	}))

	ctxAllowed := facade.NewContextWithUserID(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, allowGate, allowingAuth), ownerAllowed),
		regUID,
	)
	respAllowed, err := RegisterSpace(ctxAllowed, req)
	require.NoError(t, err)
	assert.Equal(t, resp.SpaceID, respAllowed.SpaceID, "replay must return same space ID")
	assert.Contains(t, respAllowed.Modules, string(gametableExtID))

	// Readback: Phase 2 effects are now applied
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	assert.Contains(t, reloadedSpace.Data.Modules, string(gametableExtID))
	assert.Equal(t, "US", reloadedSpace.Data.CountryID)
	require.NotNil(t, reloadedSpace.Data.PublicSlug)

	// 4. Legacy ungated space registration
	ctxLegacy := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), regUID)
	reqLegacy := dto4spaceus.RegisterSpaceRequest{
		ExtensionID: gametableExtID,
		Title:       "Legacy Gaming Table",
		RequestID:   "req-reg-legacy-1",
		CountryID:   "CA",
		Slug:        "legacy-gaming-table",
	}
	respLegacy, err := RegisterSpace(ctxLegacy, reqLegacy)
	require.NoError(t, err)
	require.NotEmpty(t, respLegacy.SpaceID)
	assert.Contains(t, respLegacy.Modules, string(gametableExtID))

	reloadedLegacy := dbo4spaceus.NewSpaceEntry(respLegacy.SpaceID)
	require.NoError(t, db.Get(context.Background(), reloadedLegacy.Record))
	assert.Empty(t, reloadedLegacy.Data.InviteGate)
	assert.Contains(t, reloadedLegacy.Data.Modules, string(gametableExtID))
	assert.Equal(t, "CA", reloadedLegacy.Data.CountryID)
}
