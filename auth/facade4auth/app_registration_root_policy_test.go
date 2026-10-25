package facade4auth

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/access"
	"github.com/dal-go/dalgo/dal"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/appuser"
)

// This exercises native first-user initialization, including default spaces,
// through the same mandatory placement policy used by the deployed host.
func TestFirstAppSignupUnderApprovedRootPolicy(t *testing.T) {
	ctx, raw, _ := personalResolverFixture(t)
	db, err := firestorepolicy.ProtectRootCollections(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), ctx.User().GetUserID())
	request := dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", ID: "person@example.test"}, Email: "person@example.test", EmailIsVerified: true, RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "datatug", RemoteAddr: "127.0.0.1"}}
	for _, app := range []string{"datatug", "datatug", "sneat"} {
		if _, err := CreateUserRecordsForApp(ctx, request, true, app); err != nil {
			t.Fatalf("native signup app %s: %v", app, err)
		}
	}
	user, err := dal4userus.GetUserByID(ctx, db, ctx.User().GetUserID())
	if err != nil || len(user.Data.Spaces) == 0 {
		t.Fatalf("first user and default spaces missing: %v", err)
	}
	parent := record.NewKeyWithID("ext", "auth")
	for _, app := range []string{"datatug", "sneat"} {
		id, e := RegistrationMarkerID(user.ID, app)
		if e != nil {
			t.Fatal(e)
		}
		var event UserAppRegistration
		key := record.NewKeyWithParentAndID(parent, "user_app_registration_outbox", id)
		if e := db.Get(ctx, record.NewRecordWithData(key, &event)); e != nil {
			t.Fatalf("approved auth outbox absent: %v", e)
		}
		if event.UserID != user.ID || event.AppID != app || event.EventID != id {
			t.Fatalf("incorrect registration %+v", event)
		}
		marker := record.NewKeyWithParentAndID(parent, "user_app_registration_markers", id)
		if e := db.Get(ctx, record.NewRecordWithData(marker, &userAppRegistrationMarker{})); e != nil {
			t.Fatal(e)
		}
		for _, collection := range []string{"user_app_registration_markers", "user_app_registration_outbox"} {
			if e := raw.Get(ctx, record.NewRecord(record.NewKeyWithID(collection, id))); !record.IsNotFound(e) {
				t.Fatalf("obsolete root %s used: %v", collection, e)
			}
		}
	}
}

func TestRegistrationPlacementPreservesCallerPolicyAndAtomicity(t *testing.T) {
	ctx, raw, _ := personalResolverFixture(t)
	caller := access.MustPolicy("deny-auth-insert", access.Root(access.Allow(access.ReadWrite)), access.Scope("ext", "auth", access.Deny(access.Insert)))
	restricted := access.MustSecureDB(raw, access.WithDatabasePolicies(caller))
	db, e := firestorepolicy.ProtectRootCollections(restricted)
	if e != nil {
		t.Fatal(e)
	}
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), ctx.User().GetUserID())
	request := dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", ID: "person@example.test"}, Email: "person@example.test", EmailIsVerified: true, RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "datatug", RemoteAddr: "127.0.0.1"}}
	if _, e := CreateUserRecordsForApp(ctx, request, true, "datatug"); !errors.Is(e, access.ErrAccessDenied) {
		t.Fatalf("caller deny widened: %v", e)
	}
	user := record.NewRecord(record.NewKeyWithID("users", ctx.User().GetUserID()))
	if e := raw.Get(ctx, user); !record.IsNotFound(e) {
		t.Fatalf("failed registration left a user: %v", e)
	}
	id, e := RegistrationMarkerID(ctx.User().GetUserID(), "datatug")
	if e != nil {
		t.Fatal(e)
	}
	for _, key := range []*record.Key{RegistrationMarkerKey(id), RegistrationOutboxKey(id)} {
		if e := raw.Get(ctx, record.NewRecord(key)); !record.IsNotFound(e) {
			t.Fatalf("failed registration left coordination data: %v", e)
		}
	}
}

type registrationOutboxFailureDB struct{ dal.DB }

func (db registrationOutboxFailureDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, registrationOutboxFailureTx{tx})
	}, options...)
}

type registrationOutboxFailureTx struct{ dal.ReadwriteTransaction }

var errRegistrationOutboxFailure = errors.New("injected outbox insert failure")

func (tx registrationOutboxFailureTx) Insert(ctx context.Context, r record.Record, options ...dal.InsertOption) error {
	if r.Key().Collection() == RegistrationOutboxCollection {
		return errRegistrationOutboxFailure
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, options...)
}
func TestRegistrationOutboxFailureRollsBackMarkerAndNativeUser(t *testing.T) {
	ctx, raw, _ := personalResolverFixture(t)
	protected, e := firestorepolicy.ProtectRootCollections(raw)
	if e != nil {
		t.Fatal(e)
	}
	db := registrationOutboxFailureDB{protected}
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), ctx.User().GetUserID())
	request := dto4auth.DataToCreateUser{AuthAccount: appuser.AccountKey{Provider: "password", ID: "person@example.test"}, Email: "person@example.test", EmailIsVerified: true, RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "datatug", RemoteAddr: "127.0.0.1"}}
	if _, e := CreateUserRecordsForApp(ctx, request, true, "datatug"); !errors.Is(e, errRegistrationOutboxFailure) {
		t.Fatal(e)
	}
	id, e := RegistrationMarkerID(ctx.User().GetUserID(), "datatug")
	if e != nil {
		t.Fatal(e)
	}
	for _, key := range []*record.Key{record.NewKeyWithID("users", ctx.User().GetUserID()), RegistrationMarkerKey(id), RegistrationOutboxKey(id)} {
		if e := raw.Get(ctx, record.NewRecord(key)); !record.IsNotFound(e) {
			t.Fatalf("failed transaction left %s: %v", key, e)
		}
	}
	// Retrying the real bootstrap can commit both the user and the same opaque event.
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(ctx, protected), ctx.User().GetUserID())
	if _, e := CreateUserRecordsForApp(ctx, request, true, "datatug"); e != nil {
		t.Fatal(e)
	}
	if e := protected.Get(ctx, record.NewRecordWithData(RegistrationOutboxKey(id), &UserAppRegistration{})); e != nil {
		t.Fatal(e)
	}
}
