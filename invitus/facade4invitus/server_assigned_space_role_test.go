package facade4invitus

import (
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestServerAssignedSpaceRole(t *testing.T) {
	const role = "private_review"
	require.Error(t, RegisterServerAssignedSpaceRole("", role))
	require.Error(t, RegisterServerAssignedSpaceRole(takeoverSpaceID, "owner"))
	require.Error(t, RegisterServerAssignedSpaceRole(takeoverSpaceID, "bad role"))
	require.NoError(t, RegisterServerAssignedSpaceRole(takeoverSpaceID, role))
	require.NoError(t, RegisterServerAssignedSpaceRole(takeoverSpaceID, role))
	require.NoError(t, CheckClientAssignedSpaceRoles("elsewhere", role))
	require.NoError(t, CheckClientAssignedSpaceRoles(takeoverSpaceID, "volunteer"))
	for _, inherited := range []bool{false, true} {
		s := newTakeoverSession(false)
		s.storedInvite = takeoverInvite()
		s.Contacts()[takeoverOwnerContact].Roles = nil
		if inherited {
			s.Contacts()[takeoverOwnerContact].Roles = []string{role}
		} else {
			s.storedInvite.MemberRole = role
		}
		require.ErrorIs(t, runTakeoverClaim(t, s, takeoverSecondAcctUID), facade.ErrForbidden)
		require.Empty(t, s.Contacts()[takeoverOwnerContact].UserID)
	}
}

func TestPreservedServerRoles(t *testing.T) {
	const role = "private_projection"
	require.NoError(t, RegisterServerAssignedSpaceRole("projection", role))
	require.ErrorIs(t, CheckPreservedServerRoles("projection", nil, []string{role}), facade.ErrForbidden)
	require.ErrorIs(t, CheckPreservedServerRoles("projection", []string{role}, nil), facade.ErrForbidden)
	require.NoError(t, CheckPreservedServerRoles("projection", []string{"member", role}, []string{role, "spectator"}))
	require.NoError(t, CheckPreservedServerRoles("elsewhere", nil, []string{role}))
	require.ErrorIs(t, CheckPreservedServerRoles("projection", []string{role}, []string{role, role}), facade.ErrForbidden)
	require.ErrorIs(t, CheckPreservedServerRoles("projection", []string{role, role}, []string{role}), facade.ErrForbidden)
}
