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
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6PublicationBindsActualSourceRowsAndExactOwningTransaction(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6pub")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "real source", nil)
	req := c.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"alice"}, Now: now, Resources: []c.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}}}
	failure := errors.New("r6 publication native source failure")
	for _, name := range []string{"unknown_resource_kind", "missing_source", "missing_membership", "source_error", "source_identity", "bad_recipient", "missing_member", "older_without_grant", "resource_lineage", "tombstoned", "anchor_missing", "anchor_invalid", "broad_private", "broad_scoped"} {
		t.Run(name, func(t *testing.T) {
			svc := *h.svc
			request := req
			request.RecipientUIDs = append([]string(nil), req.RecipientUIDs...)
			want := c.ErrHistoryStaleAuthority
			key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
			var orig dbo4spaceus.HistoryResourceDbo
			require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &orig)))
			anchorKey := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
			var anchor dbo4spaceus.HistoryLineageDbo
			require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(anchorKey, &anchor)))
			switch name {
			case "unknown_resource_kind":
				bad := orig
				bad.Kind = "retired_provider_kind"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.Kind = bad.Kind }}
				request.RecipientUIDs = []string{"bob"}
				want = facade.ErrBadRequest
			case "missing_source":
				svc.sourceParticipant = nil
			case "missing_membership":
				svc.membershipAuthority = nil
				want = c.ErrPrivateMembershipUnavailable
			case "source_error":
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, err: failure}
			case "source_identity":
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.ResourceID = "foreign" }}
			case "bad_recipient":
				request.RecipientUIDs = []string{"bad/recipient"}
				want = facade.ErrBadRequest
			case "missing_member":
				request.RecipientUIDs = []string{"stranger"}
				want = c.ErrHistoryForbidden
			case "older_without_grant":
				request.RecipientUIDs = []string{"bob"}
				want = c.ErrHistoryForbidden
			case "resource_lineage":
				bad := orig
				bad.LineageID = "0123456789abcdef0123456789abcdef"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
				want = c.ErrHistoryNotFound
			case "tombstoned":
				bad := orig
				bad.Status = c.HistoryResourceStatusTombstoned
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
			case "anchor_missing":
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, anchorKey) }))
				want = c.ErrSpaceLineageUnavailable
			case "anchor_invalid":
				bad := anchor
				bad.Version = 0
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(anchorKey, &bad))
				want = c.ErrSpaceLineageUnavailable
			case "broad_private":
				request.AudienceMode = c.HistoryPublicationAudienceBroadSpace
				request.RecipientUIDs = nil
				bad := orig
				bad.Visibility = c.HistoryVisibilityPrivate
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.Visibility = c.HistoryVisibilityPrivate }}
				want = c.ErrHistoryForbidden
			case "broad_scoped":
				request.AudienceMode = c.HistoryPublicationAudienceBroadSpace
				request.RecipientUIDs = nil
				want = c.ErrHistoryForbidden
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				proof, err := svc.AuthorizeHistoryPublication(ctx, tx, request)
				require.ErrorIs(t, err, want)
				require.False(t, proof.IsVerifiedByCore())
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if err := tx.Set(ctx, r.NewRecordWithData(key, &orig)); err != nil {
					return err
				}
				return tx.Set(ctx, r.NewRecordWithData(anchorKey, &anchor))
			}))
		})
	}
	// A real sealed proof remains bound to the original transaction. Revalidation
	// uses current native source metadata, so a stale read cannot publish later.
	var saved c.HistoryPublicationProof
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		saved, err = h.svc.AuthorizeHistoryPublication(ctx, tx, req)
		require.NoError(t, err)
		require.NoError(t, h.svc.VerifyHistoryPublicationInTransaction(ctx, tx, saved, now))
		// Exercise the real public minter's negative transaction/expectation contract
		// using canonical native claims. No private seals or synthetic successful
		// authority are constructed: each altered declaration must fail verification.
		coordinator := historyR6CoordinatorTx{ReadwriteTransaction: tx, db: db}
		claims := saved.Claims()
		claims.OwningTransaction = coordinator
		nonNativeProof, err := coreProofMinter.SealHistoryPublicationProof(claims)
		require.NoError(t, err)
		require.ErrorIs(t, h.svc.VerifyHistoryPublicationInTransaction(ctx, coordinator, nonNativeProof, now), c.ErrHistoryUnauthorized)
		claims = saved.Claims()
		claims.OwningTransaction = tx
		claims.AudienceDigest = dbo4spaceus.HistorySlotDigest("earlier-native-admission-state")
		staleAudienceProof, err := coreProofMinter.SealHistoryPublicationProof(claims)
		require.NoError(t, err)
		require.ErrorIs(t, h.svc.VerifyHistoryPublicationInTransaction(ctx, tx, staleAudienceProof, now), c.ErrHistoryStaleAuthority)

		svc := *h.svc
		svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, err: failure}
		require.ErrorIs(t, svc.VerifyHistoryPublicationInTransaction(ctx, tx, saved, now), c.ErrHistoryStaleAuthority)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		require.ErrorIs(t, h.svc.VerifyHistoryPublicationInTransaction(ctx, tx, saved, now), c.ErrHistoryStaleAuthority)
		return nil
	}))
	require.ErrorIs(t, h.svc.VerifyHistoryPublicationInTransaction(context.Background(), nil, saved, now), c.ErrHistoryUnauthorized)
}

// Error-only corruption at the second native anchor read verifies that the
// publication boundary checks its own row, independent of the lifecycle read.
type historyR6CorruptSecondAnchorTx struct {
	dal.ReadwriteTransaction
	key   string
	reads int
}

func (p *historyR6CorruptSecondAnchorTx) Get(ctx context.Context, rec r.Record) error {
	err := p.ReadwriteTransaction.Get(ctx, rec)
	if err == nil && rec.Key().String() == p.key {
		p.reads++
		if p.reads == 2 {
			rec.Data().(*dbo4spaceus.HistoryLineageDbo).Version = 0
		}
	}
	return err
}
func TestHistoryR6PublicationRevalidatesItsOwnNativeAnchorRead(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6pubanchor")
	now := time.Now().UTC()
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "real source", nil)
	req := c.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"alice"}, Now: now, Resources: []c.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}}}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fault := &historyR6CorruptSecondAnchorTx{ReadwriteTransaction: tx, key: dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID).String()}
		proof, err := h.svc.AuthorizeHistoryPublication(ctx, fault, req)
		require.Equal(t, 2, fault.reads)
		require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
		require.False(t, proof.IsVerifiedByCore())
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	var anchor dbo4spaceus.HistoryLineageDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID), &anchor)))
	require.NoError(t, anchor.Validate())
}
