package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6ConstructorSecretErrorsAndCopying(t *testing.T) {
	failure := errors.New("r6 secret unavailable")
	service, err := newNativeHistoryServiceWithSecretReader(NativeHistoryServiceConfig{}, func([]byte) (int, error) { return 0, failure })
	require.Nil(t, service)
	require.ErrorIs(t, err, failure)
	secret := []byte("0123456789abcdef0123456789abcdef")
	called := false
	service, err = newNativeHistoryServiceWithSecretReader(NativeHistoryServiceConfig{CursorSecret: secret}, func([]byte) (int, error) { called = true; return 0, failure })
	require.NoError(t, err)
	require.False(t, called)
	secret[0] = 'X'
	require.Equal(t, byte('0'), service.cursorSecret[0])
	// The original real minting call remains the only capability source.
	require.True(t, checkedCoreProofMinter(coreProofMinter, nil) == coreProofMinter)
	require.PanicsWithValue(t, "facade4spaceus failed to claim CoreProofMinter: "+failure.Error(), func() { checkedCoreProofMinter(c.CoreProofMinter{}, failure) })
}

func TestHistoryR6CursorEncoderFailureReturnsNoPartialPublicPayload(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6encode")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, id := range []string{"first", "second"} {
		h.registerContribution(id, c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "real source bytes", nil)
	}
	failure := errors.New("r6 cursor encoding unavailable")
	svc := *h.svc
	calls := 0
	svc.cursorJSONEncoder = func(any) ([]byte, error) { calls++; return nil, failure }
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", PageSize: 1, Now: now})
		require.ErrorIs(t, err, failure)
		require.Empty(t, out)
		require.Equal(t, 1, calls)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	positive, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", PageSize: 1, Now: now})
	require.NoError(t, err)
	require.Len(t, positive.Items, 1)
	require.NotEmpty(t, positive.NextCursor)
}
