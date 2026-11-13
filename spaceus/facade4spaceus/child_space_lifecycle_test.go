package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

var childLifecycleTestSeq uint64

func TestChildSpaceLifecycleAuthority_ArchiveRestoreRotatesEpochAndPreservesLineage(t *testing.T) {
	seq := atomic.AddUint64(&childLifecycleTestSeq, 1)
	sfx := fmt.Sprintf("%d", seq)
	gate := "test.childlifecycle.gate." + sfx
	companyID := coretypes.SpaceID("cl_company_" + sfx)
	childID := coretypes.SpaceID("cl_child_" + sfx)
	const (
		ownerUID   = "cl_owner_1"
		sysUID     = "cl_sys_1"
		sysContact = "c_cl_sys_1"
	)
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{companyID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "cl_marker_" + sfx,
		ReservedRoles:     []string{"cl-system"},
	}))

	prevBootstrap := getContactusBootstrapContributor()
	resetContactusBootstrapContributorForTest()
	RegisterContactusBootstrapContributor(&testBootstrapContactContributor{})
	t.Cleanup(func() {
		contributorMu.Lock()
		contactusBootstrapContributor = prevBootstrap
		contributorMu.Unlock()
	})

	db := newProtectedMemoryDB(t)
	seedPrivateUserWithoutSpaceBriefs(t, db, ownerUID)

	_, err := BootstrapReservedSpace(context.Background(), db, contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         companyID,
		SpaceType:       coretypes.SpaceTypeCompany,
		Gate:            gate,
		Marker:          "cl_marker_" + sfx,
		Title:           "CL Company",
		OwnerUserID:     ownerUID,
		ReservedUserID:  sysUID,
		SystemContactID: sysContact,
		SystemRoles:     []string{"cl-system"},
	})
	require.NoError(t, err)

	now := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	cEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	cLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	child := dbo4spaceus.NewSpaceEntryWithDbo(childID, &dbo4spaceus.SpaceDbo{
		LifecycleEpoch: cEpoch,
		LineageID:      cLineage,
		InviteGate:     gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:          coretypes.SpaceTypeTeam,
			Title:         "System Child Group",
			Status:        dbmodels.StatusActive,
			ParentSpaceID: string(companyID),
		},
		WithUserIDs: dbmodels.WithUserIDs{UserIDs: []string{sysUID}},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: sysUID},
		},
	})
	child.Data.CountryID = with.UnknownCountryID
	child.Data.IncreaseVersion(now, sysUID)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, child.Record)
	}))

	sysParams := &contract4spaceus.VerifySystemPrincipalParams{
		SpaceID:                      companyID,
		ContactID:                    sysContact,
		ExpectedUserID:               sysUID,
		RequiredRole:                 "cl-system",
		ExpectedMembershipGeneration: "mgen-boot-1",
		ExpectedBindingGeneration:    "bgen-boot-1",
		Gate:                         gate,
	}

	authority := NewChildSpaceLifecycleAuthority()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), sysUID)

	// No-op active->active preserves both epoch and lineage with zero writes.
	noopSnap, err := authority.TransitionChildSpaceStatus(ctx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:               childID,
		ExpectedParentSpaceID: companyID,
		ExpectedLineageID:     cLineage,
		TargetStatus:          dbmodels.StatusActive,
		SystemPrincipal:       sysParams,
	})
	require.NoError(t, err)
	require.Equal(t, cEpoch, noopSnap.LifecycleEpoch)
	require.Equal(t, cLineage, noopSnap.LineageID)

	// Archive rotates epoch and preserves original LineageID.
	archived, err := authority.TransitionChildSpaceStatus(ctx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:               childID,
		ExpectedParentSpaceID: companyID,
		ExpectedLineageID:     cLineage,
		TargetStatus:          dbmodels.StatusArchived,
		SystemPrincipal:       sysParams,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusArchived, archived.Status)
	require.NotEqual(t, cEpoch, archived.LifecycleEpoch)
	require.Equal(t, cLineage, archived.LineageID)

	// Restore rotates epoch again and still preserves original LineageID.
	restored, err := authority.TransitionChildSpaceStatus(ctx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:               childID,
		ExpectedParentSpaceID: companyID,
		ExpectedLineageID:     cLineage,
		TargetStatus:          dbmodels.StatusActive,
		SystemPrincipal:       sysParams,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusActive, restored.Status)
	require.NotEqual(t, cEpoch, restored.LifecycleEpoch)
	require.NotEqual(t, archived.LifecycleEpoch, restored.LifecycleEpoch)
	require.Equal(t, cLineage, restored.LineageID)

	// Unauthorized stranger fails closed with zero writes.
	strangerCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "stranger_uid")
	_, err = authority.TransitionChildSpaceStatus(strangerCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:      childID,
		TargetStatus: dbmodels.StatusArchived,
	})
	require.ErrorIs(t, err, facade.ErrForbidden)
}

func TestSpaceLegacyLineageEnrollment_ReadBeforeWriteAndRecreationMintsDistinctLineage(t *testing.T) {
	withLifecycleContributor(t)
	db := newProtectedMemoryDB(t)
	user := newLifecycleCreationUser(t)
	ownerContID, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	user.Data.AccountContinuityID = ownerContID
	user.Data.CreatedAt = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	insertRenameFixtures(t, db, user.Record)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), user.ID)

	// Recreation at the same SpaceID mints both a fresh LifecycleEpoch and a fresh LineageID.
	req := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeGroup,
		Title:     "Lineage Recreation",
		RequestID: "recreate-lineage-check",
	}
	first, err := CreateSpace(ctx, req)
	require.NoError(t, err)
	require.True(t, first.Created)
	require.NoError(t, dbo4spaceus.ValidateSpaceLineageID(first.Space.Data.LineageID))
	require.Equal(t, ownerContID, first.Space.Data.CreatedByAccountContinuityID)

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(txCtx, first.Space.Key)
	}))

	second, err := CreateSpace(ctx, req)
	require.NoError(t, err)
	require.True(t, second.Created)
	require.Equal(t, first.Space.ID, second.Space.ID)
	require.NotEqual(t, first.Space.Data.LifecycleEpoch, second.Space.Data.LifecycleEpoch)
	require.NotEqual(t, first.Space.Data.LineageID, second.Space.Data.LineageID, "recreated Space at same ID must never inherit original lineage")

	// Clear epoch & lineage on a child Space to simulate a pre-enrollment legacy child.
	childID := coretypes.SpaceID("legacy_child_enroll")
	legacyCreatedAt := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	legacyChild := dbo4spaceus.NewSpaceEntryWithDbo(childID, newValidSpaceDbo([]string{user.ID}))
	legacyChild.Data.Type = coretypes.SpaceTypeTeam
	legacyChild.Data.Title = "Legacy Child"
	legacyChild.Data.ParentSpaceID = string(second.Space.ID)
	legacyChild.Data.CreatedBy = user.ID
	legacyChild.Data.CreatedByAccountContinuityID = ownerContID
	legacyChild.Data.CreatedAt = legacyCreatedAt
	legacyChild.Data.LifecycleEpoch = ""
	legacyChild.Data.LineageID = ""
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(txCtx, legacyChild.Record)
	}))

	authority := NewChildSpaceLifecycleAuthority()

	// Non-transaction or nil read transaction fails closed.
	_, err = authority.ReadSpaceLifecycleAndLineageInSession(context.Background(), nil, childID)
	require.ErrorIs(t, err, contract4spaceus.ErrChildSpaceLifecycleUnavailable)

	// Before enrollment, reading lifecycle+lineage in a real ReadonlyTransaction fails closed.
	err = db.RunReadonlyTransaction(context.Background(), func(roCtx context.Context, tx dal.ReadTransaction) error {
		_, rErr := authority.ReadSpaceLifecycleAndLineageInSession(roCtx, tx, childID)
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrChildSpaceLifecycleUnavailable)

	// M4: Unauthenticated caller supplying guessed CreatedBy UID + continuity ID is refused!
	err = db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 user.ID,
			ExpectedOwnerAccountContinuityID: ownerContID,
		})
		return pErr
	})
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	// Wrong owner UID or mismatched AccountContinuityID is refused even with authenticated context.
	err = db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 "wrong_owner",
			ExpectedOwnerAccountContinuityID: ownerContID,
		})
		return pErr
	})
	require.ErrorIs(t, err, facade.ErrForbidden)

	otherContID, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	err = db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 user.ID,
			ExpectedOwnerAccountContinuityID: otherContID,
		})
		return pErr
	})
	require.ErrorIs(t, err, facade.ErrForbidden)

	// M5: If a same-UID user account was recreated AFTER the legacy Space was created, enrollment fails closed.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry(user.ID)
		if err := tx.Get(txCtx, u.Record); err != nil {
			return err
		}
		u.Data.CreatedAt = legacyCreatedAt.Add(time.Hour)
		return tx.Set(txCtx, u.Record)
	}))
	err = db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 user.ID,
			ExpectedOwnerAccountContinuityID: ownerContID,
		})
		return pErr
	})
	require.ErrorIs(t, err, facade.ErrForbidden)

	// Restore canonical pre-Space owner CreatedAt so valid enrollment succeeds.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry(user.ID)
		if err := tx.Get(txCtx, u.Record); err != nil {
			return err
		}
		u.Data.CreatedAt = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
		return tx.Set(txCtx, u.Record)
	}))

	// Valid two-phase enrollment performs all reads before writes and is idempotent on replay.
	var enrolled contract4spaceus.SpaceLifecycleAndLineageSnapshot
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 user.ID,
			ExpectedOwnerAccountContinuityID: ownerContID,
		})
		require.NoError(t, pErr)
		enrolled = plan.Snapshot()
		return plan.Apply(txCtx, tx)
	}))
	require.NoError(t, enrolled.Validate())
	require.Equal(t, ownerContID, enrolled.CreatedByAccountContinuityID)

	// Replay preserves the enrolled epoch and lineage without mutating version.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          childID,
			ExpectedParentSpaceID:            second.Space.ID,
			ActorUID:                         user.ID,
			ExpectedOwnerUID:                 user.ID,
			ExpectedOwnerAccountContinuityID: ownerContID,
		})
		require.NoError(t, pErr)
		require.Equal(t, enrolled.LifecycleEpoch, plan.Snapshot().LifecycleEpoch)
		require.Equal(t, enrolled.LineageID, plan.Snapshot().LineageID)
		require.Equal(t, enrolled.Version, plan.Snapshot().Version)
		return plan.Apply(txCtx, tx)
	}))

	// Corrupt lineage fails closed.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, legacyChild.Key, []update.Update{update.ByFieldName("lineageId", "corrupt")})
	}))
	err = db.RunReadonlyTransaction(context.Background(), func(roCtx context.Context, tx dal.ReadTransaction) error {
		_, rErr := authority.ReadSpaceLifecycleAndLineageInSession(roCtx, tx, childID)
		return rErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrChildSpaceLifecycleUnavailable)
}

func TestChildSpaceLifecycleAuthority_M7_OptInGateWritePolicyEnforcement(t *testing.T) {
	seq := atomic.AddUint64(&childLifecycleTestSeq, 1)
	sfx := fmt.Sprintf("m7_%d", seq)
	denyGate := "test.childlifecycle.optedin.deny." + sfx
	allowGate := "test.childlifecycle.optedin.allow." + sfx
	parentDenyID := coretypes.SpaceID("cl_m7_co_deny_" + sfx)
	childDenyID := coretypes.SpaceID("cl_m7_ch_deny_" + sfx)
	legacyDenyID := coretypes.SpaceID("cl_m7_leg_deny_" + sfx)
	childAllowID := coretypes.SpaceID("cl_m7_ch_allow_" + sfx)
	childUngatedID := coretypes.SpaceID("cl_m7_ch_ungated_" + sfx)
	parentPlainID := coretypes.SpaceID("cl_m7_co_plain_" + sfx)

	const (
		parentMgrUID = "m7_parent_mgr"
		childMgrUID  = "m7_child_mgr"
		sysUID       = "m7_sys_uid"
		sysContact   = "c_m7_sys"
	)

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              denyGate,
		ReservedSpaceIDs:  []coretypes.SpaceID{parentDenyID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "m7_marker_" + sfx,
		ReservedRoles:     []string{"m7-system"},
	}))
	// Register process-level denial on denyGate (cannot be overridden by context authorizer!).
	require.NoError(t, OptInGateWritePolicy(denyGate, nil))

	prevBootstrap := getContactusBootstrapContributor()
	resetContactusBootstrapContributorForTest()
	RegisterContactusBootstrapContributor(&testBootstrapContactContributor{})
	t.Cleanup(func() {
		contributorMu.Lock()
		contactusBootstrapContributor = prevBootstrap
		contributorMu.Unlock()
	})

	db := newProtectedMemoryDB(t)
	now := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)

	seedManager := func(uid string) string {
		u := dbo4userus.NewUserEntry(uid)
		contID, err := dbo4userus.NewAccountContinuityID()
		require.NoError(t, err)
		u.Data.AccountContinuityID = contID
		u.Data.Type = briefs4contactus.ContactTypePerson
		u.Data.Status = dbmodels.StatusActive
		u.Data.Gender, u.Data.AgeGroup = dbmodels.GenderUnknown, dbmodels.AgeGroupAdult
		u.Data.Names = &person.NameFields{FirstName: uid}
		u.Data.CountryID = with.UnknownCountryID
		u.Data.CreatedAt, u.Data.CreatedBy = now.Add(-time.Hour), uid
		u.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, u.Record)
		}))
		return contID
	}
	_ = seedManager(parentMgrUID)
	childMgrContID := seedManager(childMgrUID)

	_, err := BootstrapReservedSpace(context.Background(), db, contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         parentDenyID,
		SpaceType:       coretypes.SpaceTypeCompany,
		Gate:            denyGate,
		Marker:          "m7_marker_" + sfx,
		Title:           "M7 Deny Company",
		OwnerUserID:     parentMgrUID,
		ReservedUserID:  sysUID,
		SystemContactID: sysContact,
		SystemRoles:     []string{"m7-system"},
	})
	require.NoError(t, err)

	origEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	origLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	plainEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	plainLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)

	mkSpace := func(id coretypes.SpaceID, parent coretypes.SpaceID, gate, ep, lin string, users []string) dbo4spaceus.SpaceEntry {
		s := dbo4spaceus.NewSpaceEntryWithDbo(id, &dbo4spaceus.SpaceDbo{
			InviteGate:     gate,
			LifecycleEpoch: ep,
			LineageID:      lin,
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:          coretypes.SpaceTypeTeam,
				Title:         string(id),
				Status:        dbmodels.StatusActive,
				ParentSpaceID: string(parent),
			},
			WithUserIDs: dbmodels.WithUserIDs{UserIDs: users},
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: now},
				CreatedByField: with.CreatedByField{CreatedBy: childMgrUID},
			},
		})
		if parent == "" {
			s.Data.Type = coretypes.SpaceTypeCompany
		}
		s.Data.CreatedByAccountContinuityID = childMgrContID
		s.Data.CountryID = with.UnknownCountryID
		s.Data.IncreaseVersion(now, childMgrUID)
		return s
	}

	childDeny := mkSpace(childDenyID, parentDenyID, denyGate, origEpoch, origLineage, []string{childMgrUID, sysUID})
	legacyDeny := mkSpace(legacyDenyID, parentDenyID, denyGate, "", "", []string{childMgrUID, sysUID})
	parentPlain := mkSpace(parentPlainID, "", "", plainEpoch, plainLineage, []string{parentMgrUID, childMgrUID})
	allowEpoch, _ := dbo4spaceus.NewSpaceLifecycleEpoch()
	allowLin, _ := dbo4spaceus.NewSpaceLineageID()
	ungatedEpoch, _ := dbo4spaceus.NewSpaceLifecycleEpoch()
	ungatedLin, _ := dbo4spaceus.NewSpaceLineageID()
	childAllow := mkSpace(childAllowID, parentPlainID, allowGate, allowEpoch, allowLin, []string{childMgrUID})
	childUngated := mkSpace(childUngatedID, parentPlainID, "", ungatedEpoch, ungatedLin, []string{childMgrUID})

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Grant parentMgr manager brief on parentDenyID and childMgr manager brief on child Spaces.
		pSpace := dbo4spaceus.NewSpaceEntry(parentDenyID)
		if err := tx.Get(ctx, pSpace.Record); err != nil {
			return err
		}
		pSpace.Data.UserIDs = append(pSpace.Data.UserIDs, parentMgrUID)
		pMgr := dbo4userus.NewUserEntry(parentMgrUID)
		if err := tx.Get(ctx, pMgr.Record); err != nil {
			return err
		}
		pMgr.Data.SetSpaceBrief(parentDenyID, &dbo4userus.UserSpaceBrief{
			SpaceBrief: pSpace.Data.SpaceBrief, UserContactID: "c_pmgr", Roles: []string{const4contactus.SpaceMemberRoleOwner},
		})
		cMgr := dbo4userus.NewUserEntry(childMgrUID)
		if err := tx.Get(ctx, cMgr.Record); err != nil {
			return err
		}
		for _, sp := range []dbo4spaceus.SpaceEntry{childDeny, legacyDeny, parentPlain, childAllow, childUngated} {
			cMgr.Data.SetSpaceBrief(sp.ID, &dbo4userus.UserSpaceBrief{
				SpaceBrief: sp.Data.SpaceBrief, UserContactID: "c_cmgr", Roles: []string{const4contactus.SpaceMemberRoleOwner},
			})
			if err := tx.Set(ctx, sp.Record); err != nil {
				return err
			}
		}
		if err := tx.Set(ctx, pSpace.Record); err != nil {
			return err
		}
		if err := tx.Set(ctx, pMgr.Record); err != nil {
			return err
		}
		return tx.Set(ctx, cMgr.Record)
	}))

	authority := NewChildSpaceLifecycleAuthority()
	permissiveCtxAuth := GatedWriteAuthorizerFunc(func(context.Context, dal.ReadSession, GatedWriteParams) error {
		return nil
	})
	baseWithOverrideAttempt := WithGatedWriteAuthorizer(facade.WithSneatDB(context.Background(), db), permissiveCtxAuth)

	sysParams := &contract4spaceus.VerifySystemPrincipalParams{
		SpaceID:                      parentDenyID,
		ContactID:                    sysContact,
		ExpectedUserID:               sysUID,
		RequiredRole:                 "m7-system",
		ExpectedMembershipGeneration: "mgen-boot-1",
		ExpectedBindingGeneration:    "bgen-boot-1",
		Gate:                         denyGate,
	}

	// 1. Registered gate denial blocks child manager, parent manager, AND system principal even when context carries permissive authorizer!
	for _, tc := range []struct {
		name   string
		uid    string
		sysPrn *contract4spaceus.VerifySystemPrincipalParams
	}{
		{name: "child_manager", uid: childMgrUID},
		{name: "parent_manager", uid: parentMgrUID},
		{name: "system_principal", uid: sysUID, sysPrn: sysParams},
	} {
		actorCtx := facade.NewContextWithUserID(baseWithOverrideAttempt, tc.uid)
		_, tErr := authority.TransitionChildSpaceStatus(actorCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
			SpaceID:         childDenyID,
			TargetStatus:    dbmodels.StatusArchived,
			SystemPrincipal: tc.sysPrn,
		})
		require.ErrorIs(t, tErr, contract4spaceus.ErrGatedWriteDenied, "transition must be denied for %s", tc.name)
	}

	// Verify status and LifecycleEpoch of childDenyID are completely unchanged!
	unchanged := dbo4spaceus.NewSpaceEntry(childDenyID)
	require.NoError(t, db.Get(context.Background(), unchanged.Record))
	require.Equal(t, dbmodels.StatusActive, unchanged.Data.Status)
	require.Equal(t, origEpoch, unchanged.Data.LifecycleEpoch)

	// Legacy enrollment on denyGate is ALSO denied for both owner manager and system principal!
	ownerDenyCtx := facade.NewContextWithUserID(baseWithOverrideAttempt, childMgrUID)
	err = db.RunReadwriteTransaction(ownerDenyCtx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, pErr := authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(txCtx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
			SpaceID:                          legacyDenyID,
			ExpectedParentSpaceID:            parentDenyID,
			ActorUID:                         childMgrUID,
			ExpectedOwnerUID:                 childMgrUID,
			ExpectedOwnerAccountContinuityID: childMgrContID,
		})
		return pErr
	})
	require.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// 2. Opted-in gate with explicit authorizer inspecting ChildSpaceLifecycleWritePayload succeeds!
	var sawPayload ChildSpaceLifecycleWritePayload
	explicitAllow := GatedWriteAuthorizerFunc(func(_ context.Context, _ dal.ReadSession, params GatedWriteParams) error {
		if params.Action == WriteActionTransitionChildSpaceStatus {
			if p, ok := params.Payload.(ChildSpaceLifecycleWritePayload); ok {
				sawPayload = p
				return nil
			}
		}
		return contract4spaceus.ErrGatedWriteDenied
	})
	allowCtx := facade.NewContextWithUserID(WithOptedInGate(facade.WithSneatDB(context.Background(), db), allowGate, explicitAllow), childMgrUID)
	allowedSnap, err := authority.TransitionChildSpaceStatus(allowCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:      childAllowID,
		TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusArchived, allowedSnap.Status)
	require.Equal(t, childAllowID, sawPayload.SpaceID)
	require.Equal(t, "archived", sawPayload.TargetStatus)

	// 3. Ungated child Space remains legacy-compatible and transitions cleanly.
	ungatedCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), childMgrUID)
	ungatedSnap, err := authority.TransitionChildSpaceStatus(ungatedCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:      childUngatedID,
		TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusArchived, ungatedSnap.Status)
}

func TestSpaceusDataCleanupParticipant_RefusesDeleteWhileHistoryLineageExists(t *testing.T) {
	db := newProtectedMemoryDB(t)
	ownerID := "cleanup_owner"
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

	lineageID, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)

	space := dbo4spaceus.NewSpaceEntry("history_protected_group")
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Title = "Protected Group"
	space.Data.Status = dbmodels.StatusActive
	space.Data.LifecycleEpoch = epoch
	space.Data.LineageID = lineageID
	space.Data.UserIDs = []string{ownerID}
	space.Data.CreatedBy, space.Data.CreatedAt = ownerID, now
	space.Data.UpdatedBy, space.Data.UpdatedAt = ownerID, now
	space.Data.Version = 1

	user := dbo4userus.NewUserEntry(ownerID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = dbmodels.StatusActive
	user.Data.Names = &person.NameFields{FirstName: "Owner"}
	user.Data.Gender, user.Data.AgeGroup = "unknown", "unknown"
	user.Data.CountryID = with.UnknownCountryID
	user.Data.CreatedAt, user.Data.CreatedBy = now, ownerID
	user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
	user.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
		SpaceBrief: space.Data.SpaceBrief, UserContactID: "c1", Roles: []string{const4contactus.SpaceMemberRoleOwner},
	})

	anchor := &dbo4spaceus.HistoryLineageDbo{
		Version:        1,
		SpaceID:        space.ID,
		LineageID:      lineageID,
		OriginOwnerUID: ownerID,
		EnrollmentMode: "created",
		CreatedAt:      now,
	}
	anchorRec := dalrecord.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(space.ID, lineageID), anchor)

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []dalrecord.Record{space.Record, user.Record, anchorRec})
	}))

	participant := SpaceDataCleanupParticipant()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cleanup, cErr := participant.PrepareSpaceDataCleanup(ctx, tx, contract4spaceus.SpaceDataCleanupRequest{
			SpaceID:  space.ID,
			ModuleID: const4spaceus.ExtensionID,
		})
		require.NoError(t, cErr)
		require.False(t, cleanup.IsEmpty(), "Space holding history lineage data must refuse blind deletion")
		return nil
	}))
}

type testBootstrapContactContributor struct{}

func (t *testBootstrapContactContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	_ string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	_ time.Time,
) ([]dalrecord.Record, error) {
	key := dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4contactus.ExtensionID, "contacts", systemContactID)
	cb := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			UserID:   reservedUserID,
			Roles:    systemRoles,
			Joined:   true,
			Gender:   dbmodels.GenderUnknown,
			AgeGroup: dbmodels.AgeGroupAdult,
			Names:    &person.NameFields{FirstName: "Sys"},
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "mgen-boot-1",
		BindingGeneration:    "bgen-boot-1",
	}
	return []dalrecord.Record{dalrecord.NewRecordWithData(key, cb)}, nil
}

// The canonical owner and Space are produced by the actual CreateSpace path;
// only the original-lineage anchor is added for this bounded owner-read race.
type lineageAnchorRetryFixture struct {
	db        dal.DB
	ctx       facade.ContextWithUser
	authority *ChildSpaceLifecycleAuthority
	space     dbo4spaceus.SpaceEntry
	owner     dbo4userus.UserEntry
	anchor    dalrecord.Record
}

func newLineageAnchorRetryFixture(t *testing.T) lineageAnchorRetryFixture {
	t.Helper()
	withLifecycleContributor(t)
	db := newProtectedMemoryDB(t)
	owner := newLifecycleCreationUser(t)
	continuity, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	owner.Data.AccountContinuityID = continuity
	owner.Data.CreatedAt = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	insertRenameFixtures(t, db, owner.Record)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(t.Context(), db), owner.ID)
	made, err := CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Anchor retry fixture", RequestID: "anchor-retry"})
	require.NoError(t, err)
	anchor := &dbo4spaceus.HistoryLineageDbo{Version: 1, SpaceID: made.Space.ID, SpaceType: coretypes.CanonicalSpaceType(made.Space.Data.Type), LineageID: made.Space.Data.LineageID, OriginOwnerUID: owner.ID, OriginOwnerAccountContinuityID: continuity, EnrollmentMode: "legacy_enrolled", CreatedAt: made.Space.Data.CreatedAt}
	require.NoError(t, anchor.Validate())
	record := dalrecord.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(made.Space.ID, anchor.LineageID), anchor)
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, record) }))
	require.NoError(t, db.Get(t.Context(), made.Space.Record))
	return lineageAnchorRetryFixture{db: db, ctx: ctx, authority: NewChildSpaceLifecycleAuthority(), space: made.Space, owner: owner, anchor: record}
}
func (f lineageAnchorRetryFixture) run(ctx context.Context, tx dal.ReadwriteTransaction, path string) (contract4spaceus.SpaceLifecycleAndLineageSnapshot, error) {
	if path == "read" {
		return f.authority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, f.space.ID)
	}
	plan, err := f.authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, contract4spaceus.SpaceLegacyLineageEnrollmentRequest{SpaceID: f.space.ID, AllowRootSpace: true, ActorUID: f.owner.ID, ExpectedOwnerUID: f.owner.ID, ExpectedOwnerAccountContinuityID: f.owner.Data.AccountContinuityID})
	if err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, err
	}
	return plan.Snapshot(), plan.Apply(ctx, tx)
}

type lineageAnchorRetryTx struct {
	dal.ReadwriteTransaction
	get func(context.Context, dalrecord.Record) error
}

func (tx lineageAnchorRetryTx) Get(ctx context.Context, r dalrecord.Record) error {
	return tx.get(ctx, r)
}

func TestChildSpaceLineageAnchorConflictPreservesCauseAndRetries(t *testing.T) {
	for _, path := range []string{"read", "enroll"} {
		t.Run(path, func(t *testing.T) {
			f := newLineageAnchorRetryFixture(t)
			before, err := json.Marshal(f.space.Data)
			require.NoError(t, err)
			attempts := 0
			interleaved := false
			var storageConflict, wrappedConflict error
			var got contract4spaceus.SpaceLifecycleAndLineageSnapshot
			err = f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				attempts++
				decorated := &lineageAnchorRetryTx{ReadwriteTransaction: tx, get: func(ctx context.Context, r dalrecord.Record) error {
					if r.Key().Equal(f.anchor.Key()) && !interleaved {
						interleaved = true
						// A separate client commits after the outer read snapshot. The real
						// memory adapter, not an injected conflict sentinel, rejects its read.
						f.anchor.Data().(*dbo4spaceus.HistoryLineageDbo).Version++
						require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(other context.Context, otherTx dal.ReadwriteTransaction) error {
							return otherTx.Set(other, f.anchor)
						}))
					}
					e := tx.Get(ctx, r)
					if dalgo2memory.IsTransactionConflict(e) {
						storageConflict = e
					}
					return e
				}}
				var e error
				got, e = f.run(ctx, decorated, path)
				if e != nil && wrappedConflict == nil {
					wrappedConflict = e
				}
				return e
			})
			require.Error(t, storageConflict, "fixture did not create a real adapter conflict")
			require.ErrorIs(t, wrappedConflict, contract4spaceus.ErrSpaceLineageUnavailable)
			require.ErrorIs(t, wrappedConflict, storageConflict, "lineage wrapper discarded the real cause")
			require.True(t, dalgo2memory.IsTransactionConflict(wrappedConflict))
			require.NoError(t, err, "existing DAL retry must admit the unchanged owning operation")
			require.Equal(t, 2, attempts)
			require.Equal(t, f.space.Data.LineageID, got.LineageID)
			require.NoError(t, f.db.Get(t.Context(), f.space.Record))
			after, err := json.Marshal(f.space.Data)
			require.NoError(t, err)
			require.Equal(t, string(before), string(after), "read/replay repaired or changed Space metadata")
		})
	}
}

func TestChildSpaceLineageAnchorStorageFailureKeepsCauseWithoutRetry(t *testing.T) {
	for _, path := range []string{"read", "enroll"} {
		t.Run(path, func(t *testing.T) {
			f := newLineageAnchorRetryFixture(t)
			cause := errors.New("anchor storage unavailable")
			attempts := 0
			err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				attempts++
				_, e := f.run(ctx, &lineageAnchorRetryTx{ReadwriteTransaction: tx, get: func(ctx context.Context, r dalrecord.Record) error {
					if r.Key().Equal(f.anchor.Key()) {
						return cause
					}
					return tx.Get(ctx, r)
				}}, path)
				return e
			})
			require.ErrorIs(t, err, contract4spaceus.ErrSpaceLineageUnavailable)
			require.ErrorIs(t, err, cause)
			require.False(t, dalgo2memory.IsTransactionConflict(err))
			require.Equal(t, 1, attempts)
		})
	}
}

func TestChildSpaceLineageAnchorRefusalsRemainNonRetryable(t *testing.T) {
	for _, path := range []string{"read", "enroll"} {
		t.Run(path+"/corrupt_anchor", func(t *testing.T) {
			f := newLineageAnchorRetryFixture(t)
			f.anchor.Data().(*dbo4spaceus.HistoryLineageDbo).OriginOwnerAccountContinuityID = strings.Repeat("b", 32)
			require.NoError(t, f.db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, f.anchor) }))
			attempts := 0
			err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				attempts++
				_, e := f.run(ctx, tx, path)
				return e
			})
			require.ErrorIs(t, err, contract4spaceus.ErrSpaceLineageUnavailable)
			require.False(t, dalgo2memory.IsTransactionConflict(err))
			require.Equal(t, 1, attempts)
		})
	}
	t.Run("unauthorized_enrollment", func(t *testing.T) {
		f := newLineageAnchorRetryFixture(t)
		attempts := 0
		err := f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			attempts++
			_, e := f.run(ctx, tx, "enroll")
			return e
		})
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		require.False(t, dalgo2memory.IsTransactionConflict(err))
		require.Equal(t, 1, attempts)
	})
	t.Run("missing_lineage", func(t *testing.T) {
		f := newLineageAnchorRetryFixture(t)
		require.NoError(t, f.db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, f.space.Key, []update.Update{update.ByFieldName("lineageId", "")})
		}))
		err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			snapshot, e := f.run(ctx, tx, "read")
			require.Equal(t, contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, snapshot)
			return e
		})
		require.Error(t, err)
		require.False(t, dalgo2memory.IsTransactionConflict(err))
	})
}
