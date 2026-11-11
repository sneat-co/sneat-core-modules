package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestHistoryR4LifecycleMintAndReadFailuresPreserveIncarnation(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4lifecycle")
	authority := NewChildSpaceLifecycleAuthority()
	system := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
	request := c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, ExpectedParentSpaceID: h.parentID, ExpectedLineageID: h.lineageID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: system}
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	mintFailure := errors.New("r4 lifecycle entropy unavailable")
	for _, tc := range []struct {
		name    string
		mint    func() (string, error)
		message string
	}{
		{"entropy", func() (string, error) { return "", mintFailure }, "failed to mint"},
		{"malformed", func() (string, error) { return "not-an-epoch", nil }, "lifecycle epoch"},
		{"unchanged", func() (string, error) { return h.lifecycleEpoch, nil }, "did not rotate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := *authority
			a.newEpoch = tc.mint
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				_, err := a.TransitionChildSpaceStatusInTransaction(ctx, tx, h.reservedSystemUID, now, request)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return err
			})
			require.ErrorContains(t, err, tc.message)
			if tc.name == "entropy" {
				require.ErrorIs(t, err, mintFailure)
			}
			require.NoError(t, db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
				snapshot, err := authority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, h.spaceID)
				if err == nil {
					require.Equal(t, h.lifecycleEpoch, snapshot.LifecycleEpoch)
					require.Equal(t, h.lineageID, snapshot.LineageID)
					require.Equal(t, dbmodels.StatusActive, snapshot.Status)
				}
				return err
			}))
		})
	}
	for _, key := range []string{dbo4spaceus.NewSpaceEntry(h.spaceID).Key.String(), dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID).String()} {
		failure := errors.New("r4 lifecycle native read unavailable")
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := authority.ReadSpaceLifecycleAndLineageInSession(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key, mode: "get_error", err: failure}, h.spaceID)
			if key == dbo4spaceus.NewSpaceEntry(h.spaceID).Key.String() {
				require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
			} else {
				require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
			}
			return nil
		}))
	}
	// These are real caller-facing invocation guards, not fabricated internal
	// authority records. A properly configured authority must also reject them.
	var absent *ChildSpaceLifecycleAuthority
	_, err := absent.ReadSpaceLifecycleAndLineageInSession(context.Background(), nil, h.spaceID)
	require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
	_, err = absent.TransitionChildSpaceStatusInTransaction(context.Background(), nil, "alice", now, request)
	require.ErrorContains(t, err, "not configured")
	_, err = authority.TransitionChildSpaceStatusInTransaction(context.Background(), nil, "alice", now, request)
	require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := authority.TransitionChildSpaceStatusInTransaction(ctx, tx, "", now, request)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		return nil
	}))
	_, err = absent.PrepareSpaceLegacyLineageEnrollmentInTransaction(context.Background(), nil, c.SpaceLegacyLineageEnrollmentRequest{})
	require.ErrorContains(t, err, "not configured")
	_, err = authority.PrepareSpaceLegacyLineageEnrollmentInTransaction(context.Background(), nil, c.SpaceLegacyLineageEnrollmentRequest{})
	require.ErrorContains(t, err, "write transaction is required")
}
