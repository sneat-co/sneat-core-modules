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
	"github.com/stretchr/testify/require"
)

func TestHistoryR6PreparedAdmissionDepartureReplayAndConflicts(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6plans")
	seedPrivateUser(t, db, "eve")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	request := c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, AdmissionID: "r6_eve", ViewerUID: "eve", ContactID: "c_eve", Roles: []string{"member"}, MembershipGeneration: "me", BindingGeneration: "be", AdmittedAt: now}
	var admission c.HistoryAdmission
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := h.svc.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, request)
		if err != nil {
			return err
		}
		require.ErrorContains(t, plan.Apply(ctx, nil), "preparing transaction")
		require.NoError(t, plan.Apply(ctx, tx))
		require.ErrorContains(t, plan.Apply(ctx, tx), "already applied")
		admission = plan.Admission()
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		replay, err := h.svc.BeginHistoryAdmission(ctx, tx, request)
		require.Equal(t, admission, replay)
		return err
	}))
	for _, tc := range []struct {
		name   string
		change func(*c.BeginHistoryAdmissionRequest)
		want   error
	}{
		{"lineage", func(v *c.BeginHistoryAdmissionRequest) { v.ExpectedLineageID = "0123456789abcdef0123456789abcdef" }, c.ErrSpaceLineageMismatch},
		{"gate", func(v *c.BeginHistoryAdmissionRequest) { v.ExpectedGate = "other.gate" }, c.ErrMismatchedGate},
		{"subject", func(v *c.BeginHistoryAdmissionRequest) { v.SubjectKind = "invalid" }, facade.ErrBadRequest},
		{"contact_conflict", func(v *c.BeginHistoryAdmissionRequest) { v.ContactID = "other_contact" }, c.ErrHistoryConflict},
		{"unended_prior", func(v *c.BeginHistoryAdmissionRequest) { v.AdmissionID = "another_admission" }, c.ErrHistoryInvalidState},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				plan, err := h.svc.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, req)
				require.ErrorIs(t, err, tc.want)
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	end := c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "eve", ContactID: "c_eve", AdmissionID: admission.AdmissionID, DepartedAt: now.Add(time.Hour)}
	for _, tc := range []struct {
		name   string
		change func(*c.EndHistoryAdmissionRequest)
		want   error
	}{
		{"lineage", func(v *c.EndHistoryAdmissionRequest) { v.ExpectedLineageID = "0123456789abcdef0123456789abcdef" }, c.ErrSpaceLineageMismatch},
		{"missing_admission", func(v *c.EndHistoryAdmissionRequest) { v.AdmissionID = "missing" }, c.ErrHistoryInvalidState},
		{"invalid_admission", func(v *c.EndHistoryAdmissionRequest) { v.AdmissionID = "bad/id" }, facade.ErrBadRequest},
		{"wrong_contact", func(v *c.EndHistoryAdmissionRequest) { v.ContactID = "other" }, c.ErrHistoryConflict},
		{"wrong_viewer", func(v *c.EndHistoryAdmissionRequest) { v.ViewerUID = "other" }, c.ErrHistoryForbidden},
	} {
		t.Run("end_"+tc.name, func(t *testing.T) {
			req := end
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				plan, err := h.svc.PrepareEndHistoryAdmissionInTransaction(ctx, tx, req)
				require.ErrorIs(t, err, tc.want)
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	var ended c.HistoryAdmission
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := h.svc.PrepareEndHistoryAdmissionInTransaction(ctx, tx, end)
		if err != nil {
			return err
		}
		require.ErrorContains(t, plan.Apply(ctx, nil), "preparing transaction")
		require.NoError(t, plan.Apply(ctx, tx))
		require.ErrorContains(t, plan.Apply(ctx, tx), "already applied")
		ended = plan.Admission()
		return nil
	}))
	require.Equal(t, c.HistoryAdmissionEnded, ended.Status)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		replay, err := h.svc.EndHistoryAdmission(ctx, tx, end)
		require.Equal(t, ended, replay)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return err
	}))
	end.AdmissionID = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.EndHistoryAdmission(ctx, tx, end)
		require.ErrorIs(t, err, c.ErrHistoryInvalidState)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}

func TestHistoryR6FirstAdmissionAnchorWriteFailureAndPriorPointerReadFailure(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6firstadm")
	seedPrivateUser(t, db, "alice")
	now := time.Now().UTC()
	req := c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice", MembershipGeneration: "ma", BindingGeneration: "ba", AdmittedAt: now}
	failure := errors.New("r6 initial admission write failed")
	abort := errors.New("r6 initial admission baseline rollback")
	writes := 0
	err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		probe := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*dalrecord.Key)}
		_, err := h.svc.BeginHistoryAdmission(ctx, probe, req)
		require.NoError(t, err)
		writes = probe.calls
		return abort
	})
	require.ErrorIs(t, err, abort)
	for at := 1; at <= writes; at++ {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*dalrecord.Key), failAt: at, failure: failure}
			_, err := h.svc.BeginHistoryAdmission(ctx, fault, req)
			require.True(t, fault.hit)
			return err
		})
		require.ErrorIs(t, err, failure)
		for _, key := range []*dalrecord.Key{dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID), dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, "ma"), h.membershipStore.continuityKey(h.spaceID, "alice")} {
			exists, err := db.Exists(context.Background(), key)
			require.NoError(t, err)
			require.False(t, exists)
		}
	}
	// An interrupted older pointer must be read in this transaction; I/O failure
	// cannot be mistaken for an absent or safely ended previous admission.
	ptr := &dbo4spaceus.HistoryActiveAdmissionDbo{LineageID: h.lineageID, ViewerUID: "alice", ViewerAccountContinuityID: "0123456789abcdef0123456789abcdef", AdmissionID: "prior"}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, "alice"), ptr))
	}))
	priorKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, "prior")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := h.svc.PrepareBeginHistoryAdmissionInTransaction(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: priorKey.String(), mode: "get_error", err: failure}, req)
		require.ErrorIs(t, err, failure)
		require.Nil(t, plan)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
