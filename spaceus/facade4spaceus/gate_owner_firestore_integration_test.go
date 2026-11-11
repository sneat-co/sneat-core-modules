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
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGateOwnerFirestoreEmulatorRoundtrip(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	db := dalgo2firestore.NewDatabase("(default)", client)

	prevContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(&mockContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(prevContributor) })

	actorID := "emulator_actor_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	user := dbo4userus.NewUserEntry(actorID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Emulator", LastName: "User"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.app", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, user.Record)
	}))

	parentID := coretypes.SpaceID("emulator_parent_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10])
	parentGate := "commitius.emulator_parent"
	seedSpace(t, db, string(parentID), "Emulator Parent", coretypes.SpaceTypeCompany, "", []string{actorID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	parentSpace.Data.Modules = []string{"contactus", "taskus"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(parentGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	userCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), actorID)
	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: actorID,
		OperationIDValue:   "op-emulator-child-1",
		SystemCreator:      true,
	}
	ctxWithOwner := facade.NewContextWithUserID(WithGateOwner(userCtx, gateOwner), actorID)

	childReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Emulator Child Space",
		RequestID: "child-req-emulator-1",
	}

	res, err := CreateChildSpace(ctxWithOwner, childReq)
	require.NoError(t, err)
	require.NotEmpty(t, res.Space.ID)

	// Verify child space in Firestore emulator
	childSpace := dbo4spaceus.NewSpaceEntry(res.Space.ID)
	require.NoError(t, db.Get(ctx, childSpace.Record))
	assert.Equal(t, string(parentID), childSpace.Data.ParentSpaceID)
	assert.Subset(t, childSpace.Data.Modules, []string{"contactus", "taskus"})

	// Verify receipt in Firestore emulator
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(res.Space.ID), &receipt)))
	assert.Equal(t, string(parentID), receipt.ParentSpaceID)
	assert.Equal(t, actorID, receipt.CreatorUserID)
	replay, err := CreateChildSpace(ctxWithOwner, childReq)
	require.NoError(t, err)
	assert.Equal(t, res.Space.ID, replay.Space.ID)
}

type firestoreAttemptCounterDB struct {
	dal.DB
	onAttempt func(context.Context, int) error
	onResult  func(int, error)
}

func (f *firestoreAttemptCounterDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	attempt := 0
	return f.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		attempt++
		if f.onAttempt != nil {
			if err := f.onAttempt(txCtx, attempt); err != nil {
				return err
			}
		}
		err := worker(txCtx, tx)
		if f.onResult != nil {
			f.onResult(attempt, err)
		}
		return err
	}, opts...)
}

func TestGateOwnerFirestoreEmulatorConflictRetryRevocation(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	rawDB := dalgo2firestore.NewDatabase("(default)", client)

	prevContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(&mockContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(prevContributor) })

	actorID := "emulator_retry_actor_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	user := dbo4userus.NewUserEntry(actorID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Emulator", LastName: "User"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.app", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, rawDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, user.Record)
	}))

	parentID := coretypes.SpaceID("retry_parent_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10])
	parentGate := "commitius.emulator_retry_parent"
	seedSpace(t, rawDB, string(parentID), "Emulator Parent Retry", coretypes.SpaceTypeCompany, "", []string{actorID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, rawDB.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	parentSpace.Data.Modules = []string{"contactus", "taskus"}
	require.NoError(t, rawDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(parentGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: actorID,
		OperationIDValue:   "op-emulator-child-retry",
		SystemCreator:      true,
	}

	childReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Emulator Child Space Conflict Retry",
		RequestID: "child-req-emulator-retry-1",
	}
	childSpaceID := idempotentSpaceID(actorID, childReq.RequestID)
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
	// A real competing transaction holds a read lock on the missing child.
	// The first owning attempt must finish its worker, then its native commit
	// must hit backend contention. The wrapper never manufactures an abort.
	go func() {
		blockerDone <- client.RunTransaction(blockerCtx, func(txCtx context.Context, tx *firestore.Transaction) error {
			_, err := tx.Get(client.Collection(dbo4spaceus.SpacesCollection).Doc(string(childSpaceID)))
			if status.Code(err) != codes.NotFound {
				return fmt.Errorf("blocker expected missing child: %v", err)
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
	case err := <-blockerDone:
		blockerJoined = true
		t.Fatalf("blocker failed before acquiring child read: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	attempts := 0
	revocations := 0
	firstWorkerCompleted := false
	countedDB := &firestoreAttemptCounterDB{
		DB: rawDB,
		onResult: func(attempt int, err error) {
			if attempt == 1 {
				firstWorkerCompleted = err == nil
			}
		},
		onAttempt: func(_ context.Context, attempt int) error {
			attempts = attempt
			t.Logf("native write transaction callback attempt %d", attempt)
			if attempt == 2 {
				close(releaseBlocker)
				select {
				case err := <-blockerDone:
					blockerJoined = true
					if err != nil {
						return fmt.Errorf("release native competing transaction: %w", err)
					}
				case <-ctx.Done():
					return ctx.Err()
				}
				// The SDK has rolled back the first owning attempt. Commit the
				// revocation before its retry rereads parent authority.
				revocationCtx, revCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer revCancel()
				_, err := client.Collection(dbo4spaceus.SpacesCollection).Doc(string(parentID)).Update(revocationCtx, []firestore.Update{
					{Path: "userIDs", Value: []string{"other_user_only"}},
				})
				if err != nil {
					return fmt.Errorf("commit intervening parent revocation: %w", err)
				}
				revocations++
				t.Logf("parent membership revocation committed during attempt %d", attempt)
			}
			return nil
		},
	}

	userCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, countedDB), actorID)
	ctxWithOwner := facade.NewContextWithUserID(WithGateOwner(userCtx, gateOwner), actorID)

	_, err = CreateChildSpace(ctxWithOwner, childReq)
	currentParent := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, rawDB.Get(ctx, currentParent.Record))
	require.Equal(t, 1, revocations, "the authority change must commit between native owning attempts")
	require.Equal(t, []string{"other_user_only"}, currentParent.Data.UserIDs)
	assert.True(t, firstWorkerCompleted, "the first worker must succeed; only its native commit may cause the retry")
	require.Error(t, err, "CreateChildSpace must fail on retry when parent membership was revoked")
	assert.Contains(t, err.Error(), "creator does not belong to intended parent space")
	assert.GreaterOrEqual(t, attempts, 2, "Firestore emulator must have retried transaction callback at least once")

	// Verify no child space committed
	childSpace := dbo4spaceus.NewSpaceEntry(childSpaceID)
	err = rawDB.Get(ctx, childSpace.Record)
	assert.True(t, dalrecord.IsNotFound(err), "no child space should be committed after rolled-back attempt")

	// Verify no receipt committed
	var receipt SystemChildReceipt
	err = rawDB.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(childSpaceID), &receipt))
	assert.True(t, dalrecord.IsNotFound(err), "no receipt should be committed after rolled-back attempt")
	contacts, err := client.Collection(dbo4spaceus.SpacesCollection).Doc(string(childSpaceID)).Collection("ext").Doc("contactus").Collection("contacts").Documents(ctx).GetAll()
	require.NoError(t, err)
	assert.Empty(t, contacts, "no creator contact should be committed after rolled-back attempt")
	linkedChildren, err := client.Collection(dbo4spaceus.SpacesCollection).Where("parentSpaceID", "==", string(parentID)).Documents(ctx).GetAll()
	require.NoError(t, err)
	assert.Empty(t, linkedChildren, "no child link should survive the aborted creation")
}
