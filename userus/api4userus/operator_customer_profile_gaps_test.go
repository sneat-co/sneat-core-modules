package api4userus

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

var errOperatorStore = errors.New("operator store failure")

// failingGetDB fails reads of chosen collections and reports each completed
// read of a user record through onUserRead.
type failingGetDB struct {
	dal.DB
	failCollection string
	onUserRead     func()
}

func (d *failingGetDB) Get(ctx context.Context, rec record.Record) error {
	if d.failCollection != "" && rec.Key().Collection() == d.failCollection {
		return errOperatorStore
	}
	err := d.DB.Get(ctx, rec)
	if rec.Key().Collection() == dbo4userus.UsersCollection && err == nil && d.onUserRead != nil {
		d.onUserRead()
	}
	return err
}

func seedOperatorTarget(t *testing.T, targetUID string) dal.DB {
	t.Helper()
	db, err := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	user := dbo4userus.NewUserEntry(targetUID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = briefs4contactus.ContactStatusActive
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.CreatedBy = "test"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	user.Data.Names = &person.NameFields{FullName: "Customer Example"}
	user.Data.Email = "customer@example.test"
	user.Data.CreatedAt = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	user.Data.Emails = map[string]*with.CommunicationChannelProps{
		"customer@example.test": {
			Type: "primary", Verified: true, AuthProvider: "password",
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: user.Data.CreatedAt},
				CreatedByField: with.CreatedByField{CreatedBy: "test"},
			},
		},
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	return db
}

func operatorRequest(t *testing.T, db dal.DB, target string) *httptest.ResponseRecorder {
	t.Helper()
	previous := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previous })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "operator-uid", Email: sneatauth.PlatformAdminEmail, EmailVerified: true, SignInProvider: sneatauth.SignInProviderGoogle}, nil
	}
	var handler http.HandlerFunc
	RegisterOperatorCustomerProfileRoute(extension.HTTPHandleFunc(func(_, _ string, h http.HandlerFunc) { handler = h }), "operator-uid")
	req := httptest.NewRequest(http.MethodGet, OperatorCustomerProfileRoute+"?userID="+target, nil)
	req = req.WithContext(facade.WithSneatDB(req.Context(), db))
	res := httptest.NewRecorder()
	handler(res, req)
	return res
}

func TestOperatorCustomerProfileRejectsMalformedTargetUID(t *testing.T) {
	db := seedOperatorTarget(t, "customer-uid")
	for _, target := range []string{"", "%20", "bad%20uid", "..%2Fcustomer"} {
		if res := operatorRequest(t, db, target); res.Code != http.StatusBadRequest {
			t.Errorf("target %q status = %d, want %d: %s", target, res.Code, http.StatusBadRequest, res.Body.String())
		}
	}
}

func TestOperatorCustomerProfileReportsStoreFailureWithoutLeakingIt(t *testing.T) {
	inner := seedOperatorTarget(t, "customer-uid")
	res := operatorRequest(t, &failingGetDB{DB: inner, failCollection: dbo4userus.UsersCollection}, "customer-uid")
	if res.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d: %s", res.Code, http.StatusInternalServerError, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "customer@example.test") {
		t.Fatalf("failure response leaked profile data: %s", res.Body.String())
	}
}

func TestReadOperatorCustomerProfileSurfacesDatabaseResolutionFailureAfterUserRead(t *testing.T) {
	inner := seedOperatorTarget(t, "customer-uid")
	userRead := false
	wrapped := &failingGetDB{DB: inner, onUserRead: func() { userRead = true }}
	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		if userRead {
			return nil, errOperatorStore
		}
		return wrapped, nil
	}), "operator-uid")
	profile, err := readOperatorCustomerProfile(ctx, "customer-uid")
	if !errors.Is(err, errOperatorStore) || len(profile.RegisteredApps) != 0 || profile.Email != "" {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
}

func TestReadOperatorCustomerProfileSurfacesRegistrationMarkerReadFailure(t *testing.T) {
	inner := seedOperatorTarget(t, "customer-uid")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(),
		&failingGetDB{DB: inner, failCollection: "user_app_registration_markers"}), "operator-uid")
	profile, err := readOperatorCustomerProfile(ctx, "customer-uid")
	if !errors.Is(err, errOperatorStore) || !strings.Contains(err.Error(), "failed to read profile registration state") || profile.Email != "" {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
}

func TestRegisterHttpRoutesForAppBindsOnlyCatalogApps(t *testing.T) {
	registered := map[string]bool{}
	handle := extension.HTTPHandleFunc(func(method, path string, _ http.HandlerFunc) { registered[method+" "+path] = true })
	if err := RegisterHttpRoutesForApp(handle, "not-a-catalog-app"); err == nil || !strings.Contains(err.Error(), "unknown trusted registration app") {
		t.Fatalf("unknown app accepted: %v", err)
	}
	if len(registered) != 0 {
		t.Fatalf("routes registered for a refused app: %v", registered)
	}
	if err := RegisterHttpRoutesForApp(handle, "datatug"); err != nil {
		t.Fatal(err)
	}
	if !registered["POST /v0/users/init_user_record"] || !registered["GET "+OperatorCustomerProfileRoute] {
		t.Fatalf("catalog app did not register its routes: %v", registered)
	}
}

// The handler only passes UIDs matching operatorUIDPattern, but the reader is
// also the last line of defence: a UID that cannot name a registration marker
// must fail the read instead of returning a profile without its apps.
func TestReadOperatorCustomerProfileRefusesUIDThatCannotNameMarkers(t *testing.T) {
	inner := seedOperatorTarget(t, " ")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), inner), "operator-uid")
	profile, err := readOperatorCustomerProfile(ctx, " ")
	if err == nil || !strings.Contains(err.Error(), "requires a user ID") || len(profile.RegisteredApps) != 0 {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
}
