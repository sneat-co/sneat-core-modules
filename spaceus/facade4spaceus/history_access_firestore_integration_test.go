//go:build integration

package facade4spaceus

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	dalrecord "github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func openLocalDemoFirestoreEmulator(t *testing.T) (*firestore.Client, dal.DB, context.Context) {
	t.Helper()
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)

	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	rawDB := dalgo2firestore.NewDatabase("(default)", client)
	protectedDB, err := facade.ProtectSneatDB(rawDB)
	require.NoError(t, err)
	return client, protectedDB, ctx
}

func TestNativeHistoryFirestoreEmulatorRoundtrip(t *testing.T) {
	_, db, ctx := openLocalDemoFirestoreEmulator(t)
	suffix := "fsrt_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	h := newHistoryTestHarness(t, db, suffix)

	tEarly := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tEarly,
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mgen_b1", "bgen_b1", tEarly,
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// Seed older shared, older private, exact -604800s boundary, recent shared, comment, and summary.
	h.registerContribution("fs_old_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Firestore old shared", nil)
	h.registerContribution("fs_old_priv", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "Firestore old private", nil)
	h.registerContribution("fs_exact_7d", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Firestore exact 7d", nil)
	h.registerContribution("fs_recent_shared", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Firestore recent shared", nil)
	h.registerContribution("fs_recent_private", contract4spaceus.HistoryResourceKindCheckIn, "alice", time.Date(2026, 11, 14, 10, 30, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityPrivate, "recent private must never become a notice", nil)
	h.registerContribution("fs_alice_comment", contract4spaceus.HistoryResourceKindComment, "alice",
		time.Date(2026, 11, 14, 11, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Firestore comment", nil)
	h.registerContribution("fs_bob_summary", contract4spaceus.HistoryResourceKindSummary, "bob",
		time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Firestore summary",
		map[string]string{"alice": "Alice FS goal", "bob": "Bob FS goal"})

	tNewcomer := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("newcomer", "c_new", "mgen_n1", "bgen_n1", tNewcomer,
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	// 1. Exact 7-day window + metadata-only summary excluding private count.
	initialPage, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Now: tNewcomer.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, initialPage.Items, 4) // fs_exact_7d, fs_recent_shared, fs_alice_comment, fs_bob_summary
	require.Len(t, initialPage.EarlierSummaries, 1)
	require.Equal(t, 1, initialPage.EarlierSummaries[0].TotalShared) // fs_old_priv excluded!

	_, err = h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "fs_old_shared", Now: tNewcomer.Add(time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// 2. Request -> exact 30d expiry with no sweep -> re-request -> grant -> revoke while both active.
	var req1, req2 contract4spaceus.HistoryRequest
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		req1, rErr = h.svc.RequestHistoryAccess(txCtx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "fs_req_1", ViewerUID: "newcomer", ContributorUID: "alice", Now: tNewcomer,
		})
		return rErr
	}))
	atExpiry := req1.ExpiresAt
	expiredPending, err := h.testReadHistoryRequests(ctx, db, contract4spaceus.ReadHistoryRequestsQuery{
		SpaceID: h.spaceID, ActorUID: "alice", Role: contract4spaceus.HistoryRequestRoleContributor, Now: atExpiry,
	})
	require.NoError(t, err)
	require.Empty(t, expiredPending.Requests)

	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		req2, rErr = h.svc.RequestHistoryAccess(txCtx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "fs_req_2", ViewerUID: "newcomer", ContributorUID: "alice", Now: atExpiry,
		})
		return rErr
	}))
	var grantRes contract4spaceus.ResolveHistoryRequestResult
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		grantRes, rErr = h.svc.ResolveHistoryRequest(txCtx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: req2.RequestID, ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: atExpiry.Add(time.Minute),
		})
		return rErr
	}))
	grantedRead, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "fs_old_shared", Now: atExpiry.Add(2 * time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, grantedRead.Items, 1)

	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := h.svc.RevokeHistoryGrant(txCtx, tx, contract4spaceus.RevokeHistoryGrantRequest{
			SpaceID: h.spaceID, GrantID: grantRes.Grant.GrantID, ActorUID: "alice", Now: atExpiry.Add(3 * time.Minute),
		})
		return rErr
	}))
	_, err = h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: "fs_old_shared", Now: atExpiry.Add(4 * time.Minute),
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryNotFound)

	// 3. Owner delete + contributor erasure + cleanup guard on real Firestore emulator.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		delRes, dErr := h.svc.DeleteHistoryResource(txCtx, tx, contract4spaceus.DeleteHistoryResourceRequest{
			SpaceID: h.spaceID, ResourceID: "fs_recent_shared", ActorUID: "alice", Now: atExpiry.Add(5 * time.Minute),
		})
		require.NoError(t, dErr)
		require.True(t, delRes.CleanupComplete)
		return nil
	}))
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		eraseRes, eErr := h.svc.EraseHistoryContributor(txCtx, tx, contract4spaceus.EraseHistoryContributorRequest{
			SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: atExpiry.Add(6 * time.Minute),
		})
		require.NoError(t, eErr)
		require.True(t, eraseRes.Complete)
		return nil
	}))

	afterErase, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{
		SpaceID: h.spaceID, ViewerUID: "newcomer", Now: atExpiry.Add(7 * time.Minute),
	})
	require.NoError(t, err)
	// The exact boundary survives as a content-free notice. Owner deletion
	// is permanent; neither it nor a private item becomes an erasure notice.
	require.Len(t, afterErase.Items, 2)
	require.Equal(t, []string{"fs_exact_7d", "fs_bob_summary"}, []string{afterErase.Items[0].ResourceID, afterErase.Items[1].ResourceID})
	notice := afterErase.Items[0]
	require.True(t, notice.ErasedPlaceholder)
	require.Equal(t, contract4spaceus.ErasedContributorPlaceholderText, notice.PlaceholderText)
	require.Nil(t, notice.SourcePayload)
	require.Empty(t, notice.ContributorUID)
	require.Empty(t, notice.ContributorContactID)
	require.Empty(t, notice.SourceRef)
	require.Empty(t, notice.SourceVersion)
	require.False(t, afterErase.Items[1].ErasedPlaceholder)
	require.Equal(t, map[string]string{"bob": "Bob FS goal"}, afterErase.Items[1].SourcePayload.(map[string]any)["summaryLines"])
	require.Empty(t, afterErase.EarlierSummaries)
	for _, id := range []string{"fs_recent_shared", "fs_old_priv", "fs_recent_private", "fs_alice_comment", "fs_old_shared"} {
		_, denyErr := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "newcomer", ResourceID: id, Now: atExpiry.Add(7 * time.Minute)})
		require.ErrorIs(t, denyErr, contract4spaceus.ErrHistoryNotFound, id)
	}
	bobAfter, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob"})
	require.NoError(t, err)
	require.Len(t, bobAfter.Items, 3)
	require.Equal(t, []string{"fs_old_shared", "fs_exact_7d", "fs_bob_summary"}, []string{bobAfter.Items[0].ResourceID, bobAfter.Items[1].ResourceID, bobAfter.Items[2].ResourceID})
	for _, item := range bobAfter.Items[:2] {
		require.True(t, item.ErasedPlaceholder)
		require.Nil(t, item.SourcePayload)
		require.Empty(t, item.ContributorUID)
		require.Empty(t, item.SourceRef)
	}
	for _, id := range []string{"fs_recent_shared", "fs_old_priv", "fs_recent_private", "fs_alice_comment"} {
		_, denyErr := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: id})
		require.ErrorIs(t, denyErr, contract4spaceus.ErrHistoryNotFound, id)
	}
	var deleted dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, "fs_recent_shared"), &deleted)))
	require.NotNil(t, deleted.Tombstone)
	require.Equal(t, contract4spaceus.HistoryTombstoneDeleted, deleted.Tombstone.Kind)
	require.Empty(t, deleted.ContributorUID)
	require.Empty(t, deleted.SourceRef)
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "fs_recent_shared", Kind: contract4spaceus.HistoryResourceKindCheckIn, ActorUID: "alice", ContributorUID: "alice", SourceRef: "src/fs_recent_shared", SourceVersion: "v1", CreatedAt: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)})
		return err
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryConflict)
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.AuthorizeHistoryPublication(ctx, tx, contract4spaceus.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: contract4spaceus.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"bob"}, Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: "fs_recent_shared", ExpectedSourceRef: "src/fs_recent_shared", ExpectedSourceVersion: "v1", ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: 1}}})
		return err
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)

	// Child Space archive -> restore rotates LifecycleEpoch and preserves LineageID on Firestore emulator.
	sysCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), h.reservedSystemUID)
	sysPrincipal := &contract4spaceus.VerifySystemPrincipalParams{
		SpaceID:                      h.parentID,
		Gate:                         h.gate,
		ExpectedUserID:               h.reservedSystemUID,
		ContactID:                    h.systemContactID,
		RequiredRole:                 "nh-system",
		ExpectedMembershipGeneration: "mgen-boot-1",
		ExpectedBindingGeneration:    "bgen-boot-1",
	}
	archivedSnap, err := h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: sysPrincipal,
	})
	require.NoError(t, err)
	require.Equal(t, h.lineageID, archivedSnap.LineageID)
	restoredSnap, err := h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, contract4spaceus.ChildSpaceStatusTransitionRequest{
		SpaceID: h.spaceID, TargetStatus: dbmodels.StatusActive, SystemPrincipal: sysPrincipal,
	})
	require.NoError(t, err)
	require.Equal(t, h.lineageID, restoredSnap.LineageID)
	require.NotEqual(t, archivedSnap.LifecycleEpoch, restoredSnap.LifecycleEpoch)

	// SpaceDataCleanupParticipant refuses blind Space deletion while historyLineages exist.
	participant := SpaceDataCleanupParticipant()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		cleanup, cErr := participant.PrepareSpaceDataCleanup(txCtx, tx, contract4spaceus.SpaceDataCleanupRequest{
			SpaceID: h.spaceID, ModuleID: const4spaceus.ExtensionID,
		})
		require.NoError(t, cErr)
		require.False(t, cleanup.IsEmpty())
		return nil
	}))
}

func TestNativeHistoryFirestoreEmulatorConflictRetryRevocation(t *testing.T) {
	client, protectedDB, ctx := openLocalDemoFirestoreEmulator(t)
	suffix := "fsretry_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	h := newHistoryTestHarness(t, protectedDB, suffix)

	tEarly := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "mgen_a1", "bgen_a1", tEarly,
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("alice_old_ci", contract4spaceus.HistoryResourceKindCheckIn, "alice",
		time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), contract4spaceus.HistoryVisibilityShared, "Alice older shared", nil)

	tNewcomer := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("newcomer", "c_new", "mgen_n1", "bgen_n1", tNewcomer,
		contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})

	var req contract4spaceus.HistoryRequest
	require.NoError(t, protectedDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		req, rErr = h.svc.RequestHistoryAccess(txCtx, tx, contract4spaceus.RequestHistoryAccessRequest{
			SpaceID: h.spaceID, RequestID: "retry_req_1", ViewerUID: "newcomer", ContributorUID: "alice", Now: tNewcomer,
		})
		return rErr
	}))
	var grantRes contract4spaceus.ResolveHistoryRequestResult
	require.NoError(t, protectedDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var rErr error
		grantRes, rErr = h.svc.ResolveHistoryRequest(txCtx, tx, contract4spaceus.ResolveHistoryRequestInput{
			SpaceID: h.spaceID, RequestID: req.RequestID, ActorUID: "alice", Action: contract4spaceus.HistoryRequestActionGrant, Now: tNewcomer.Add(time.Minute),
		})
		return rErr
	}))

	const targetCopyID = "derived_retry_pub_1"
	derivedDocRef := client.Collection(dbo4spaceus.SpacesCollection).
		Doc(string(h.spaceID)).
		Collection("ext").
		Doc(const4spaceus.ExtensionID).
		Collection(testDerivedCol).
		Doc(targetCopyID)

	blockerReady, releaseBlocker := make(chan struct{}), make(chan struct{})
	blockerDone := make(chan error, 1)
	blockerCtx, blockerCancel := context.WithCancel(ctx)
	blockerJoined := false
	defer func() {
		blockerCancel()
		if !blockerJoined {
			select {
			case <-blockerDone:
			case <-time.After(5 * time.Second):
				t.Error("native competing transaction did not stop after cancellation")
			}
		}
	}()

	// A real competing Firestore transaction holds a native read lock on the
	// missing derived publication document so Attempt 1's native Commit hits
	// real backend contention and retries without any fake abort.
	go func() {
		blockerDone <- client.RunTransaction(blockerCtx, func(txCtx context.Context, tx *firestore.Transaction) error {
			_, gErr := tx.Get(derivedDocRef)
			if status.Code(gErr) != codes.NotFound {
				return fmt.Errorf("blocker expected missing derived doc: %v", gErr)
			}
			close(blockerReady)
			select {
			case <-releaseBlocker:
				return nil
			case <-txCtx.Done():
				return txCtx.Err()
			}
		}, firestore.MaxAttempts(1))
	}()
	select {
	case <-blockerReady:
	case bErr := <-blockerDone:
		blockerJoined = true
		t.Fatalf("blocker failed before acquiring read lock: %v", bErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	attempts := 0
	revocations := 0
	firstWorkerCompleted := false
	countedDB := &firestoreAttemptCounterDB{
		DB: protectedDB,
		onResult: func(attempt int, wErr error) {
			if attempt == 1 {
				firstWorkerCompleted = wErr == nil
			}
		},
		onAttempt: func(_ context.Context, attempt int) error {
			attempts = attempt
			if attempt == 2 {
				close(releaseBlocker)
				select {
				case bErr := <-blockerDone:
					blockerJoined = true
					if bErr != nil {
						return fmt.Errorf("release competing transaction: %w", bErr)
					}
				case <-ctx.Done():
					return ctx.Err()
				}
				// Commit real contributor grant revocation between native retry attempts
				// while BOTH Alice and Newcomer remain active members!
				revCtx, revCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer revCancel()
				if rErr := protectedDB.RunReadwriteTransaction(revCtx, func(rTxCtx context.Context, rTx dal.ReadwriteTransaction) error {
					_, err := h.svc.RevokeHistoryGrant(rTxCtx, rTx, contract4spaceus.RevokeHistoryGrantRequest{
						SpaceID: h.spaceID, GrantID: grantRes.Grant.GrantID, ActorUID: "alice", Now: tNewcomer.Add(2 * time.Minute),
					})
					return err
				}); rErr != nil {
					return fmt.Errorf("commit intervening grant revocation: %w", rErr)
				}
				revocations++
			}
			return nil
		},
	}

	derivedKey := h.sourceStore.derivedKey(h.spaceID, targetCopyID)
	pubErr := countedDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var existing dalTestDerivedCopyDbo
		if gErr := tx.Get(txCtx, dalrecord.NewRecordWithData(derivedKey, &existing)); gErr != nil && !dalrecord.IsNotFound(gErr) {
			return gErr
		}
		proof, pErr := h.svc.AuthorizeHistoryPublication(txCtx, tx, contract4spaceus.AuthorizeHistoryPublicationRequest{
			SpaceID:                h.spaceID,
			ExpectedLineageID:      h.lineageID,
			ExpectedLifecycleEpoch: h.lifecycleEpoch,
			AudienceMode:           contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
			RecipientUIDs:          []string{"alice", "newcomer"},
			Resources:              []contract4spaceus.HistoryPublicationResourceExpectation{{ResourceID: "alice_old_ci", ExpectedSourceRef: "src/alice_old_ci", ExpectedSourceVersion: "v1", ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: 1}},
			Now:                    tNewcomer.Add(3 * time.Minute),
		})
		if pErr != nil {
			return pErr
		}
		if err := h.svc.VerifyHistoryPublicationInTransaction(txCtx, tx, proof, tNewcomer.Add(3*time.Minute)); err != nil {
			return err
		}
		return tx.Insert(txCtx, dalrecord.NewRecordWithData(derivedKey, &dalTestDerivedCopyDbo{
			CopyID: targetCopyID, LineageID: h.lineageID, ResourceID: "alice_old_ci",
			ContributorUID: "alice", RecipientUID: "newcomer", Text: "Published projection",
		}))
	})

	require.Equal(t, 1, revocations, "grant revocation must commit between native owning attempts")
	assert.True(t, firstWorkerCompleted, "attempt 1 must succeed in-worker and roll back only on native Firestore commit contention")
	assert.GreaterOrEqual(t, attempts, 2, "Firestore SDK must retry the conflicted transaction")
	require.ErrorIs(t, pubErr, contract4spaceus.ErrHistoryForbidden, "retry must re-read revoked grant in the fresh transaction and deny publication")

	var persistedCopy dalTestDerivedCopyDbo
	checkErr := protectedDB.Get(ctx, dalrecord.NewRecordWithData(derivedKey, &persistedCopy))
	assert.True(t, dalrecord.IsNotFound(checkErr), "no derived publication copy may survive rolled-back attempt 1 or denied attempt 2")
}

// pauseMembershipProof pauses only after the canonical native membership read,
// letting another transaction revoke it and create genuinely newer source data.
type pauseMembershipProof struct {
	contract4spaceus.PrivateMembershipProofAuthority
	uid    string
	read   chan struct{}
	resume chan struct{}
}

func (p *pauseMembershipProof) VerifyPrivateMembershipInSession(ctx context.Context, tx dal.ReadTransaction, r contract4spaceus.PrivateMembershipProofRequest) (contract4spaceus.PrivateMembershipProof, error) {
	proof, err := p.PrivateMembershipProofAuthority.VerifyPrivateMembershipInSession(ctx, tx, r)
	if err == nil && r.ActorUID == p.uid {
		close(p.read)
		select {
		case <-p.resume:
		case <-ctx.Done():
			return contract4spaceus.PrivateMembershipProof{}, ctx.Err()
		}
	}
	return proof, err
}
func TestNativeHistoryFirestoreSnapshotAcrossRevocation(t *testing.T) {
	_, db, baseCtx := openLocalDemoFirestoreEmulator(t)
	ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()
	h := newHistoryTestHarness(t, db, "fssnap_"+strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_a", "ma", "ba", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_b", "mb", "bb", now, contract4spaceus.PrivateMembershipSubjectMember, []string{"member"})
	h.registerContribution("before", contract4spaceus.HistoryResourceKindCheckIn, "alice", now, contract4spaceus.HistoryVisibilityShared, "before revoke", nil)
	paused := &pauseMembershipProof{PrivateMembershipProofAuthority: h.membershipAuth, uid: "bob", read: make(chan struct{}), resume: make(chan struct{})}
	h.svc.membershipAuthority = paused
	type result struct {
		page contract4spaceus.ReadHistoryResult
		err  error
	}
	done := make(chan result, 1)
	go func() {
		page, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob"})
		done <- result{page, err}
	}()
	select {
	case <-paused.read:
	case <-ctx.Done():
		t.Fatal("membership read did not reach snapshot barrier")
	}
	// These commits happen after Bob's proof read, before the history query.
	h.departMemberAtomically("bob", "c_b", now.Add(time.Hour))
	h.registerContribution("after", contract4spaceus.HistoryResourceKindCheckIn, "alice", now.Add(2*time.Hour), contract4spaceus.HistoryVisibilityShared, "after revoke", nil)
	close(paused.resume)
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Len(t, got.page.Items, 1)
		require.Equal(t, "before", got.page.Items[0].ResourceID)
	case <-ctx.Done():
		t.Fatal("snapshot history read did not complete")
	}
	h.svc.membershipAuthority = h.membershipAuth
	_, err := h.testReadHistory(ctx, db, contract4spaceus.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob"})
	require.Error(t, err)
}

func TestNativeHistoryFirestoreErasureAccountIncarnations(t *testing.T) {
	_, db, _ := openLocalDemoFirestoreEmulator(t)
	exerciseHistoryErasureIncarnations(t, db, "fsinc_"+strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
}
