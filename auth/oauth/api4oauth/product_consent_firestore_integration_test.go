//go:build integration

// This qualifies no-issued-authority security on the selected real SDK graph.
// Immediate poll availability after an expired native commit is a separate
// outcome and is explicitly UNQUALIFIED when the SDK returns DeadlineExceeded.
package api4oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Numeric, closed-set diagnostics never serialize SDK/gRPC error payloads.
func firestoreConsentErrorCode(err error) codes.Code {
	code := status.Code(err)
	if code > codes.Unauthenticated {
		return codes.Unknown
	}
	return code
}

// Only scheduling is intercepted. All reads, writes, retries and commits use
// the actual Firestore SDK through the production DAL adapter.
type firestoreConsentDB struct {
	dal.DB
	phase              string
	armed              bool
	deadline           time.Time
	callbackDeadline   time.Time
	staged             int
	callbackSucceeded  bool
	nativeErr          error
	deviceKey, codeKey *record.Key
}

func (d *firestoreConsentDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	armed := d.armed
	if armed {
		d.deadline, _ = ctx.Deadline()
	}
	err := d.DB.RunReadwriteTransaction(ctx, func(txctx context.Context, tx dal.ReadwriteTransaction) error {
		if armed {
			d.callbackDeadline, _ = txctx.Deadline()
		}
		err := work(txctx, firestoreConsentTx{ReadwriteTransaction: tx, db: d})
		if armed && d.phase == "commit" && err == nil {
			d.callbackSucceeded = true
			// Return success AFTER the original context expires. Do not manufacture
			// an error: the SDK itself must reject the subsequent native commit.
			<-ctx.Done()
		}
		return err
	}, opts...)
	if armed {
		d.nativeErr = err
	}
	return err
}

type firestoreConsentTx struct {
	dal.ReadwriteTransaction
	db *firestoreConsentDB
}

func (tx firestoreConsentTx) Get(ctx context.Context, r record.Record) error {
	err := tx.ReadwriteTransaction.Get(ctx, r)
	if _, ok := r.Data().(*dbo4oauth.DeviceAuthorization); ok {
		tx.db.deviceKey = r.Key()
	}
	if tx.db.armed && tx.db.phase == "read" && err == nil {
		<-ctx.Done()
	}
	return err
}
func (tx firestoreConsentTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	found, err := tx.ReadwriteTransaction.Exists(ctx, key)
	if tx.db.armed {
		tx.db.codeKey = key
	}
	if tx.db.armed && tx.db.phase == "read" && err == nil {
		<-ctx.Done()
	}
	return found, err
}
func (tx firestoreConsentTx) Set(ctx context.Context, r record.Record) error {
	err := tx.ReadwriteTransaction.Set(ctx, r)
	if tx.db.armed && err == nil {
		tx.db.staged++
		if tx.db.phase == "stage" {
			<-ctx.Done()
		}
	}
	return err
}
func (tx firestoreConsentTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	err := tx.ReadwriteTransaction.Insert(ctx, r, opts...)
	if _, ok := r.Data().(*dbo4oauth.DeviceAuthorization); ok {
		tx.db.deviceKey = r.Key()
	}
	if _, ok := r.Data().(*dbo4oauth.AuthorizationCode); ok {
		tx.db.codeKey = r.Key()
	}
	if tx.db.armed && err == nil {
		tx.db.staged++
		if tx.db.phase == "stage" {
			<-ctx.Done()
		}
	}
	return err
}

func TestOrdinaryProductConsentFirestoreOriginalDeadline(t *testing.T) {
	host, port, err := net.SplitHostPort(os.Getenv("FIRESTORE_EMULATOR_HOST"))
	project := os.Getenv("GCLOUD_PROJECT")
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") || port == "" || !strings.HasPrefix(project, "demo-") {
		t.Fatal("owned loopback Firestore emulator and demo- project required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("firestore-client-create: grpcCode=%d", firestoreConsentErrorCode(err))
	}
	t.Cleanup(func() { _ = client.Close() })
	native := dalgo2firestore.NewDatabase("(default)", client)
	for _, kind := range []string{"device", "web"} {
		for _, phase := range []string{"positive", "read", "stage", "commit"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				db := &firestoreConsentDB{DB: native, phase: phase}
				store, err := dal4oauth.NewProductStore(db, time.Now)
				if err != nil {
					t.Fatalf("product-store-create: grpcCode=%d", firestoreConsentErrorCode(err))
				}
				now := time.Now().UTC()
				until := now.Add(2 * time.Second)
				// Trusted identity-verifier seam only: no production Firebase crypto,
				// enrollment or recovery claim is made by this emulator qualification.
				service, err := facade4oauth.NewProductService(store, boundedConsentFacts{now, until}, facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: time.Now}, FirebaseProject: "sneat-eur3-1"})
				if err != nil {
					t.Fatalf("product-service-create: grpcCode=%d", firestoreConsentErrorCode(err))
				}
				handler, err := NewProductHandler(service, testFirebaseWebConfig())
				if err != nil {
					t.Fatalf("product-handler-create: grpcCode=%d", firestoreConsentErrorCode(err))
				}
				var start facade4oauth.DeviceStartResponse
				if kind == "device" {
					response := productProtocolRequest(handler, http.MethodPost, "/oauth/device/code", "application/x-www-form-urlencoded", "", strings.NewReader("client_id=datatug-cli"))
					if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &start) != nil {
						t.Fatal("device start failed")
					}
				}
				db.armed = true
				var responseStatus int
				if kind == "device" {
					body, _ := json.Marshal(map[string]string{"user_code": start.UserCode, "decision": "approve"})
					responseStatus = productProtocolRequest(handler, http.MethodPost, "/oauth/device/decision", "application/json", "header.payload.signature", strings.NewReader(string(body))).Code
				} else {
					form := url.Values{"client_id": {"datatug-web"}, "redirect_uri": {"https://datatug.app/auth/callback"}, "state": {"fixture"}, "code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}}
					responseStatus = productProtocolRequest(handler, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "header.payload.signature", strings.NewReader(form.Encode())).Code
				}
				db.armed = false
				if !db.deadline.Equal(until) || !db.callbackDeadline.Equal(until) {
					t.Fatal("original ConsentValidUntil deadline lost or extended")
				}
				if phase == "positive" {
					if responseStatus < 200 || responseStatus >= 400 || db.staged != 1 || db.nativeErr != nil || !time.Now().Before(until) {
						t.Fatalf("before-deadline consent failed: status=%d staged=%d grpcCode=%d", responseStatus, db.staged, firestoreConsentErrorCode(db.nativeErr))
					}
				} else {
					if responseStatus < 400 || db.nativeErr == nil || time.Now().Before(until) {
						t.Fatal("expired consent succeeded")
					}
					if phase == "stage" && db.staged != 1 {
						t.Fatal("delay never reached actual staged write")
					}
					if phase == "commit" && (!db.callbackSucceeded || db.staged != 1 || !(errors.Is(db.nativeErr, context.DeadlineExceeded) || status.Code(db.nativeErr) == codes.DeadlineExceeded || status.Code(db.nativeErr) == codes.Canceled)) {
						t.Fatalf("native SDK did not reject post-callback expired commit: staged=%d callback=%t grpcCode=%d", db.staged, db.callbackSucceeded, firestoreConsentErrorCode(db.nativeErr))
					}
				}
				// Fresh context, real SDK reads: handler refusal alone does not prove rollback.
				readctx, readcancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer readcancel()
				if kind == "device" {
					value := new(dbo4oauth.DeviceAuthorization)
					if db.deviceKey == nil || native.Get(readctx, record.NewRecordWithData(db.deviceKey, value)) != nil {
						t.Fatal("fresh SDK source read failed")
					}
					want := dbo4oauth.StatusPending
					if phase == "positive" {
						want = dbo4oauth.StatusApproved
					}
					if value.Status != want || (phase != "positive" && value.UserID != "") {
						t.Fatal("fresh SDK source has unexpected approval")
					}
					if phase != "positive" {
						token, err := service.ExchangeDevice(readctx, const4oauth.ClientIDDataTugCLI, start.DeviceCode)
						if token.AccessToken != "" || err == nil {
							t.Fatal("expired consent released authority or accepted follow-up")
						}
						if errors.Is(err, facade4oauth.ErrAuthorizationPending) {
							if phase == "commit" {
								t.Log("CONSENT_COMMIT_POLL immediate_poll_available=true qualification=AVAILABLE")
							}
						} else if phase == "commit" && status.Code(err) == codes.DeadlineExceeded {
							t.Log("CONSENT_COMMIT_POLL immediate_poll_available=false qualification=UNQUALIFIED")
						} else {
							t.Fatalf("negative-followup-unexpected-error: grpcCode=%d", firestoreConsentErrorCode(err))
						}
					} else {
						token, err := service.ExchangeDevice(readctx, const4oauth.ClientIDDataTugCLI, start.DeviceCode)
						if err != nil {
							t.Fatalf("positive-device-exchange: grpcCode=%d", firestoreConsentErrorCode(err))
						}
						digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
						if err != nil || token.CredentialFamily != sneatauth.ProductDelegationFamily || token.TokenType != "Bearer" || token.ExpiresIn <= 0 || token.Audience != const4oauth.ClientIDDataTugCLI {
							t.Fatal("positive-device-canonical-product-bearer-invalid")
						}
						consumed := new(dbo4oauth.DeviceAuthorization)
						if native.Get(readctx, record.NewRecordWithData(db.deviceKey, consumed)) != nil || consumed.Status != dbo4oauth.StatusConsumed || consumed.ConsumedAt == nil || consumed.CredentialDigest != digest || consumed.UserID != "uid" {
							t.Fatal("positive-device-source-not-committed-consumed")
						}
						committed, err := store.GetProductDelegation(readctx, digest)
						if err != nil {
							t.Fatalf("positive-device-committed-lookup: grpcCode=%d", firestoreConsentErrorCode(err))
						}
						if committed.Digest != digest || committed.Family != sneatauth.ProductDelegationFamily || committed.UserID != "uid" || committed.Issuer != "https://auth.sneat.co"+sneatauth.ProductDelegationPath || committed.FirebaseProject != "sneat-eur3-1" || committed.FirebaseTenant != "" || committed.ClientID != const4oauth.ClientIDDataTugCLI || committed.Audience != const4oauth.ClientIDDataTugCLI || committed.Product != "datatug" || committed.SourceID != db.deviceKey.ID || committed.ActiveAt(time.Now()) != nil {
							t.Fatal("positive-device-committed-credential-binding-invalid")
						}
						t.Log("CONSENT_POSITIVE_DEVICE committed_product_credential=true")
					}
				} else if db.codeKey != nil {
					exists, err := native.Exists(readctx, db.codeKey)
					if err != nil || exists != (phase == "positive") {
						t.Fatalf("fresh SDK authorization code existence wrong: exists=%t grpcCode=%d", exists, firestoreConsentErrorCode(err))
					}
				} else {
					t.Fatal("authorization code identity was not observed")
				}
			})
		}
	}
}
