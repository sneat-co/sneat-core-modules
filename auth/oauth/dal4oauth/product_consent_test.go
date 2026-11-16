package dal4oauth

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"testing"
	"time"
)

func TestOrdinaryConsentStoreRequiresExactLoadedSourceBinding(t *testing.T) {
	for _, kind := range []string{"legacy", "issuer", "realm"} {
		t.Run(kind, func(t *testing.T) {
			store, db, _, auth, _ := productStoreFixture(t)
			auth.Status = dbo4oauth.StatusPending
			auth.UserID = ""
			auth.DecidedAt = nil
			switch kind {
			case "legacy":
				auth.CredentialFamily = ""
				auth.CredentialIssuer = ""
				auth.FirebaseProject = ""
			case "issuer":
				auth.CredentialIssuer = "https://other.example/product-delegation/v1"
			case "realm":
				auth.FirebaseProject = "other-project"
			}
			seedProductDevice(t, store, auth)
			if store.DecideDeviceAuthorization(productConsentContext(t, store), "device", "uid", true, store.now()) == nil {
				t.Fatal("ordinary consent crossed loaded source scope")
			}
			value := new(dbo4oauth.DeviceAuthorization)
			if err := db.Get(context.Background(), record.NewRecordWithData(deviceKey("device"), value)); err != nil || value.Status != dbo4oauth.StatusPending {
				t.Fatal("refused source was changed", err)
			}
		})
	}
}

type txHookDB struct {
	dal.DB
	beforeTx func()
}

func (d *txHookDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, options ...dal.TransactionOption) error {
	if d.beforeTx != nil {
		d.beforeTx()
	}
	return d.DB.RunReadwriteTransaction(ctx, fn, options...)
}

func consentStoreWithClock(t *testing.T) (*Store, *txHookDB, *time.Time, *dbo4oauth.AuthorizationCode) {
	t.Helper()
	_, _, _, _, code := productStoreFixture(t)
	now := time.Now().UTC()
	code.CreatedAt, code.ExpiresAt = now.Add(-time.Minute), now.Add(time.Minute)
	db := &txHookDB{DB: protectedStoreDB(t)}
	store, err := NewProductStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return store, db, &now, &code
}

func codeExists(t *testing.T, store *Store, id string) bool {
	t.Helper()
	exists, err := store.db.Exists(context.Background(), authorizationCodeKey(id))
	if err != nil {
		t.Fatal(err)
	}
	return exists
}

func TestProductConsentTransactionRefusesBeforeOpeningTransaction(t *testing.T) {
	store, db, _, code := consentStoreWithClock(t)
	opened := false
	db.beforeTx = func() { opened = true }
	err := store.PutAuthorizationCode(context.Background(), "code", *code)
	if !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant without a consent context, got %v", err)
	}
	if opened || codeExists(t, store, "code") {
		t.Fatal("refused write opened a transaction or stored a code")
	}
}

func TestProductConsentTransactionRefusesWhenConsentExpiresBeforeTransactionStarts(t *testing.T) {
	store, db, now, code := consentStoreWithClock(t)
	ctx := productConsentContext(t, store)
	db.beforeTx = func() { *now = now.Add(time.Hour) }
	err := store.PutAuthorizationCode(ctx, "code", *code)
	if !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for consent that lapsed at transaction entry, got %v", err)
	}
	if codeExists(t, store, "code") {
		t.Fatal("code stored after consent lapsed")
	}
}

func TestProductConsentSourceRefusesCodeWithoutIssuerSelector(t *testing.T) {
	store, _, _, code := consentStoreWithClock(t)
	ctx := productConsentContext(t, store)
	code.CredentialIssuer = ""
	err := store.PutAuthorizationCode(ctx, "code", *code)
	if !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for missing source issuer, got %v", err)
	}
	if codeExists(t, store, "code") {
		t.Fatal("code stored without exact source scope")
	}
}
