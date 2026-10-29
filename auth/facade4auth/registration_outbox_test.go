package facade4auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/strongo/strongoapp/appuser"
)

func TestCreateUserRecordsWithoutAppRecordsOneNewUserEvent(t *testing.T) {
	ctx, db, _ := personalResolverFixture(t)
	hookCalls := 0
	SetRegistrationRecordedHook(func(context.Context) { hookCalls++ })
	t.Cleanup(func() { SetRegistrationRecordedHook(nil) })
	request := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "resolver@example.test"},
		Email:       "resolver@example.test", EmailIsVerified: true,
	}
	request.RemoteClient.HostOrApp, request.RemoteClient.RemoteAddr = "unit-test", "127.0.0.1"
	for i := 0; i < 2; i++ {
		if _, err := CreateUserRecords(ctx, request, false); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	if _, err := CreateUserRecordsForApp(ctx, request, false, "datatug"); err != nil {
		t.Fatalf("existing user joining an app: %v", err)
	}
	userID := ctx.User().GetUserID()
	appless := record.NewRecordWithData(RegistrationOutboxKey(registrationEventID(userID, "")), &UserAppRegistration{})
	if err := db.Get(ctx, appless); err != nil {
		t.Fatalf("app-less new user event missing: %v", err)
	}
	if ev := appless.Data().(*UserAppRegistration); !ev.NewUser || ev.AppID != "" || ev.UserID != userID {
		t.Fatalf("app-less event = %+v", ev)
	}
	joined := record.NewRecordWithData(RegistrationOutboxKey(registrationEventID(userID, "datatug")), &UserAppRegistration{})
	if err := db.Get(ctx, joined); err != nil {
		t.Fatalf("app event for existing user missing: %v", err)
	}
	if ev := joined.Data().(*UserAppRegistration); ev.NewUser {
		t.Fatalf("existing user's app event marked as new user: %+v", ev)
	}
	if hookCalls != 2 {
		t.Fatalf("hook calls = %d, want 2 (one per created event)", hookCalls)
	}
}

func TestCreateUserRecordsForAppMarksNewUser(t *testing.T) {
	ctx, db, _ := personalResolverFixture(t)
	request := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "resolver@example.test"},
		Email:       "resolver@example.test", EmailIsVerified: true,
	}
	request.RemoteClient.HostOrApp, request.RemoteClient.RemoteAddr = "unit-test", "127.0.0.1"
	if _, err := CreateUserRecordsForApp(ctx, request, false, "sneat"); err != nil {
		t.Fatal(err)
	}
	userID := ctx.User().GetUserID()
	ev := record.NewRecordWithData(RegistrationOutboxKey(registrationEventID(userID, "sneat")), &UserAppRegistration{})
	if err := db.Get(ctx, ev); err != nil || !ev.Data().(*UserAppRegistration).NewUser {
		t.Fatalf("new user app event: err=%v data=%+v", err, ev.Data())
	}
	appless := record.NewRecord(RegistrationOutboxKey(registrationEventID(userID, "")))
	if err := db.Get(ctx, appless); !record.IsNotFound(err) {
		t.Fatalf("app registration also produced an app-less event: %v", err)
	}
}

func TestRecordRegistrationRejectsAppLessExistingUser(t *testing.T) {
	db := protectedRegistrationDB(t)
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := recordRegistrationTx(ctx, tx, "user-1", "", false, time.Now())
		return err
	})
	if !errors.Is(err, ErrUnknownRegistrationApp) {
		t.Fatalf("err = %v, want ErrUnknownRegistrationApp", err)
	}
}

func seedRegistrations(t *testing.T, db dal.DB, users ...string) {
	t.Helper()
	for i, userID := range users {
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, _, err := recordRegistrationTx(ctx, tx, userID, "", true, time.Date(2026, 10, 29, 10, i, 0, 0, time.UTC))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestDrainRegistrationOutboxSendsOldestFirstAndDeletes(t *testing.T) {
	db := protectedRegistrationDB(t)
	seedRegistrations(t, db, "u1", "u2", "u3")
	var got []string
	sent, err := DrainRegistrationOutbox(context.Background(), db, func(_ context.Context, ev UserAppRegistration) error {
		got = append(got, ev.UserID)
		return nil
	}, 0)
	if err != nil || sent != 3 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
	if len(got) != 3 || got[0] != "u1" || got[2] != "u3" {
		t.Fatalf("order = %v", got)
	}
	again, err := DrainRegistrationOutbox(context.Background(), db, func(context.Context, UserAppRegistration) error {
		t.Fatal("drained event was sent again")
		return nil
	}, 0)
	if err != nil || again != 0 {
		t.Fatalf("second drain sent=%d err=%v", again, err)
	}
}

func TestDrainRegistrationOutboxKeepsFailedEvents(t *testing.T) {
	db := protectedRegistrationDB(t)
	seedRegistrations(t, db, "u1", "u2")
	sent, err := DrainRegistrationOutbox(context.Background(), db, func(_ context.Context, ev UserAppRegistration) error {
		if ev.UserID == "u2" {
			return errors.New("telegram down")
		}
		return nil
	}, 10)
	if err == nil || sent != 1 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
	var left []string
	if _, err = DrainRegistrationOutbox(context.Background(), db, func(_ context.Context, ev UserAppRegistration) error {
		left = append(left, ev.UserID)
		return nil
	}, 10); err != nil || len(left) != 1 || left[0] != "u2" {
		t.Fatalf("retry left=%v err=%v", left, err)
	}
}

func TestDrainRegistrationOutboxRequiresDependencies(t *testing.T) {
	if _, err := DrainRegistrationOutbox(context.Background(), nil, func(context.Context, UserAppRegistration) error { return nil }, 0); err == nil {
		t.Fatal("nil db accepted")
	}
	if _, err := DrainRegistrationOutbox(context.Background(), protectedRegistrationDB(t), nil, 0); err == nil {
		t.Fatal("nil notifier accepted")
	}
}
