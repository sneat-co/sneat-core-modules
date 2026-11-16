package facade4auth

import (
	"context"
	"errors"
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

type markerReadFailTx struct {
	dal.ReadwriteTransaction
	err error
}

func (tx markerReadFailTx) Get(context.Context, record.Record) error { return tx.err }

func TestRegistrationAppsMatchesClosedCatalog(t *testing.T) {
	apps := RegistrationApps()
	if len(apps) == 0 {
		t.Fatal("empty registration catalog")
	}
	for _, app := range apps {
		found, ok := LookupRegistrationApp(app.ID)
		if !ok || found != app {
			t.Errorf("catalog app %q not resolvable: %+v %v", app.ID, found, ok)
		}
	}
}

func TestRecordUserAppRegistrationRequiresTransactionAndUser(t *testing.T) {
	db := protectedRegistrationDB(t)
	ctx := context.Background()
	if created, event, err := RecordUserAppRegistrationTx(ctx, nil, "user-1", "sneat", time.Now()); err == nil || created || event != (UserAppRegistration{}) {
		t.Fatalf("nil transaction accepted: %v %+v %v", created, event, err)
	}
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		created, event, err := RecordUserAppRegistrationTx(ctx, tx, "  ", "sneat", time.Now())
		if err == nil || created || event != (UserAppRegistration{}) {
			t.Errorf("blank user accepted: %v %+v %v", created, event, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	markerID, _ := RegistrationMarkerID("  ", "sneat")
	if markerID != "" {
		t.Fatal("marker ID derived for blank user")
	}
}

func TestRecordUserAppRegistrationDefaultsZeroTimeToNowUTC(t *testing.T) {
	db := protectedRegistrationDB(t)
	before := time.Now().UTC()
	var event UserAppRegistration
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var created bool
		var err error
		created, event, err = RecordUserAppRegistrationTx(ctx, tx, "zero-time-user", "sneat", time.Time{})
		if err == nil && !created {
			t.Error("registration not created")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if event.CreatedAt.Before(before) || event.CreatedAt.After(time.Now().UTC()) || event.CreatedAt.Location() != time.UTC {
		t.Fatalf("zero time not replaced by current UTC time: %v", event.CreatedAt)
	}
}

func TestRecordUserAppRegistrationReportsMarkerReadFailureWithoutWrites(t *testing.T) {
	db := protectedRegistrationDB(t)
	readErr := errors.New("marker read exploded")
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		created, event, err := RecordUserAppRegistrationTx(ctx, markerReadFailTx{ReadwriteTransaction: tx, err: readErr}, "user-1", "sneat", time.Now())
		if !errors.Is(err, readErr) || created || event != (UserAppRegistration{}) {
			t.Errorf("read failure not surfaced: %v %+v %v", created, event, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := RegistrationMarkerID("user-1", "sneat")
	if err = db.Get(context.Background(), record.NewRecord(RegistrationMarkerKey(id))); !record.IsNotFound(err) {
		t.Fatalf("failed registration wrote a marker: %v", err)
	}
}

func TestRegistrationMarkerIDRefusesBlankUserAndUnknownApp(t *testing.T) {
	if id, err := RegistrationMarkerID(" ", "sneat"); err == nil || id != "" {
		t.Fatalf("blank user: %q %v", id, err)
	}
	if id, err := RegistrationMarkerID("user-1", "free-form"); !errors.Is(err, ErrUnknownRegistrationApp) || id != "" {
		t.Fatalf("unknown app: %q %v", id, err)
	}
	if id, err := RegistrationMarkerID("user-1", "sneat"); err != nil || len(id) != 64 {
		t.Fatalf("known pair: %q %v", id, err)
	}
}
