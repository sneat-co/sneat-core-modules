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

func TestHistoryR6PersonalCommandsAndPublicationUseCanonicalOriginalOwner(t *testing.T) {
	db := newProtectedMemoryDB(t)
	seedPrivateUser(t, db, "alice")
	owner := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), owner.Record))
	space := dbo4spaceus.NewSpaceEntryWithDbo("r6_personal_cmd", newValidSpaceDbo([]string{"alice"}))
	space.Data.Type = "personal"
	space.Data.CreatedBy = "alice"
	space.Data.CreatedByAccountContinuityID = owner.Data.AccountContinuityID
	space.Data.LifecycleEpoch = "0123456789abcdef0123456789abcdef"
	space.Data.LineageID = "abcdef0123456789abcdef0123456789"
	owner.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: "owner_contact", Roles: []string{"owner"}})
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	space.Data.CreatedAt = now
	sources := &dalTestHistorySourceParticipant{}
	source := &dalTestHistorySourceDbo{LineageID: space.Data.LineageID, ResourceID: "personal", Kind: c.HistoryResourceKindCheckIn, ContributorUID: "alice", AccountContinuityID: owner.Data.AccountContinuityID, SourceRef: "personal/source", SourceIdentity: "legacy-personal", SourceVersion: "v1", StorageGeneration: "gen_1", CreatedAt: now, Visibility: c.HistoryVisibilityShared, Text: "only original owner", VersionCounter: 1}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, owner.Record); err != nil {
			return err
		}
		if err := tx.Set(ctx, space.Record); err != nil {
			return err
		}
		return tx.Set(ctx, r.NewRecordWithData(sources.sourceKey(space.ID, space.Data.LineageID, source.ResourceID), source))
	}))
	svc, err := NewNativeHistoryService(NativeHistoryServiceConfig{SourceParticipant: sources})
	require.NoError(t, err)

	registration := c.RegisterHistoryResourceRequest{SpaceID: space.ID, ResourceID: source.ResourceID, Kind: source.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: source.SourceRef, SourceVersion: source.SourceVersion, CreatedAt: now}
	failure := errors.New("r6 first personal registration write failed")
	for at := 1; at <= 2; at++ {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: make(map[string]*r.Key), failAt: at, failure: failure}
			out, err := svc.RegisterHistoryResource(ctx, fault, registration)
			require.True(t, fault.hit)
			require.Empty(t, out)
			return err
		})
		require.ErrorIs(t, err, failure)
		exists, err := db.Exists(context.Background(), dbo4spaceus.NewHistoryLineageKey(space.ID, space.Data.LineageID))
		require.NoError(t, err)
		require.False(t, exists)
	}
	var res c.HistoryResource
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		res, err = svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: space.ID, ResourceID: source.ResourceID, Kind: source.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: source.SourceRef, SourceVersion: source.SourceVersion, CreatedAt: now})
		return err
	}))
	read := c.ReadHistoryRequest{SpaceID: space.ID, ViewerUID: "alice", ResourceID: res.ResourceID, Mode: c.HistoryReadModePersonalOwner, Now: now}
	pub := c.AuthorizeHistoryPublicationRequest{SpaceID: space.ID, ExpectedLineageID: space.Data.LineageID, ExpectedLifecycleEpoch: space.Data.LifecycleEpoch, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"alice"}, Now: now, Resources: []c.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}}}
	abort := errors.New("r6 personal command baseline rollback")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := svc.ReadHistory(ctx, tx, read)
		require.NoError(t, err)
		require.Len(t, out.Items, 1)
		proof, err := svc.AuthorizeHistoryPublication(ctx, tx, pub)
		require.NoError(t, err)
		require.True(t, proof.IsVerifiedByCore())
		return nil
	}))
	for _, op := range []string{"visibility", "delete"} {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if op == "visibility" {
				out, err := svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: space.ID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate})
				require.NoError(t, err)
				require.Equal(t, c.HistoryVisibilityPrivate, out.Visibility)
			} else {
				out, err := svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: space.ID, ResourceID: res.ResourceID, ActorUID: "alice"})
				require.NoError(t, err)
				require.True(t, out.CleanupComplete)
			}
			return abort
		})
		require.ErrorIs(t, err, abort)
	}

	// Ungated personal migration has the same native original-owner requirement.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		req := registration
		req.Migration = &c.HistoryMigrationProvenance{SourceIdentity: source.SourceIdentity}
		plan, err := svc.PrepareRegisterHistoryResourceInTransaction(ctx, tx, req)
		require.NoError(t, err)
		require.False(t, plan.Quarantined())
		require.Equal(t, res, plan.Resource())
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// A successful current account load does not establish original ownership.
	// An ordinary active second account cannot use personal mode, mutate, or publish.
	seedPrivateUser(t, db, "bob")
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		badRead := read
		badRead.ViewerUID = "bob"
		out, err := svc.ReadHistory(ctx, tx, badRead)
		require.ErrorIs(t, err, c.ErrHistoryNotFound)
		require.Empty(t, out)

		badRead.ResourceID = ""
		out, err = svc.ReadHistory(ctx, tx, badRead)
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.Empty(t, out)
		badReg := registration
		badReg.ActorUID = "bob"
		badReg.ContributorUID = "bob"
		_, err = svc.RegisterHistoryResource(ctx, tx, badReg)
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		badReg.Migration = &c.HistoryMigrationProvenance{SourceIdentity: source.SourceIdentity}
		_, err = svc.RegisterHistoryResource(ctx, tx, badReg)
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		_, err = svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: space.ID, ResourceID: res.ResourceID, ActorUID: "bob", TargetVisibility: c.HistoryVisibilityPrivate})
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		_, err = svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: space.ID, ResourceID: res.ResourceID, ActorUID: "bob"})
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		badPub := pub
		badPub.RecipientUIDs = []string{"bob"}
		proof, err := svc.AuthorizeHistoryPublication(ctx, tx, badPub)
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.False(t, proof.IsVerifiedByCore())
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	// A contributor mismatch inside an otherwise valid personal lineage is also
	// refused; account/Space identity alone never launders a foreign source.
	key := dbo4spaceus.NewHistorySubcollectionItemKey(space.ID, space.Data.LineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var native dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &native)))
	native.ContributorUID = "bob"
	historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &native))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		svcCopy := *svc
		svcCopy.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: sources, change: func(v *c.HistorySourceSnapshot) { v.OriginalContributorUID = "bob" }}
		proof, err := svcCopy.AuthorizeHistoryPublication(ctx, tx, pub)
		require.ErrorIs(t, err, c.ErrHistoryForbidden)
		require.False(t, proof.IsVerifiedByCore())
		return nil
	}))
}
