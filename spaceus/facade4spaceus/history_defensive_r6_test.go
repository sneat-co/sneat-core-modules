package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

type historyR6CoordinatorTx struct {
	dal.ReadwriteTransaction
	db dal.DB
}

func (t historyR6CoordinatorTx) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return t.db.RunReadwriteTransaction(ctx, worker, opts...)
}

func TestHistoryR6PrivateDefensiveContractsDoNotConstructAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		require.False(t, validNativeReadTransaction(ctx, historyR6CoordinatorTx{ReadwriteTransaction: tx, db: db}, "group_1"))
		return nil
	}))
	var tx *historyR4ReadFaultTx
	require.True(t, isTypedNilReadTransaction(tx))
	require.False(t, isTypedNilReadTransaction(historyR4ResourceFaultTx{}))
	uid, ok := authenticatedUserIDFromContext(historyR6AbsentCallerContext())
	require.Empty(t, uid)
	require.False(t, ok)
	ctx := facade.NewContextWithUserID(context.Background(), "alice")
	uid, ok = authenticatedUserIDFromContext(ctx)
	require.Equal(t, "alice", uid)
	require.True(t, ok)
	var registration *preparedHistoryRegistration
	require.ErrorContains(t, registration.Apply(context.Background(), nil), "preparing transaction")
	var admission *preparedHistoryAdmission
	require.ErrorContains(t, admission.Apply(context.Background(), nil), "preparing transaction")
	var departure *preparedHistoryDeparture
	require.ErrorContains(t, departure.Apply(context.Background(), nil), "preparing transaction")
	var enrollment *preparedSpaceLegacyLineageEnrollment
	require.Empty(t, enrollment.Snapshot())
	_, err := (&NativeHistoryService{}).readVerifiedActiveAdmissionInSession(context.Background(), nil, "group_1", "0123456789abcdef0123456789abcdef", c.PrivateMembershipProof{})
	require.ErrorIs(t, err, c.ErrPrivateMembershipForbidden)
	for _, cfg := range []NativeHistoryServiceConfig{
		{CursorSecret: []byte("short")},
		{Policies: map[c.HistoryResourceKind]c.HistoryResourcePolicy{c.HistoryResourceKindGeneric: {Kind: c.HistoryResourceKindComment}}},
		{Policies: map[c.HistoryResourceKind]c.HistoryResourcePolicy{c.HistoryResourceKindGeneric: {RequestExpiryTTL: -time.Second}}},
	} {
		service, err := NewNativeHistoryService(cfg)
		require.Error(t, err)
		require.Nil(t, service)
	}
	service, err := NewNativeHistoryService(NativeHistoryServiceConfig{Policies: map[c.HistoryResourceKind]c.HistoryResourcePolicy{c.HistoryResourceKindGeneric: {}}})
	require.NoError(t, err)
	policy, err := service.policyForKind(c.HistoryResourceKindGeneric)
	require.NoError(t, err)
	require.Equal(t, c.HistoryVisibilityShared, policy.DefaultVisibility)
	require.Equal(t, c.DefaultNewMemberHistoryWindow, policy.NewMemberHistoryWindow)
	require.Equal(t, c.DefaultHistoryRequestExpiryTTL, policy.RequestExpiryTTL)
	_, err = service.policyForKind("")
	require.ErrorIs(t, err, facade.ErrBadRequest)
}

func TestHistoryR6AnchorPreparationRejectsUnprovenOriginalOwner(t *testing.T) {
	db := newProtectedMemoryDB(t)
	service, err := NewNativeHistoryService(NativeHistoryServiceConfig{})
	require.NoError(t, err)
	snap := c.SpaceLifecycleAndLineageSnapshot{SpaceID: "group_1", SpaceType: "team", Status: dbmodels.StatusActive, LifecycleEpoch: "0123456789abcdef0123456789abcdef", LineageID: "abcdef0123456789abcdef0123456789", CreatedBy: "alice", CreatedByAccountContinuityID: "0123456789abcdef0123456789abcdef", Version: 1}
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		change func(*c.SpaceLifecycleAndLineageSnapshot)
	}{
		{"no_owner", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.CreatedBy = "" }},
		{"no_incarnation", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.CreatedByAccountContinuityID = "" }},
		{"invalid_type", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.SpaceType = "invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := snap
			tc.change(&bad)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				record, err := service.prepareLineageAnchorIfMissing(ctx, tx, bad, now)
				require.Error(t, err)
				require.Nil(t, record)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	failure := errors.New("r6 anchor read failure")
	key := dbo4spaceus.NewHistoryLineageKey(snap.SpaceID, snap.LineageID)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		record, err := service.prepareLineageAnchorIfMissing(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key.String(), mode: "get_error", err: failure}, snap, now)
		require.ErrorIs(t, err, failure)
		require.Nil(t, record)
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		record, err := service.prepareLineageAnchorIfMissing(ctx, tx, snap, now)
		if err != nil {
			return err
		}
		require.Equal(t, now, record.Data().(*dbo4spaceus.HistoryLineageDbo).CreatedAt)
		return tx.Insert(ctx, record)
	}))
	bad := map[string]any{"v": 0} // Raw corrupt stored bytes, never accepted by the DBO write validator.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, bad))
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		record, err := service.prepareLineageAnchorIfMissing(ctx, tx, snap, now)
		require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
		require.Nil(t, record)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}

// This fixture supplies the absent-caller case of the nil-aware private parser.
// Application requests never use it; no runtime context/global is replaced.
func historyR6AbsentCallerContext() context.Context { return nil }
