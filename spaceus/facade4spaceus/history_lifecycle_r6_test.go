package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

// Persist raw JSON only for negative persisted-corruption fixtures. Production
// validators remain in place, and every caller must refuse these records.
func historyR6StoreCorruptRecord(t *testing.T, db dal.DB, record r.Record) {
	t.Helper()
	wire, err := json.Marshal(record.Data())
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(wire, &data))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r.NewRecordWithData(record.Key(), &data))
	}))
}

func TestHistoryR6ChildTransitionRefusesCurrentRecordAndPrincipalDrift(t *testing.T) {
	for _, name := range []string{"no_parent", "parent_mismatch", "lineage_mismatch", "bad_child", "bad_status", "bad_parent", "archived_parent", "principal_actor", "principal_gate", "no_child_owner", "stale_generation", "invalid_request", "zero_clock", "fallback_clock", "update_failure"} {
		t.Run(name, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6child")
			child := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), child.Record))
			parent := dbo4spaceus.NewSpaceEntry(h.parentID)
			require.NoError(t, db.Get(context.Background(), parent.Record))
			a := *NewChildSpaceLifecycleAuthority()
			sys := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
			req := c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: sys}
			want := error(nil)
			now := time.Now().UTC()
			failure := errors.New("r6 lifecycle write failed")
			switch name {
			case "no_parent":
				child.Data.ParentSpaceID = ""
				want = c.ErrChildSpaceLifecycleUnavailable
			case "parent_mismatch":
				req.ExpectedParentSpaceID = "other_parent"
				want = c.ErrMismatchedParent
			case "lineage_mismatch":
				req.ExpectedLineageID = "0123456789abcdef0123456789abcdef"
				want = c.ErrSpaceLineageMismatch
			case "bad_child":
				child.Data.Version = 0
				want = c.ErrChildSpaceLifecycleUnavailable
			case "bad_status":
				child.Data.Status = dbmodels.StatusDeleted
				want = c.ErrChildSpaceLifecycleUnavailable
			case "bad_parent":
				parent.Data.Version = 0
				want = facade.ErrForbidden
			case "archived_parent":
				parent.Data.Status = dbmodels.StatusArchived
				want = facade.ErrForbidden
			case "principal_actor":
				sys.ExpectedUserID = "other"
				want = facade.ErrForbidden
			case "principal_gate":
				sys.Gate = "other"
				want = facade.ErrForbidden
			case "no_child_owner":
				child.Data.UserIDs = nil
				want = facade.ErrForbidden
			case "stale_generation":
				sys.ExpectedBindingGeneration = "rotated"
				want = c.ErrGenerationProofLost
			case "invalid_request":
				req.TargetStatus = dbmodels.StatusDeleted
				want = facade.ErrBadRequest
			case "zero_clock":
				now = time.Time{}
				a.now = func() time.Time { return time.Date(2026, 11, 11, 13, 0, 0, 0, time.UTC) }
			case "fallback_clock":
				now = time.Time{}
				a.now = nil
			case "update_failure":
				want = failure
			}
			if name == "no_parent" || name == "bad_child" || name == "bad_status" || name == "no_child_owner" {
				historyR6StoreCorruptRecord(t, db, child.Record)
			}
			if name == "bad_parent" || name == "archived_parent" {
				historyR6StoreCorruptRecord(t, db, parent.Record)
			}
			before := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), before.Record))
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				use := tx
				if name == "update_failure" {
					use = &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*r.Key), failAt: 1, failure: failure}
				}
				out, err := a.TransitionChildSpaceStatusInTransaction(ctx, use, h.reservedSystemUID, now, req)
				if want != nil {
					require.Empty(t, out)
					if name == "invalid_request" {
						require.ErrorContains(t, err, "unsupported child space lifecycle target status")
					} else {
						require.ErrorIs(t, err, want)
					}
					if name != "update_failure" {
						require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
					}
				} else {
					require.NoError(t, err)
					require.Equal(t, h.lineageID, out.LineageID)
					require.NotEqual(t, h.lifecycleEpoch, out.LifecycleEpoch)
					require.False(t, out.UpdatedAt.IsZero())
				}
				return err
			})
			if want != nil {
				require.Error(t, err)
				after := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), after.Record))
				require.Equal(t, *before.Data, *after.Data)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestHistoryR6LifecycleAnchorCorruptionAndInvocationGuards(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6anchors")
	a := NewChildSpaceLifecycleAuthority()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", time.Now().UTC(), c.PrivateMembershipSubjectMember, []string{"member"})
	key := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
	var original dbo4spaceus.HistoryLineageDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &original)))
	for _, name := range []string{"invalid", "other_lineage", "owner_incarnation"} {
		t.Run(name, func(t *testing.T) {
			bad := original
			switch name {
			case "invalid":
				bad.Version = 0
			case "other_lineage":
				bad.LineageID = "0123456789abcdef0123456789abcdef"
			case "owner_incarnation":
				bad.OriginOwnerAccountContinuityID = "0123456789abcdef0123456789abcdef"
			}
			historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := a.ReadSpaceLifecycleAndLineageInSession(ctx, tx, h.spaceID)
				require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	var absent *ChildSpaceLifecycleAuthority
	_, err := absent.TransitionChildSpaceStatus(nil, c.ChildSpaceStatusTransitionRequest{})
	require.ErrorContains(t, err, "not configured")
	_, err = a.TransitionChildSpaceStatus(nil, c.ChildSpaceStatusTransitionRequest{})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), h.reservedSystemUID)
	_, err = a.TransitionChildSpaceStatus(ctx, c.ChildSpaceStatusTransitionRequest{})
	require.Error(t, err)
}

func TestHistoryR6LifecycleSnapshotDefensiveShapeAndVersionOverflow(t *testing.T) {
	absent := dbo4spaceus.NewSpaceEntry("missing")
	absent.Record.SetError(dal.NewErrNotFoundByKey(absent.Key, nil))
	out, err := spaceLifecycleAndLineageSnapshotFromSpace(absent)
	require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
	require.Empty(t, out)
	valid := dbo4spaceus.NewSpaceEntryWithDbo("group_1", newValidSpaceDbo([]string{"alice"}))
	valid.Data.LifecycleEpoch = "0123456789abcdef0123456789abcdef"
	valid.Data.LineageID = "abcdef0123456789abcdef0123456789"
	invalid := valid
	invalid.ID = "bad/id"
	out, err = spaceLifecycleAndLineageSnapshotFromSpace(invalid)
	require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
	require.Empty(t, out)
	valid.Data.LineageID = ""
	out, err = spaceLifecycleAndLineageSnapshotFromSpace(valid)
	require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
	require.Empty(t, out)
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6overflow")
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.Version = int(^uint(0) >> 1)
	require.NoError(t, child.Data.Validate())
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	sys := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := NewChildSpaceLifecycleAuthority().TransitionChildSpaceStatusInTransaction(ctx, tx, h.reservedSystemUID, time.Now(), c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: sys})
		require.ErrorContains(t, err, "invalid before lifecycle transition")
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}

func TestHistoryR6ChildAndParentNativeReadFailuresPrecedeAnyTransitionWrite(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6childread")
	failure := errors.New("r6 lifecycle native record unavailable")
	for _, key := range []*r.Key{dbo4spaceus.NewSpaceEntry(h.spaceID).Key, dbo4spaceus.NewSpaceEntry(h.parentID).Key} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			out, err := NewChildSpaceLifecycleAuthority().TransitionChildSpaceStatusInTransaction(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key.String(), mode: "get_error", err: failure}, h.reservedSystemUID, time.Now().UTC(), c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived})
			require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
			require.Empty(t, out)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
}
