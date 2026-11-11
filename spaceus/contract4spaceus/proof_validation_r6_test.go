package contract4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6ObservedCallerValidationCannotMint(t *testing.T) {
	require.ErrorContains(t, validateCoreProofCaller(false, ""), "unable to verify caller")
	require.ErrorIs(t, validateCoreProofCaller(true, ""), facade.ErrForbidden)
	require.ErrorIs(t, validateCoreProofCaller(true, "external.facade4spaceus.fn"), facade.ErrForbidden)
	require.NoError(t, validateCoreProofCaller(true, "github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus.fn"))
	// A valid-looking name is only an error-validator input, not authority.
	// The actual external caller still cannot obtain a minter.
	_, err := ClaimCoreProofMinter()
	require.ErrorIs(t, err, facade.ErrForbidden)
}

func TestHistoryR6AbsentMembershipClaimsAreEmpty(t *testing.T) {
	var proof PrivateMembershipProof
	require.Empty(t, proof.Claims())
	require.False(t, proof.IsVerifiedByCore())
}
