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
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR5LegacyEnrollmentMintBindingAndAtomicRecovery(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5legacy")
	owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
	require.NoError(t, db.Get(context.Background(), owner.Record))
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
	child.Data.LifecycleEpoch, child.Data.LineageID = "", ""
	require.NoError(t, child.Data.Validate())
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	a := *NewChildSpaceLifecycleAuthority()
	const epoch, lineage = "0123456789abcdef0123456789abcdef", "abcdef0123456789abcdef0123456789"
	a.newEpoch = func() (string, error) { return epoch, nil }
	a.newLineage = func() (string, error) { return lineage, nil }
	a.now = func() time.Time { return child.Data.CreatedAt.Add(time.Hour) }
	request := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ExpectedParentSpaceID: h.parentID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID,
		SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
	anchorKey := dbo4spaceus.NewHistoryLineageKey(h.spaceID, lineage)
	assertUnchanged := func(t *testing.T) {
		t.Helper()
		after := dbo4spaceus.NewSpaceEntry(h.spaceID)
		require.NoError(t, db.Get(context.Background(), after.Record))
		require.Equal(t, *child.Data, *after.Data)
		exists, err := db.Exists(context.Background(), anchorKey)
		require.NoError(t, err)
		require.False(t, exists)
	}
	failure := errors.New("r5 legacy per-call failure")
	for _, tc := range []struct {
		name   string
		change func(*ChildSpaceLifecycleAuthority)
	}{
		{"epoch_error", func(v *ChildSpaceLifecycleAuthority) { v.newEpoch = func() (string, error) { return "", failure } }},
		{"epoch_malformed", func(v *ChildSpaceLifecycleAuthority) { v.newEpoch = func() (string, error) { return "bad", nil } }},
		{"lineage_error", func(v *ChildSpaceLifecycleAuthority) { v.newLineage = func() (string, error) { return "", failure } }},
		{"lineage_malformed", func(v *ChildSpaceLifecycleAuthority) { v.newLineage = func() (string, error) { return "bad", nil } }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := a
			tc.change(&bad)
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				plan, err := bad.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, request)
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return err
			})
			require.Error(t, err)
			if tc.name == "epoch_error" || tc.name == "lineage_error" {
				require.ErrorIs(t, err, failure)
			}
			assertUnchanged(t)
		})
	}
	// Every real read in this valid legacy preparation must fail closed without
	// metadata writes. The first attempt proves the same request is valid.
	readCount := 0
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		reads := &historyR4ReadFaultTx{ReadwriteTransaction: tx}
		plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, reads, request)
		require.NoError(t, err)
		require.Equal(t, lineage, plan.Snapshot().LineageID)
		readCount = reads.calls
		return nil
	}))
	for at := 1; at <= readCount; at++ {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			reads := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
			plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, reads, request)
			require.True(t, reads.hit)
			require.Error(t, err)
			require.Nil(t, plan)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
		assertUnchanged(t)
	}
	for at := 1; at <= 2; at++ {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*dalrecord.Key), failAt: at, failure: failure}
			plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, fault, request)
			if err != nil {
				return err
			}
			err = plan.Apply(ctx, fault)
			require.True(t, fault.hit)
			return err
		})
		require.ErrorIs(t, err, failure)
		assertUnchanged(t)
	}
	// Only the transaction that prepared the genuine plan can apply it. Invalid
	// handle checks do not consume the plan; a valid application then commits.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, request)
		if err != nil {
			return err
		}
		require.ErrorContains(t, plan.Apply(ctx, nil), "invalid")
		require.ErrorContains(t, plan.Apply(ctx, &historyR4ReadFaultTx{ReadwriteTransaction: tx}), "transaction that prepared")
		require.NoError(t, plan.Apply(ctx, tx))
		require.ErrorContains(t, plan.Apply(ctx, tx), "already been applied")
		return nil
	}))
	current := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), current.Record))
	require.Equal(t, epoch, current.Data.LifecycleEpoch)
	require.Equal(t, lineage, current.Data.LineageID)
	require.Equal(t, child.Data.Version+1, current.Data.Version)
	require.Equal(t, child.Data.UserIDs, current.Data.UserIDs)
	var anchor dbo4spaceus.HistoryLineageDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(anchorKey, &anchor)))
	require.NoError(t, anchor.Validate())
	require.Equal(t, owner.Data.AccountContinuityID, anchor.OriginOwnerAccountContinuityID)
	version := current.Data.Version
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, request)
		if err != nil {
			return err
		}
		require.Equal(t, version, plan.Snapshot().Version)
		require.NoError(t, plan.Apply(ctx, tx))
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
