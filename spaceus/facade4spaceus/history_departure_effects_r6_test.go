package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6DepartureClosesOpenRequestsAndRollsBackEveryNativeWrite(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6departure")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	for _, uid := range []string{"alice", "charlie"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, old, c.PrivateMembershipSubjectMember, []string{"member"})
		h.registerContribution(uid, c.HistoryResourceKindCheckIn, uid, old, c.HistoryVisibilityShared, "source "+uid, nil)
	}
	adm := h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, uid := range []string{"alice", "charlie"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "req_" + uid, ViewerUID: "bob", ContributorUID: uid, Now: now})
			return err
		}))
	}
	var grant c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		grant, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "req_alice", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryGrantsCollection, grant.Grant.GrantID)
	var stored dbo4spaceus.HistoryGrantDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &stored)))
	stored.ScanKey = ""
	historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &stored))
	req := c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "bob", AdmissionID: adm.AdmissionID, ContactID: "c_bob", DepartedAt: now.Add(time.Hour)}
	failure := errors.New("r6 departure effect failed")
	for _, mode := range []string{"missing_port", "prepare_error", "nil_plan", "negative_remaining", "apply_error"} {
		t.Run(mode, func(t *testing.T) {
			svc := *h.svc
			if mode == "missing_port" {
				svc.sourceParticipant = nil
			} else {
				svc.sourceParticipant = historyR6CleanupPort{HistorySourceParticipant: h.sourceStore, mode: mode, failure: failure}
			}
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := svc.EndHistoryAdmission(ctx, tx, req)
				require.Empty(t, out)
				switch mode {
				case "missing_port":
					require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
				case "prepare_error", "apply_error":
					require.ErrorIs(t, err, failure)
				default:
					require.ErrorIs(t, err, c.ErrHistoryErasureIncomplete)
				}
				if mode != "apply_error" {
					require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				}
				return err
			})
			require.Error(t, err)
		})
	}

	slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, dbo4spaceus.HistoryPairAdmissionSlotID("charlie", "bob", adm.AdmissionID))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.EndHistoryAdmission(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: slotKey.String(), mode: "get_error", err: failure}, req)
		require.ErrorIs(t, err, failure)
		require.Empty(t, out)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// The valid command has both a grant invalidation and an open request slot.
	// Execute every write then abort on that write, checking the persisted source
	// records after each attempt rather than counting mocks alone.
	writes := 0
	abort := errors.New("r6 departure baseline rollback")
	err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*r.Key)}
		_, err := h.svc.EndHistoryAdmission(ctx, fault, req)
		require.NoError(t, err)
		writes = fault.calls
		return abort
	})
	require.ErrorIs(t, err, abort)
	require.Greater(t, writes, 4)
	for at := 1; at <= writes; at++ {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*r.Key), failAt: at, failure: failure}
			_, err := h.svc.EndHistoryAdmission(ctx, fault, req)
			require.True(t, fault.hit)
			return err
		})
		require.ErrorIs(t, err, failure)
		var nativeAdm dbo4spaceus.HistoryAdmissionDbo
		require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID), &nativeAdm)))
		require.Equal(t, c.HistoryAdmissionActive, nativeAdm.Status)
		var open dbo4spaceus.HistoryRequestDbo
		require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "req_charlie"), &open)))
		require.Equal(t, c.HistoryRequestOpen, open.Status)
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.EndHistoryAdmission(ctx, tx, req)
		require.Equal(t, c.HistoryAdmissionEnded, out.Status)
		return err
	}))
	var closed dbo4spaceus.HistoryRequestDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryRequestsCollection, "req_charlie"), &closed)))
	require.Equal(t, c.HistoryRequestClosedDeparture, closed.Status)
	var revoked dbo4spaceus.HistoryGrantDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &revoked)))
	require.Equal(t, c.HistoryGrantRevoked, revoked.Status)
	require.Equal(t, revoked.GrantID, revoked.ScanKey)
	slot := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, dbo4spaceus.HistoryPairAdmissionSlotID("charlie", "bob", adm.AdmissionID))
	exists, err := db.Exists(context.Background(), slot)
	require.NoError(t, err)
	require.False(t, exists)
}
