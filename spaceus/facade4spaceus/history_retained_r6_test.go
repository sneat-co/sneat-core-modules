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
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6RetainedLineageUsesOriginalContributorNotCurrentMembership(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6retained")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	adm := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("retained", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityPrivate, "original private payload", nil)
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.LineageID = "0123456789abcdef0123456789abcdef"
	// Simulate native Space recreation without retaining an admission as proof.
	// The preserved old native resource and old anchor are the only continuity.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, child.Record); err != nil {
			return err
		}
		return tx.Delete(ctx, dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryAdmissionsCollection, adm.AdmissionID))
	}))
	req := c.ReadHistoryRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ViewerUID: "alice", ResourceID: res.ResourceID, Now: now}
	out, err := h.testReadHistory(context.Background(), db, req)
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	require.Equal(t, map[string]any{"text": "original private payload"}, out.Items[0].SourcePayload)
	require.Equal(t, h.lineageID, out.LineageID)
	failure := errors.New("r6 retained query failed")
	reads := 0
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		probe := &historyR4ReadFaultTx{ReadwriteTransaction: tx}
		out, err := h.svc.ReadHistory(ctx, probe, req)
		require.NoError(t, err)
		require.Len(t, out.Items, 1)
		reads = probe.calls
		return nil
	}))
	for at := 1; at <= reads; at++ {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
			out, err := h.svc.ReadHistory(ctx, fault, req)
			require.True(t, fault.hit)
			require.Error(t, err)
			require.Empty(t, out)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}

	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ok, err := h.svc.hasHistoricalLineageContinuityInSession(ctx, tx, h.spaceID, h.lineageID, "alice", "bad")
		require.NoError(t, err)
		require.False(t, ok)
		ok, err = h.svc.hasHistoricalLineageContinuityInSession(ctx, tx, h.spaceID, h.lineageID, "stranger", user.Data.AccountContinuityID)
		require.NoError(t, err)
		require.False(t, ok)
		for at := 1; at <= 2; at++ {
			fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
			ok, err = h.svc.hasHistoricalLineageContinuityInSession(ctx, fault, h.spaceID, h.lineageID, "alice", user.Data.AccountContinuityID)
			require.True(t, fault.hit)
			require.ErrorIs(t, err, failure)
			require.False(t, ok)
		}
		return nil
	}))
	// Native storage faults and mismatched anchors cannot leak a partial item.
	anchorKey := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
	var anchor dbo4spaceus.HistoryLineageDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(anchorKey, &anchor)))
	for _, name := range []string{"missing_anchor", "invalid_anchor", "anchor_read_error", "source_missing", "source_failed"} {
		t.Run(name, func(t *testing.T) {
			svc := *h.svc
			want := c.ErrHistoryNotFound
			if name == "missing_anchor" {
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, anchorKey) }))
			}
			if name == "invalid_anchor" {
				bad := anchor
				bad.Version = 0
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(anchorKey, &bad))
				want = c.ErrSpaceLineageUnavailable
			}
			if name == "source_missing" {
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, err: r.ErrRecordNotFound}
			}
			if name == "source_failed" {
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, err: failure}
				want = c.ErrHistoryStaleAuthority
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				use := tx
				if name == "anchor_read_error" {
					use = historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: anchorKey.String(), mode: "get_error", err: failure}
					want = failure
				}
				result, err := svc.ReadHistory(ctx, use, req)
				require.ErrorIs(t, err, want)
				require.Empty(t, result)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, r.NewRecordWithData(anchorKey, &anchor))
			}))
		})
	}
}

func TestHistoryR6RetainedPersonalModeAndUnknownAccountNeverLeakGroupHistory(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6retdeny")
	now := time.Now().UTC()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	seedPrivateUser(t, db, "stranger")
	res := h.registerContribution("retained", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "private retention boundary", nil)
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.LineageID = "0123456789abcdef0123456789abcdef"
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	for _, mode := range []c.HistoryReadMode{c.HistoryReadModeGroup, c.HistoryReadModePersonalOwner} {
		for _, direct := range []bool{false, true} {
			req := c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "stranger", ExpectedLineageID: h.lineageID, Mode: mode}
			if direct {
				req.ResourceID = res.ResourceID
			}
			out, err := h.testReadHistory(context.Background(), db, req)
			if direct {
				require.ErrorIs(t, err, c.ErrHistoryNotFound)
			} else {
				require.ErrorIs(t, err, c.ErrHistoryForbidden)
			}
			require.Empty(t, out)
		}
	}
	anchorKey := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, anchorKey) }))
	req := c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", ExpectedLineageID: h.lineageID}
	out, err := h.testReadHistory(context.Background(), db, req)
	require.ErrorIs(t, err, c.ErrSpaceLineageMismatch)
	require.Empty(t, out)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, child.Key) }))
	out, err = h.testReadHistory(context.Background(), db, req)
	require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
	require.Empty(t, out)
}

// A broken adapter can suppress Get's not-found error but leave the actual
// native record marked missing. Guards must still deny; this is a negative
// adapter-contract test, not a claim that Firestore behaves this way.
type historyR6SuppressedNotFoundTx struct{ dal.ReadwriteTransaction }

func (p historyR6SuppressedNotFoundTx) Get(ctx context.Context, rec r.Record) error {
	err := p.ReadwriteTransaction.Get(ctx, rec)
	if r.IsNotFound(err) {
		return nil
	}
	return err
}
func TestHistoryR6MissingNativeRecordFlagCannotBecomeAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6exists")
	now := time.Now().UTC()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		bad := historyR6SuppressedNotFoundTx{tx}
		out, err := h.lifecycleAuth.ReadSpaceLifecycleAndLineageInSession(ctx, bad, "missing_space")
		require.ErrorIs(t, err, c.ErrChildSpaceLifecycleUnavailable)
		require.Empty(t, out)
		page, err := h.svc.ReadHistory(ctx, bad, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: "missing"})
		require.ErrorIs(t, err, c.ErrHistoryNotFound)
		require.Empty(t, page)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}
