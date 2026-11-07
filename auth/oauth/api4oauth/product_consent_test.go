package api4oauth

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type boundedConsentFacts struct{ now, until time.Time }

func (f boundedConsentFacts) VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error) {
	return sneatauth.FirebaseIdentity{UID: "uid", FirebaseProject: "sneat-eur3-1", AuthTime: f.now.Add(-time.Minute), IssuedAt: f.now.Add(-time.Second), ExpiresAt: f.now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: f.until}, nil
}

// Only the database scheduling seam is controlled: handler, service, store and
// contention/rollback-aware transaction implementation are real.
type pausedConsentDB struct {
	dal.DB
	now                *time.Time
	until              time.Time
	phase              string
	armed              bool
	observedDeadline   time.Time
	deviceKey, codeKey *record.Key
	staged             int
}

func (d *pausedConsentDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	armed := d.armed
	if armed {
		d.observedDeadline, _ = ctx.Deadline()
		if d.phase == "entry" {
			*d.now = d.until
		}
	}
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := work(ctx, pausedConsentTx{ReadwriteTransaction: tx, db: d})
		if armed && strings.HasPrefix(d.phase, "commit-") && err == nil {
			if _, ok := ctx.Deadline(); !ok {
				return errors.New("consent deadline missing at native commit")
			}
			<-ctx.Done()
			*d.now = d.until
			if d.phase == "commit-contract" {
				return ctx.Err()
			}
		}
		return err
	}, opts...)
	if armed && d.phase == "postcommit" && err == nil {
		*d.now = d.until
	}
	return err
}

type pausedConsentTx struct {
	dal.ReadwriteTransaction
	db *pausedConsentDB
}

func (tx pausedConsentTx) Get(ctx context.Context, r record.Record) error {
	err := tx.ReadwriteTransaction.Get(ctx, r)
	if _, ok := r.Data().(*dbo4oauth.DeviceAuthorization); ok {
		tx.db.deviceKey = r.Key()
	}
	if tx.db.armed && tx.db.phase == "read" {
		*tx.db.now = tx.db.until
	}
	return err
}
func (tx pausedConsentTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	exists, err := tx.ReadwriteTransaction.Exists(ctx, key)
	if tx.db.armed && tx.db.phase == "read" {
		*tx.db.now = tx.db.until
	}
	return exists, err
}

func (tx pausedConsentTx) Set(ctx context.Context, r record.Record) error {
	err := tx.ReadwriteTransaction.Set(ctx, r)
	if tx.db.armed {
		tx.db.staged++
		if tx.db.phase == "stage" {
			*tx.db.now = tx.db.until
		}
	}
	return err
}
func (tx pausedConsentTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	err := tx.ReadwriteTransaction.Insert(ctx, r, opts...)
	if _, ok := r.Data().(*dbo4oauth.DeviceAuthorization); ok {
		tx.db.deviceKey = r.Key()
	}
	if _, ok := r.Data().(*dbo4oauth.AuthorizationCode); ok {
		tx.db.codeKey = r.Key()
	}
	if tx.db.armed {
		tx.db.staged++
		if tx.db.phase == "stage" {
			*tx.db.now = tx.db.until
		}
	}
	return err
}

func TestOrdinaryProductConsentOriginalDeadlineFencesRealHandlerStore(t *testing.T) {
	for _, kind := range []string{"device", "web"} {
		for _, phase := range []string{"positive", "entry", "read", "stage", "commit-contract", "commit-nonhonoring", "postcommit"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				now := time.Now().UTC()
				until := now.Add(250 * time.Millisecond)
				db := &pausedConsentDB{DB: sneatcoretesting.NewMemoryDB(), now: &now, until: until, phase: phase}
				store, err := dal4oauth.NewProductStore(db, func() time.Time { return now })
				if err != nil {
					t.Fatal(err)
				}
				service, err := facade4oauth.NewProductService(store, boundedConsentFacts{now, until}, facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: func() time.Time { return now }}, FirebaseProject: "sneat-eur3-1"})
				if err != nil {
					t.Fatal(err)
				}
				handler, err := NewProductHandler(service, testFirebaseWebConfig())
				if err != nil {
					t.Fatal(err)
				}
				// A UID or ordinary deadline alone is never an authenticated consent context.
				forged, cancel := context.WithDeadline(context.Background(), until)
				defer cancel()
				for _, ctx := range []context.Context{context.Background(), forged} {
					if _, err := service.Authorize(ctx, "uid", facade4oauth.AuthorizeRequest{}); err == nil {
						t.Fatal("UID-only service authorization accepted")
					}
					code := dbo4oauth.AuthorizationCode{CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: "https://auth.sneat.co" + sneatauth.ProductDelegationPath, FirebaseProject: "sneat-eur3-1", ClientID: "datatug-web", Audience: "datatug-web", Product: "datatug", UserID: "uid", Scopes: []string{"openid"}, RedirectURI: "https://datatug.app/auth/callback", CodeChallenge: strings.Repeat("a", 43), CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
					if store.PutAuthorizationCode(ctx, "forged-code", code) == nil {
						t.Fatal("UID-only direct store authorization accepted")
					}
					if service.DecideDevice(ctx, "unused-code", "uid", true) == nil {
						t.Fatal("UID-only service decision accepted")
					}
					if store.DecideDeviceAuthorization(ctx, "unused-id", "uid", true, now) == nil {
						t.Fatal("UID-only direct store decision accepted")
					}
				}
				var start facade4oauth.DeviceStartResponse
				if kind == "device" {
					response := productProtocolRequest(handler, http.MethodPost, "/oauth/device/code", "application/x-www-form-urlencoded", "", strings.NewReader("client_id=datatug-cli"))
					if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &start) != nil {
						t.Fatal("start failed")
					}
				}
				db.armed = true
				var status int
				if kind == "device" {
					body, _ := json.Marshal(map[string]string{"user_code": start.UserCode, "decision": "approve"})
					status = productProtocolRequest(handler, http.MethodPost, "/oauth/device/decision", "application/json", "header.payload.signature", strings.NewReader(string(body))).Code
				} else {
					form := url.Values{"client_id": {"datatug-web"}, "redirect_uri": {"https://datatug.app/auth/callback"}, "state": {"fixture"}, "code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}}
					status = productProtocolRequest(handler, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "header.payload.signature", strings.NewReader(form.Encode())).Code
				}
				db.armed = false
				if !db.observedDeadline.Equal(until) {
					t.Fatalf("original proof deadline lost/extended: %v != %v", db.observedDeadline, until)
				}
				if phase == "positive" {
					if status < 200 || status >= 400 || db.staged != 1 {
						t.Fatalf("valid consent refused: status=%d staged=%d", status, db.staged)
					}
					return
				}
				if status < 400 {
					t.Fatalf("expired consent returned success: %d", status)
				}
				// The explicit nonhonoring contrast documents that a native
				// runner can commit despite cancellation after callback success.
				// Our store must return an error/no authority, never promise rollback.
				lateCommit := phase == "postcommit" || phase == "commit-nonhonoring"
				if kind == "device" {
					value := new(dbo4oauth.DeviceAuthorization)
					if db.deviceKey == nil || db.Get(context.Background(), record.NewRecordWithData(db.deviceKey, value)) != nil {
						t.Fatal("source record missing")
					}
					if lateCommit {
						if db.staged != 1 || value.Status != dbo4oauth.StatusApproved {
							t.Fatal("late-commit contrast did not commit")
						}
						return
					}
					if value.Status != dbo4oauth.StatusPending || value.UserID != "" {
						t.Fatal("pre-callback deadline escaped rollback")
					}
					token, err := service.ExchangeDevice(context.Background(), const4oauth.ClientIDDataTugCLI, start.DeviceCode)
					if !errors.Is(err, facade4oauth.ErrAuthorizationPending) || token.AccessToken != "" {
						t.Fatal("expired consent minted a credential", err)
					}
				} else if db.codeKey != nil {
					exists, err := db.Exists(context.Background(), db.codeKey)
					if err != nil || exists != lateCommit {
						t.Fatal("authorization-code commit/rollback result wrong", err)
					}
				} else if lateCommit {
					t.Fatal("late-commit contrast never staged code")
				}

			})
		}
	}
}
