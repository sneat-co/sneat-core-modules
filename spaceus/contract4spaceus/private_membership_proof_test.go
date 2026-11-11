package contract4spaceus_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestClaimCoreProofMinter_RefusesExternalCallersAndFabricatedProofs(t *testing.T) {
	_, err := contract4spaceus.ClaimCoreProofMinter()
	require.ErrorIs(t, err, facade.ErrForbidden)

	var uninit contract4spaceus.CoreProofMinter
	_, err = uninit.SealPrivateMembershipProof(contract4spaceus.PrivateMembershipProofClaims{})
	require.ErrorIs(t, err, facade.ErrForbidden)
	_, err = uninit.SealHistoryPublicationProof(contract4spaceus.HistoryPublicationProofClaims{})
	require.ErrorIs(t, err, facade.ErrForbidden)

	claims := contract4spaceus.PrivateMembershipProofClaims{
		SpaceID:              "group_1",
		ParentSpaceID:        "company_1",
		InviteGate:           "cm.group_join",
		SpaceStatus:          dbmodels.StatusActive,
		LifecycleEpoch:       "0123456789abcdef0123456789abcdef",
		LineageID:            "fedcba9876543210fedcba9876543210",
		ActorUID:             "attacker",
		AccountContinuityID:  "11112222333344445555666677778888",
		ContactID:            "contact_1",
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		Roles:                []string{"member"},
		MembershipGeneration: "mgen-1",
		BindingGeneration:    "bgen-1",
	}
	require.NoError(t, claims.ValidateShape())

	var fabricated contract4spaceus.PrivateMembershipProof
	require.False(t, fabricated.IsVerifiedByCore(), "struct literal outside Core must never pass IsVerifiedByCore")
	require.ErrorIs(t, fabricated.Validate(), contract4spaceus.ErrPrivateMembershipForbidden)
	require.Error(t, fabricated.ValidateShape())

	rawJSON, err := json.Marshal(claims)
	require.NoError(t, err)
	require.ErrorIs(t, json.Unmarshal(rawJSON, &fabricated), contract4spaceus.ErrPrivateMembershipForbidden)
	require.False(t, fabricated.IsVerifiedByCore())
}

func TestPrivateMembershipContracts_ValidateInputs(t *testing.T) {
	require.Error(t, contract4spaceus.PrivateMembershipSubjectKind("unknown").Validate())
	require.NoError(t, contract4spaceus.PrivateMembershipSubjectMember.Validate())
	require.NoError(t, contract4spaceus.PrivateMembershipSubjectRoleHolder.Validate())

	req := contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:     "group_1",
		ActorUID:    "user_1",
		SubjectKind: contract4spaceus.PrivateMembershipSubjectRoleHolder,
	}
	require.ErrorContains(t, req.Validate(), "requiredRole is required")
	req.RequiredRole = "mentor"
	require.NoError(t, req.Validate())
	req.ExpectedAccountContinuityID = "BAD_HEX"
	require.ErrorContains(t, req.Validate(), "expectedAccountContinuityId")
	req.ExpectedAccountContinuityID = "11112222333344445555666677778888"
	require.NoError(t, req.Validate())

	contSnap := contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID:              "group_1",
		ContactID:            "c1",
		ActorUID:             "user_1",
		AccountContinuityID:  "11112222333344445555666677778888",
		Status:               dbmodels.StatusActive,
		Roles:                []string{"member"},
		MembershipGeneration: "mg1",
		BindingGeneration:    "bg1",
		AuthorityEventID:     "ev1",
	}
	require.NoError(t, contSnap.Validate())
	contSnap.Status = dbmodels.StatusArchived
	require.Error(t, contSnap.Validate())

	recip := contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID:              "group_1",
		ActorUID:             "user_1",
		AccountContinuityID:  "11112222333344445555666677778888",
		ContactID:            "c1",
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		Roles:                []string{"member"},
		MembershipGeneration: "mg1",
		BindingGeneration:    "bg1",
		AuthorityEventID:     "ev1",
		Active:               true,
	}
	require.NoError(t, recip.Validate())
	recip.Active = false
	require.Error(t, recip.Validate())

	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	mutReq := contract4spaceus.PrivateMembershipMutationRequest{
		Action:               contract4spaceus.PrivateMembershipMutationAdmit,
		SpaceID:              "group_1",
		InviteGate:           "cm.group_join",
		ActorUID:             "user_1",
		AccountContinuityID:  "11112222333344445555666677778888",
		ContactID:            "c1",
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		Roles:                []string{"member"},
		MembershipGeneration: "mg1",
		BindingGeneration:    "bg1",
		AuthorityEventID:     "ev1",
		OccurredAt:           now,
	}
	require.NoError(t, mutReq.Validate())
	mutReq.Action = "bad"
	require.Error(t, mutReq.Validate())

	ev := contract4spaceus.VerifiedPrivateMembershipEvent{
		Action:               contract4spaceus.PrivateMembershipMutationAdmit,
		SpaceID:              "group_1",
		InviteGate:           "cm.group_join",
		ActorUID:             "user_1",
		AccountContinuityID:  "11112222333344445555666677778888",
		ContactID:            "c1",
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		Roles:                []string{"member"},
		MembershipGeneration: "mg1",
		BindingGeneration:    "bg1",
		AuthorityEventID:     "ev1",
		OccurredAt:           now,
	}
	require.NoError(t, ev.Validate())
	ev.AuthorityEventID = ""
	require.Error(t, ev.Validate())
}

func TestChildSpaceLifecycleContracts_ValidateInputs(t *testing.T) {
	snap := contract4spaceus.SpaceLifecycleAndLineageSnapshot{
		SpaceID:                      "child_1",
		ParentSpaceID:                "parent_1",
		SpaceType:                    "team",
		Status:                       dbmodels.StatusActive,
		LifecycleEpoch:               "0123456789abcdef0123456789abcdef",
		LineageID:                    "fedcba9876543210fedcba9876543210",
		CreatedBy:                    "owner_1",
		CreatedByAccountContinuityID: "11112222333344445555666677778888",
		Version:                      1,
		UpdatedAt:                    time.Now().UTC(),
	}
	require.NoError(t, snap.Validate())

	snap.LineageID = "NOT_HEX"
	require.Error(t, snap.Validate())

	tr := contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID:      "child_1",
		TargetStatus: dbmodels.StatusArchived,
	}
	require.NoError(t, tr.Validate())
	tr.TargetStatus = dbmodels.StatusDeleted
	require.Error(t, tr.Validate())

	enr := contract4spaceus.SpaceLegacyLineageEnrollmentRequest{
		SpaceID:                          "child_1",
		ExpectedParentSpaceID:            "parent_1",
		ActorUID:                         "owner_1",
		ExpectedOwnerUID:                 "owner_1",
		ExpectedOwnerAccountContinuityID: "11112222333344445555666677778888",
	}
	require.NoError(t, enr.Validate())
	enr.ExpectedOwnerUID = ""
	require.Error(t, enr.Validate())
	enr.ExpectedOwnerUID = "owner_1"
	enr.ExpectedOwnerAccountContinuityID = "not-canonical"
	require.Error(t, enr.Validate())
}
