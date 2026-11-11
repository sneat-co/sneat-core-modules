// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpaceRolePolicyRegistry(t *testing.T) {
	resetPoliciesForTest()
	t.Cleanup(resetPoliciesForTest)

	const gate = "cm.test_gate"
	const reservedSpace = coretypes.SpaceID("reservedcompany")

	reservedSpaces := []coretypes.SpaceID{reservedSpace}
	reservedRoles := []string{"mentor", "cm-system"}
	roleOnlyRoles := []string{"mentor"}

	policy := SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    reservedSpaces,
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "committed",
		ReservedRoles:       reservedRoles,
		RoleOnlyInviteRoles: roleOnlyRoles,
	}

	assert.False(t, IsReservedSpaceID(reservedSpace))
	_, found := GetSpaceRolePolicy(gate)
	assert.False(t, found)

	require.NoError(t, RegisterSpaceRolePolicy(policy))

	// Mutating the original input slices after registration must not affect stored policy (defensive copy)
	reservedRoles[0] = "mutated-role"
	reservedSpaces[0] = coretypes.SpaceID("mutatedspace")
	roleOnlyRoles[0] = "mutated-role-only"

	got, found := GetSpaceRolePolicy(gate)
	require.True(t, found)
	assert.Equal(t, "mentor", got.ReservedRoles[0])
	assert.Equal(t, reservedSpace, got.ReservedSpaceIDs[0])
	assert.Equal(t, "mentor", got.RoleOnlyInviteRoles[0])

	// Mutating the returned output slice must not affect stored policy
	got.ReservedRoles[0] = "another-mutation"
	gotAgain, found := GetSpaceRolePolicy(gate)
	require.True(t, found)
	assert.Equal(t, "mentor", gotAgain.ReservedRoles[0])

	assert.True(t, IsReservedSpaceID(reservedSpace))
	assert.False(t, IsReservedSpaceID(coretypes.SpaceID("other_space")))

	gotBySpace, found := GetPolicyForReservedSpace(reservedSpace)
	require.True(t, found)
	assert.Equal(t, "committed", gotBySpace.RequiredMarker)

	assert.True(t, IsReservedRoleForGate(gate, "mentor"))
	assert.True(t, IsReservedRoleForGate(gate, "cm-system"))
	assert.False(t, IsReservedRoleForGate(gate, "member"))
	assert.False(t, IsReservedRoleForGate("other.gate", "mentor"))

	assert.True(t, IsRoleOnlyInviteRoleForGate(gate, "mentor"))
	assert.False(t, IsRoleOnlyInviteRoleForGate(gate, "cm-system"))
	assert.False(t, IsRoleOnlyInviteRoleForGate("other.gate", "mentor"))

	// Idempotent identical re-registration succeeds
	require.NoError(t, RegisterSpaceRolePolicy(SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{reservedSpace},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "committed",
		ReservedRoles:       []string{"mentor", "cm-system"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}))

	// Conflicting re-registration is rejected
	errConflict := RegisterSpaceRolePolicy(SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{reservedSpace},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "different-marker",
		ReservedRoles:       []string{"mentor", "cm-system"},
		RoleOnlyInviteRoles: []string{"mentor"},
	})
	require.Error(t, errConflict)
	assert.ErrorIs(t, errConflict, ErrPolicyConflict)

	// Attempting to register same space ID under different gate is rejected
	errSpaceConflict := RegisterSpaceRolePolicy(SpaceRolePolicy{
		Gate:              "another.gate",
		ReservedSpaceIDs:  []coretypes.SpaceID{reservedSpace},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"mentor"},
	})
	require.Error(t, errSpaceConflict)
	assert.ErrorIs(t, errSpaceConflict, ErrPolicyConflict)
}

func TestOwnerPauseReceipt(t *testing.T) {
	now := time.Now().UTC()
	receipt := OwnerPauseReceipt{
		OwnerUserID: "owner1",
		SpaceEpoch:  "epoch_12345",
		SignedAt:    now,
		Reason:      "maintenance",
	}
	assert.Equal(t, "owner1", receipt.OwnerUserID)
	assert.Equal(t, "epoch_12345", receipt.SpaceEpoch)
	assert.Equal(t, now, receipt.SignedAt)
	assert.Equal(t, "maintenance", receipt.Reason)
	require.NoError(t, receipt.Validate())

	var nilReceipt *OwnerPauseReceipt
	require.Error(t, nilReceipt.Validate())

	badReceipt := receipt
	badReceipt.OwnerUserID = ""
	require.Error(t, badReceipt.Validate())

	badReceipt = receipt
	badReceipt.SpaceEpoch = ""
	require.Error(t, badReceipt.Validate())

	badReceipt = receipt
	badReceipt.SignedAt = time.Time{}
	require.Error(t, badReceipt.Validate())

	badReceipt = receipt
	badReceipt.Reason = ""
	require.Error(t, badReceipt.Validate())
}

func TestRegisterSpaceRolePolicy_ValidationAndQueryBranches(t *testing.T) {
	resetPoliciesForTest()
	t.Cleanup(resetPoliciesForTest)

	validPolicy := func() SpaceRolePolicy {
		return SpaceRolePolicy{
			Gate:                "cm.branch_gate",
			ReservedSpaceIDs:    []coretypes.SpaceID{coretypes.SpaceID("branchspace")},
			RequiredSpaceType:   coretypes.SpaceTypeCompany,
			RequiredMarker:      "committed",
			ReservedRoles:       []string{"mentor", "cm-system"},
			RoleOnlyInviteRoles: []string{"mentor"},
		}
	}

	t.Run("empty gate", func(t *testing.T) {
		p := validPolicy()
		p.Gate = ""
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("invalid space type", func(t *testing.T) {
		p := validPolicy()
		p.RequiredSpaceType = coretypes.SpaceTypeFamily
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("empty marker", func(t *testing.T) {
		p := validPolicy()
		p.RequiredMarker = ""
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("empty reserved space IDs", func(t *testing.T) {
		p := validPolicy()
		p.ReservedSpaceIDs = nil
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("invalid reserved space ID", func(t *testing.T) {
		p := validPolicy()
		p.ReservedSpaceIDs = []coretypes.SpaceID{coretypes.SpaceID("INVALID/SPACE/ID")}
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("empty reserved roles", func(t *testing.T) {
		p := validPolicy()
		p.ReservedRoles = nil
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("role-only invite role not declared in reserved roles", func(t *testing.T) {
		p := validPolicy()
		p.RoleOnlyInviteRoles = []string{"not-declared"}
		err := RegisterSpaceRolePolicy(p)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("samePolicy diff slices conflict", func(t *testing.T) {
		resetPoliciesForTest()
		base := validPolicy()
		require.NoError(t, RegisterSpaceRolePolicy(base))

		// Different ReservedSpaceIDs
		diffSpaces := base
		diffSpaces.ReservedSpaceIDs = []coretypes.SpaceID{coretypes.SpaceID("other_space_1")}
		assert.ErrorIs(t, RegisterSpaceRolePolicy(diffSpaces), ErrPolicyConflict)

		// Different ReservedRoles
		diffRoles := base
		diffRoles.ReservedRoles = []string{"mentor"}
		assert.ErrorIs(t, RegisterSpaceRolePolicy(diffRoles), ErrPolicyConflict)

		// Different RoleOnlyInviteRoles
		diffRoleOnly := base
		diffRoleOnly.RoleOnlyInviteRoles = []string{"cm-system"}
		assert.ErrorIs(t, RegisterSpaceRolePolicy(diffRoleOnly), ErrPolicyConflict)
	})

	t.Run("query helpers empty and missing branches", func(t *testing.T) {
		resetPoliciesForTest()
		base := validPolicy()
		require.NoError(t, RegisterSpaceRolePolicy(base))

		// GetSpaceRolePolicy
		_, ok := GetSpaceRolePolicy("")
		assert.False(t, ok)

		// IsReservedSpaceID
		assert.False(t, IsReservedSpaceID(""))

		// GetPolicyForReservedSpace
		_, ok = GetPolicyForReservedSpace("")
		assert.False(t, ok)
		_, ok = GetPolicyForReservedSpace(coretypes.SpaceID("unknown_space"))
		assert.False(t, ok)

		// Orphan space ID mapping without registered policy
		policiesMu.Lock()
		reservedSpaceIDs[coretypes.SpaceID("orphan")] = "orphan_gate"
		policiesMu.Unlock()
		_, ok = GetPolicyForReservedSpace(coretypes.SpaceID("orphan"))
		assert.False(t, ok)
		policiesMu.Lock()
		delete(reservedSpaceIDs, coretypes.SpaceID("orphan"))
		policiesMu.Unlock()

		// IsReservedRoleForGate
		assert.False(t, IsReservedRoleForGate("", "mentor"))
		assert.False(t, IsReservedRoleForGate(base.Gate, ""))

		// IsRoleOnlyInviteRoleForGate
		assert.False(t, IsRoleOnlyInviteRoleForGate("", "mentor"))
		assert.False(t, IsRoleOnlyInviteRoleForGate(base.Gate, ""))
	})
}
