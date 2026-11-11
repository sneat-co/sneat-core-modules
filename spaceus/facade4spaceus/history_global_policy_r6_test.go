package facade4spaceus

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

const historyR6ReservedUIDChild = "SNEAT_T08_R6_RESERVED_UID_CHILD"

func TestHistoryR6ProcessReservedUIDGuard(t *testing.T) {
	if os.Getenv(historyR6ReservedUIDChild) != "1" {
		before := accountguard.CurrentPolicy()
		executable, err := os.Executable()
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestHistoryR6ProcessReservedUIDGuard$", "-test.count=1", "-test.timeout=15s")
		cmd.Env = append(os.Environ(), historyR6ReservedUIDChild+"=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "isolated global-policy child failed: %s", output)
		require.NoError(t, ctx.Err())
		require.True(t, before == accountguard.CurrentPolicy(), "parent process policy must remain byte-for-byte the same instance")
		return
	}
	// The real policy is installed once in this owned process. No parent/global
	// swapping, reset, fake getter or synthetic policy implementation is used.
	require.Nil(t, accountguard.CurrentPolicy())
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6globaluid")
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", time.Now().UTC(), c.PrivateMembershipSubjectMember, []string{"member"})
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	request := c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "alice", RequireLineage: true}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := h.membershipAuth.VerifyPrivateMembershipInSession(ctx, tx, request)
		require.NoError(t, err)
		require.True(t, proof.IsVerifiedByCore())
		return nil
	}))
	policy, err := sneatauth.NewReservedExternalUIDPolicy([]string{"alice"})
	require.NoError(t, err)
	require.NoError(t, accountguard.InstallPolicy(policy))
	require.True(t, policy == accountguard.CurrentPolicy())
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := h.membershipAuth.VerifyPrivateMembershipInSession(ctx, tx, request)
		require.ErrorIs(t, err, c.ErrPrivateMembershipMerged)
		require.False(t, proof.IsVerifiedByCore())
		_, err = h.svc.readActiveUserInSession(ctx, tx, "alice")
		require.ErrorIs(t, err, c.ErrPrivateMembershipMerged)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	after := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), after.Record))
	require.Equal(t, *user.Data, *after.Data)
}
