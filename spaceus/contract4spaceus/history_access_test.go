package contract4spaceus_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryAccessContracts_PolicyAndPublicationValidation(t *testing.T) {
	policy := contract4spaceus.HistoryResourcePolicy{
		Kind:                   contract4spaceus.HistoryResourceKindCheckIn,
		DefaultVisibility:      contract4spaceus.HistoryVisibilityShared,
		NewMemberHistoryWindow: contract4spaceus.DefaultNewMemberHistoryWindow,
		RequestExpiryTTL:       contract4spaceus.DefaultHistoryRequestExpiryTTL,
	}
	require.NoError(t, policy.Validate())

	subMicro := policy
	subMicro.NewMemberHistoryWindow = 500 * time.Nanosecond
	require.ErrorContains(t, subMicro.Validate(), "whole microseconds")

	negTTL := policy
	negTTL.RequestExpiryTTL = -time.Second
	require.ErrorContains(t, negTTL.Validate(), "cannot be negative")

	require.Error(t, contract4spaceus.HistoryVisibility("friends_only").Validate())
	require.Error(t, contract4spaceus.HistoryResourceKind("   ").Validate())

	exp := contract4spaceus.HistoryPublicationResourceExpectation{
		ResourceID:               "r1",
		ExpectedSourceRef:        "src/r1",
		ExpectedSourceVersion:    "sv1",
		ExpectedStorageGen:       "sg1",
		ExpectedAuthorityVersion: 1,
	}
	require.NoError(t, exp.Validate())
	missingRef := exp
	missingRef.ExpectedSourceRef = ""
	require.ErrorContains(t, missingRef.Validate(), "expectedSourceRef")
	zeroAuth := exp
	zeroAuth.ExpectedAuthorityVersion = 0
	require.ErrorContains(t, zeroAuth.Validate(), "expectedAuthorityVersion")

	pubClaims := contract4spaceus.HistoryPublicationProofClaims{
		SpaceID:        "group_1",
		LineageID:      "0123456789abcdef0123456789abcdef",
		LifecycleEpoch: "fedcba9876543210fedcba9876543210",
		AudienceMode:   contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
		AudienceDigest: "digest-1",
		RecipientUIDs:  []string{"bob"},
		Resources: []contract4spaceus.HistoryPublicationResourceBinding{{
			ResourceID:        "r1",
			SourceRef:         "src/r1",
			SourceVersion:     "sv1",
			StorageGeneration: "sg1",
			AuthorityVersion:  1,
		}},
		IssuedAt: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC),
	}
	require.NoError(t, pubClaims.ValidateShape())

	var fabricatedPub contract4spaceus.HistoryPublicationProof
	require.False(t, fabricatedPub.IsVerifiedByCore())
	require.ErrorIs(t, fabricatedPub.Validate(), contract4spaceus.ErrHistoryForbidden)
	require.ErrorIs(t, fabricatedPub.ValidateForTransaction(nil), contract4spaceus.ErrHistoryForbidden)

	rawJSON, err := json.Marshal(pubClaims)
	require.NoError(t, err)
	require.ErrorIs(t, json.Unmarshal(rawJSON, &fabricatedPub), contract4spaceus.ErrHistoryForbidden)
	require.False(t, fabricatedPub.IsVerifiedByCore())
}
