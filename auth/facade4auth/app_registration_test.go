package facade4auth

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/appuser"
)

func TestRecordUserAppRegistrationTxIsAtomicAndIdempotentPerApp(t *testing.T) {
	db := protectedRegistrationDB(t)
	ctx := context.Background()
	createdEvents := make([]UserAppRegistration, 0, 3)
	for i, appID := range []string{"sneat", "sneat", "datatug"} {
		var created bool
		var event UserAppRegistration
		err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			created, event, err = RecordUserAppRegistrationTx(ctx, tx, "firebase-user-1", appID, time.Date(2026, 10, 7, 10, i, 0, 0, time.UTC))
			return err
		})
		if err != nil {
			t.Fatalf("registration %d: %v", i, err)
		}
		if created {
			createdEvents = append(createdEvents, event)
		}
	}
	if len(createdEvents) != 2 || createdEvents[0].AppID != "sneat" || createdEvents[1].AppID != "datatug" || createdEvents[0].EventID == createdEvents[1].EventID {
		t.Fatalf("created events = %+v", createdEvents)
	}
	for _, event := range createdEvents {
		outbox := record.NewRecordWithData(RegistrationOutboxKey(event.EventID), &UserAppRegistration{})
		if err := db.Get(ctx, outbox); err != nil {
			t.Fatalf("outbox for %s missing: %v", event.AppID, err)
		}
		stored := outbox.Data().(*UserAppRegistration)
		if stored.UserID != "firebase-user-1" || stored.AppID != event.AppID || stored.EventID != event.EventID {
			t.Errorf("stored registration = %+v", stored)
		}
	}
}

func TestRecordUserAppRegistrationRejectsUnknownAppWithoutWrites(t *testing.T) {
	db := protectedRegistrationDB(t)
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := RecordUserAppRegistrationTx(ctx, tx, "user-1", "free-form", time.Now())
		return err
	})
	if err == nil {
		t.Fatal("unknown app ID was accepted")
	}
	markerID, _ := RegistrationMarkerID("user-1", "sneat")
	marker := record.NewRecord(RegistrationMarkerKey(markerID))
	if err := db.Get(context.Background(), marker); !record.IsNotFound(err) {
		t.Fatalf("unknown app created or obscured a marker: %v", err)
	}
}

func TestCreateUserRecordsForAppCommitsUserAndPerAppEventsTogether(t *testing.T) {
	ctx, db, _ := personalResolverFixture(t)
	userID := ctx.User().GetUserID()
	request := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: "person@example.test"},
		Email:       "person@example.test", EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "datatug", RemoteAddr: "127.0.0.1"},
	}
	if _, err := CreateUserRecordsForApp(ctx, request, false, "sneat"); err != nil {
		t.Fatalf("first app registration: %v", err)
	}
	user, err := dal4userus.GetUserByID(ctx, db, userID)
	if err != nil || user.ID != userID {
		t.Fatalf("user record not committed with registration: user=%+v err=%v", user.ID, err)
	}
	for _, appID := range []string{"sneat", "datatug"} {
		if _, err := CreateUserRecordsForApp(ctx, request, false, appID); err != nil {
			t.Fatalf("registration for %s: %v", appID, err)
		}
	}
	for _, appID := range []string{"sneat", "datatug"} {
		id, err := RegistrationMarkerID(userID, appID)
		if err != nil {
			t.Fatal(err)
		}
		marker := record.NewRecordWithData(RegistrationMarkerKey(id), &userAppRegistrationMarker{})
		if err := db.Get(ctx, marker); err != nil {
			t.Errorf("marker for %s missing after idempotent registration: %v", appID, err)
		}
		outbox := record.NewRecordWithData(RegistrationOutboxKey(id), &UserAppRegistration{})
		if err := db.Get(ctx, outbox); err != nil {
			t.Errorf("outbox for %s missing after idempotent registration: %v", appID, err)
		}
	}
}

func TestConcurrentRegistrationRequestsCreateOnePerAppOutboxEvent(t *testing.T) {
	db := protectedRegistrationDB(t)
	const workers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	createdCount := 0
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			created := false
			err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var err error
				created, _, err = RecordUserAppRegistrationTx(ctx, tx, "contended-user", "sneat", time.Now())
				return err
			})
			if err != nil {
				errs <- err
				return
			}
			if created {
				mu.Lock()
				createdCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent registration: %v", err)
	}
	if createdCount != 1 {
		t.Fatalf("created %d logical events under contention, want exactly one", createdCount)
	}
}

func protectedRegistrationDB(t *testing.T) dal.DB {
	t.Helper()
	db, e := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if e != nil {
		t.Fatal(e)
	}
	return db
}
