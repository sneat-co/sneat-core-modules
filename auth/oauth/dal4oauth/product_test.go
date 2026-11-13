package dal4oauth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

var errProductStoreFailure = errors.New("fixture store failure")

type productDBFault struct {
	dal.DB
	getErr, insertErr, setErr, afterCommit bool
	retry                                  bool
	afterRollback                          func()
	inserted                               []string
}

func (d *productDBFault) Get(ctx context.Context, rec record.Record) error {
	if d.getErr {
		return errProductStoreFailure
	}
	return d.DB.Get(ctx, rec)
}

func (d *productDBFault) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, options ...dal.TransactionOption) error {
	run := func(rollback bool) error {
		return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			err := fn(ctx, productTxFault{ReadwriteTransaction: tx, db: d})
			if err == nil && rollback {
				return errProductStoreFailure
			}
			return err
		}, options...)
	}
	if d.retry {
		if err := run(true); !errors.Is(err, errProductStoreFailure) {
			return err
		}
		d.retry = false
		if d.afterRollback != nil {
			d.afterRollback()
		}
	}
	err := run(false)
	if err == nil && d.afterCommit {
		return errProductStoreFailure
	}
	return err
}

type productTxFault struct {
	dal.ReadwriteTransaction
	db *productDBFault
}

func (tx productTxFault) Get(ctx context.Context, rec record.Record) error {
	if tx.db.getErr {
		return errProductStoreFailure
	}
	return tx.ReadwriteTransaction.Get(ctx, rec)
}
func (tx productTxFault) Insert(ctx context.Context, rec record.Record, options ...dal.InsertOption) error {
	if tx.db.insertErr {
		return errProductStoreFailure
	}
	if value, ok := rec.Data().(*sneatauth.ProductDelegation); ok {
		tx.db.inserted = append(tx.db.inserted, value.Digest)
	}
	return tx.ReadwriteTransaction.Insert(ctx, rec, options...)
}
func (tx productTxFault) Set(ctx context.Context, rec record.Record) error {
	if tx.db.setErr {
		return errProductStoreFailure
	}
	return tx.ReadwriteTransaction.Set(ctx, rec)
}

func productStoreFixture(t *testing.T) (*Store, *productDBFault, facade4oauth.ProductIssuance, dbo4oauth.DeviceAuthorization, dbo4oauth.AuthorizationCode) {
	t.Helper()
	now := time.Now().UTC()
	db := &productDBFault{DB: protectedStoreDB(t)}
	store, err := NewProductStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	candidate := facade4oauth.ProductIssuance{Digest: strings.Repeat("a", 64), Issuer: "https://auth.sneat.co" + sneatauth.ProductDelegationPath,
		FirebaseProject: "sneat-eur3-1", IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	auth := dbo4oauth.DeviceAuthorization{CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: candidate.Issuer, FirebaseProject: candidate.FirebaseProject,
		ClientID: "datatug-cli", Audience: "datatug-cli", Product: "datatug", Scopes: []string{"openid"}, UserID: "uid",
		Status: dbo4oauth.StatusApproved, CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), DecidedAt: timePointer(now.Add(-time.Second)), PollIntervalSeconds: 5}
	code := dbo4oauth.AuthorizationCode{CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: candidate.Issuer, FirebaseProject: candidate.FirebaseProject,
		ClientID: "datatug-web", Audience: "datatug-web", Product: "datatug", Scopes: []string{"openid"}, UserID: "uid", RedirectURI: "https://datatug.app/auth/callback",
		CodeChallenge: "challenge", CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute)}
	return store, db, candidate, auth, code
}

func seedProductDevice(t *testing.T, store *Store, auth dbo4oauth.DeviceAuthorization) {
	t.Helper()
	if err := store.CreateDeviceAuthorization(context.Background(), "device", "lookup", auth, dbo4oauth.UserCodeRef{AuthorizationID: "device", ExpiresAt: auth.ExpiresAt}); err != nil {
		t.Fatal(err)
	}
}

func TestProductStoreAtomicIssuanceFailureAndRetry(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"device", "code"} {
		for _, fault := range []string{"get", "insert", "set", "commit", "retry"} {
			t.Run(kind+"/"+fault, func(t *testing.T) {
				store, db, candidate, auth, code := productStoreFixture(t)
				seedProductDevice(t, store, auth)
				if err := store.PutAuthorizationCode(productConsentContext(t, store), "code", code); err != nil {
					t.Fatal(err)
				}
				db.getErr, db.insertErr, db.setErr, db.afterCommit, db.retry = fault == "get", fault == "insert", fault == "set", fault == "commit", fault == "retry"
				exchange := func(c facade4oauth.ProductIssuance) (sneatauth.ProductDelegation, error) {
					if kind == "code" {
						return store.ExchangeProductCode(ctx, "code", code.ClientID, code.RedirectURI, code.CodeChallenge, c)
					}
					p, _, err := store.ExchangeProductDevice(ctx, "device", auth.ClientID, c)
					return p, err
				}
				principal, err := exchange(candidate)
				if fault == "retry" {
					if err != nil || principal.Digest != candidate.Digest || len(db.inserted) != 2 || db.inserted[0] != db.inserted[1] {
						t.Fatalf("callback retry changed candidate or failed: %v", err)
					}
				} else if !errors.Is(err, errProductStoreFailure) || principal.Digest != "" {
					t.Fatalf("failed/ambiguous exchange released a principal: %v", err)
				}
				db.getErr, db.insertErr, db.setErr, db.afterCommit = false, false, false, false
				stored, readErr := store.GetProductDelegation(ctx, candidate.Digest)
				committed := fault == "commit" || fault == "retry"
				if committed {
					if readErr != nil || !stored.ExpiresAt.Equal(dal.NormalizeTime(candidate.ExpiresAt)) {
						t.Fatalf("committed original expiry missing: %v", readErr)
					}
					another := candidate
					another.Digest = strings.Repeat("b", 64)
					if _, err = exchange(another); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
						t.Fatalf("approval reused after known/lost response: %v", err)
					}
					if _, err = store.GetProductDelegation(ctx, another.Digest); !errors.Is(err, facade4oauth.ErrNotFound) {
						t.Fatal("second credential became usable", err)
					}
				} else {
					if !errors.Is(readErr, facade4oauth.ErrNotFound) {
						t.Fatal("failed transaction left a credential", readErr)
					}
					if _, err = exchange(candidate); err != nil {
						t.Fatal("rollback consumed approval", err)
					}
				}
			})
		}
	}
}

func TestProductDeviceOutcomesAndClosedSource(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*dbo4oauth.DeviceAuthorization){
		"legacy": func(a *dbo4oauth.DeviceAuthorization) { a.CredentialFamily = "" },
		"issuer": func(a *dbo4oauth.DeviceAuthorization) {
			a.CredentialIssuer = "https://other.test/product-delegation/v1"
		},
		"realm":          func(a *dbo4oauth.DeviceAuthorization) { a.FirebaseProject = "other-project" },
		"tenant":         func(a *dbo4oauth.DeviceAuthorization) { a.FirebaseTenant = "tenant" },
		"client":         func(a *dbo4oauth.DeviceAuthorization) { a.ClientID = "other-client" },
		"consumed":       func(a *dbo4oauth.DeviceAuthorization) { a.ConsumedAt = &a.CreatedAt },
		"digest":         func(a *dbo4oauth.DeviceAuthorization) { a.CredentialDigest = strings.Repeat("c", 64) },
		"revoked":        func(a *dbo4oauth.DeviceAuthorization) { a.RevokedAt = &a.CreatedAt },
		"unknown status": func(a *dbo4oauth.DeviceAuthorization) { a.Status = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			store, db, candidate, auth, _ := productStoreFixture(t)
			change(&auth)
			seedProductDevice(t, store, auth)
			p, _, err := store.ExchangeProductDevice(ctx, "device", "datatug-cli", candidate)
			if !errors.Is(err, facade4oauth.ErrInvalidGrant) || p.Digest != "" || len(db.inserted) != 0 {
				t.Fatal("invalid source dispatched credential", err)
			}
		})
	}
	for _, status := range []dbo4oauth.Status{dbo4oauth.StatusPending, dbo4oauth.StatusDenied, dbo4oauth.StatusApproved} {
		store, _, candidate, auth, _ := productStoreFixture(t)
		auth.Status = status
		seedProductDevice(t, store, auth)
		p, outcome, err := store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate)
		want := facade4oauth.DeviceExchangeReady
		if status == dbo4oauth.StatusDenied {
			want = facade4oauth.DeviceExchangeDenied
		}
		if status == dbo4oauth.StatusPending {
			want = facade4oauth.DeviceExchangePending
		}
		if err != nil || outcome != want {
			t.Fatalf("outcome %s: %s %v", status, outcome, err)
		}
		if status == dbo4oauth.StatusPending {
			_, outcome, err = store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate)
			if err != nil || outcome != facade4oauth.DeviceExchangeSlowDown {
				t.Fatal("poll throttle lost", err)
			}
		}
		if status == dbo4oauth.StatusApproved {
			p.Scopes[0] = "changed"
			loaded, e := store.GetProductDelegation(ctx, candidate.Digest)
			if e != nil || loaded.Scopes[0] != "openid" {
				t.Fatal("principal aliases storage", e)
			}
		}
	}
	store, _, candidate, auth, _ := productStoreFixture(t)
	auth.ExpiresAt = candidate.IssuedAt
	seedProductDevice(t, store, auth)
	if _, outcome, err := store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate); err != nil || outcome != facade4oauth.DeviceExchangeExpired {
		t.Fatal("expired source accepted", err)
	}
	store, db, candidate, auth, _ := productStoreFixture(t)
	seedProductDevice(t, store, auth)
	candidate.ExpiresAt = candidate.IssuedAt.Add(2 * time.Hour)
	if _, _, err := store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate); !errors.Is(err, facade4oauth.ErrInvalidGrant) || len(db.inserted) != 0 {
		t.Fatal("invalid candidate accepted", err)
	}
}

func TestProductCodeBindingAndConcurrentSingleUse(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*dbo4oauth.AuthorizationCode){
		"family":    func(c *dbo4oauth.AuthorizationCode) { c.CredentialFamily = "" },
		"tenant":    func(c *dbo4oauth.AuthorizationCode) { c.FirebaseTenant = "tenant" },
		"client":    func(c *dbo4oauth.AuthorizationCode) { c.ClientID = "other" },
		"redirect":  func(c *dbo4oauth.AuthorizationCode) { c.RedirectURI = "https://other.test/cb" },
		"challenge": func(c *dbo4oauth.AuthorizationCode) { c.CodeChallenge = "other" },
		"consumed":  func(c *dbo4oauth.AuthorizationCode) { c.ConsumedAt = &c.CreatedAt },
		"revoked":   func(c *dbo4oauth.AuthorizationCode) { c.RevokedAt = &c.CreatedAt },
		"digest":    func(c *dbo4oauth.AuthorizationCode) { c.CredentialDigest = strings.Repeat("c", 64) },
		"expired":   func(c *dbo4oauth.AuthorizationCode) { c.ExpiresAt = c.CreatedAt.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			store, db, candidate, _, code := productStoreFixture(t)
			change(&code)
			if err := store.PutAuthorizationCode(productConsentContext(t, store), "code", code); err != nil {
				t.Fatal(err)
			}
			if _, err := store.ExchangeProductCode(ctx, "code", "datatug-web", "https://datatug.app/auth/callback", "challenge", candidate); !errors.Is(err, facade4oauth.ErrInvalidGrant) || len(db.inserted) != 0 {
				t.Fatal("code binding lost", err)
			}
		})
	}
	store, _, candidate, _, code := productStoreFixture(t)
	if err := store.PutAuthorizationCode(productConsentContext(t, store), "code", code); err != nil {
		t.Fatal(err)
	}
	candidate.ExpiresAt = candidate.IssuedAt.Add(2 * time.Hour)
	if _, err := store.ExchangeProductCode(ctx, "code", code.ClientID, code.RedirectURI, code.CodeChallenge, candidate); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal("long code credential accepted", err)
	}
	for _, kind := range []string{"device", "code"} {
		t.Run("concurrent/"+kind, func(t *testing.T) {
			store, db, candidate, auth, code := productStoreFixture(t)
			seedProductDevice(t, store, auth)
			if err := store.PutAuthorizationCode(productConsentContext(t, store), "code", code); err != nil {
				t.Fatal(err)
			}
			// Use the actual contention-aware database; the fault recorder's slice
			// is intentionally excluded from concurrent mutation.
			store.db = db.DB
			results := make(chan error, 4)
			var wg sync.WaitGroup
			for i := range 4 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					c := candidate
					c.Digest = strings.Repeat(string(rune('a'+i)), 64)
					var err error
					if kind == "device" {
						_, _, err = store.ExchangeProductDevice(ctx, "device", auth.ClientID, c)
					} else {
						_, err = store.ExchangeProductCode(ctx, "code", code.ClientID, code.RedirectURI, code.CodeChallenge, c)
					}
					results <- err
				}(i)
			}
			wg.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else if !errors.Is(err, facade4oauth.ErrInvalidGrant) {
					t.Fatal("unexpected contention result", err)
				}
			}
			if successes != 1 {
				t.Fatalf("successful exchanges=%d", successes)
			}
		})
	}
}

func TestProductRevokeCurrentRecordAndErrors(t *testing.T) {
	ctx := context.Background()
	store, db, candidate, auth, _ := productStoreFixture(t)
	seedProductDevice(t, store, auth)
	if _, _, err := store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetProductDelegation(ctx, "../bad"); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal("unsafe digest accepted")
	}
	if err := store.RevokeProductDelegation(ctx, "../bad", candidate.Issuer, candidate.FirebaseProject, ""); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal("unsafe revoke accepted")
	}
	if err := store.RevokeProductDelegation(ctx, strings.Repeat("f", 64), candidate.Issuer, candidate.FirebaseProject, ""); err != nil {
		t.Fatal("unknown revoke failed", err)
	}
	for _, binding := range []struct{ issuer, project, client string }{{"https://other.test/product-delegation/v1", candidate.FirebaseProject, ""}, {candidate.Issuer, "other-project", ""}, {candidate.Issuer, candidate.FirebaseProject, "other-client"}} {
		if err := store.RevokeProductDelegation(ctx, candidate.Digest, binding.issuer, binding.project, binding.client); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
			t.Fatal("foreign binding revoked", err)
		}
	}
	db.getErr = true
	if err := store.RevokeProductDelegation(ctx, candidate.Digest, candidate.Issuer, candidate.FirebaseProject, ""); !errors.Is(err, errProductStoreFailure) {
		t.Fatal("store error hidden", err)
	}
	db.getErr = false
	db.setErr = true
	if err := store.RevokeProductDelegation(ctx, candidate.Digest, candidate.Issuer, candidate.FirebaseProject, ""); !errors.Is(err, errProductStoreFailure) {
		t.Fatal("write error hidden", err)
	}
	db.setErr = false
	store.now = func() time.Time { return candidate.ExpiresAt.Add(time.Hour) }
	for range 2 {
		if err := store.RevokeProductDelegation(ctx, candidate.Digest, candidate.Issuer, candidate.FirebaseProject, auth.ClientID); err != nil {
			t.Fatal("expired/repeated revoke failed", err)
		}
	}
	p, err := store.GetProductDelegation(ctx, candidate.Digest)
	if err != nil || p.RevokedAt == nil || !p.ExpiresAt.Equal(dal.NormalizeTime(candidate.ExpiresAt)) {
		t.Fatal("revoke changed expiry or lost state", err)
	}
	store, _, candidate, auth, _ = productStoreFixture(t)
	seedProductDevice(t, store, auth)
	if _, _, err = store.ExchangeProductDevice(ctx, "device", auth.ClientID, candidate); err != nil {
		t.Fatal(err)
	}
	store.now = func() time.Time { return candidate.IssuedAt.Add(-time.Second) }
	if err = store.RevokeProductDelegation(ctx, candidate.Digest, candidate.Issuer, candidate.FirebaseProject, ""); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal("future credential revoked", err)
	}
	if _, err = NewProductStore(nil, time.Now); err == nil {
		t.Fatal("nil DB accepted")
	}
	if _, err = NewProductStore(db.DB, nil); err == nil {
		t.Fatal("nil clock accepted")
	}
}

type consentFactsFixture struct{ now time.Time }

func (v consentFactsFixture) VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error) {
	return sneatauth.FirebaseIdentity{UID: "uid", FirebaseProject: "sneat-eur3-1", AuthTime: v.now.Add(-time.Minute), IssuedAt: v.now.Add(-time.Second), ExpiresAt: v.now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: v.now.Add(time.Minute)}, nil
}
func productConsentContext(t *testing.T, store *Store) context.Context {
	t.Helper()
	now := store.now()
	service, err := facade4oauth.NewProductService(store, consentFactsFixture{now}, facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: store.now}, FirebaseProject: "sneat-eur3-1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, cancel, err := service.AuthenticateBrowserContext(context.Background(), "header.payload.signature")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return ctx
}
