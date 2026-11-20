package api4userus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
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

func TestRegistrationAndOperatorRoutesAreOptInCompositionAndCatalogBound(t *testing.T) {
	registered := map[string]bool{}
	handle := extension.HTTPHandleFunc(func(method, path string, handler http.HandlerFunc) {
		if handler == nil {
			t.Fatalf("nil handler for %s %s", method, path)
		}
		registered[method+" "+path] = true
	})
	if err := RegisterHttpRoutesWithOptions(handle, "datatug", ""); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"POST /v0/users/init_user_record",
		"GET " + OperatorCustomerProfileRoute,
	} {
		if !registered[route] {
			t.Errorf("composition did not register %s", route)
		}
	}
	if err := RegisterHttpRoutesWithOptions(handle, "not-a-catalog-app", "operator-1"); err == nil {
		t.Fatal("unknown host-bound app ID was accepted")
	}
}

func TestInitUserRecordRequestAcceptsOnlyClosedAppIDs(t *testing.T) {
	for _, appID := range []string{"sneat", "datatug"} {
		if err := (&dto4userus.InitUserRecordRequest{AppID: appID}).Validate(); err != nil {
			t.Errorf("known app %q rejected: %v", appID, err)
		}
	}
	if err := (&dto4userus.InitUserRecordRequest{AppID: "caller-chosen-label"}).Validate(); err == nil {
		t.Fatal("free-form app label was accepted")
	}
}

func TestReadOperatorCustomerProfileReturnsOnlyProjectionAndRegisteredApps(t *testing.T) {
	db, protectErr := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if protectErr != nil {
		t.Fatal(protectErr)
	}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "operator-uid")
	const targetUID = "customer-uid"
	user := dbo4userus.NewUserEntry(targetUID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = briefs4contactus.ContactStatusActive
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.Names = &person.NameFields{FullName: "Customer Example"}
	user.Data.Email = "customer@example.test"
	user.Data.EmailVerified = true
	user.Data.CreatedBy = "test"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	user.Data.Emails = map[string]*with.CommunicationChannelProps{
		"customer@example.test": {
			Type: "primary", Verified: true, AuthProvider: "password",
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)},
				CreatedByField: with.CreatedByField{CreatedBy: "test"},
			},
		},
	}
	user.Data.CreatedAt = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if _, _, err := facade4auth.RecordUserAppRegistrationTx(ctx, tx, targetUID, "sneat", time.Now()); err != nil {
			return err
		}
		return tx.Insert(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	profile, err := readOperatorCustomerProfile(ctx, targetUID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.FullName != "Customer Example" || profile.Email != "customer@example.test" || !profile.EmailVerified || len(profile.RegisteredApps) != 1 || profile.RegisteredApps[0].ID != "sneat" {
		t.Fatalf("profile projection = %+v", profile)
	}
	encoded, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"customer-uid", "operator-uid", "phone", "accessToken", "password"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("profile projection contains %q: %s", forbidden, encoded)
		}
	}
	markerID, _ := facade4auth.RegistrationMarkerID(targetUID, "sneat")
	marker := record.NewRecordWithData(facade4auth.RegistrationMarkerKey(markerID), &struct{}{})
	if err := db.Get(context.Background(), marker); err != nil {
		t.Fatalf("registration marker not found after projection: %v", err)
	}
}

func TestOperatorCustomerProfileHandlerEnforcesPlatformAdminRule(t *testing.T) {
	previousAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previousAuth })
	db, protectErr := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if protectErr != nil {
		t.Fatal(protectErr)
	}
	const operatorUID = "operator-uid"
	const targetUID = "customer-uid"
	user := dbo4userus.NewUserEntry(targetUID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = briefs4contactus.ContactStatusActive
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.CreatedBy = "test"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	user.Data.Names = &person.NameFields{FullName: "Customer Example"}
	user.Data.Email = "customer@example.test"
	user.Data.EmailVerified = true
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
		if _, _, err := facade4auth.RecordUserAppRegistrationTx(ctx, tx, targetUID, "datatug", time.Now()); err != nil {
			return err
		}
		return tx.Insert(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	handlerFor := func(config string) http.HandlerFunc {
		var handler http.HandlerFunc
		RegisterOperatorCustomerProfileRoute(func(method, path string, got http.HandlerFunc) {
			if method != http.MethodGet || path != OperatorCustomerProfileRoute {
				t.Fatalf("unexpected route %s %s", method, path)
			}
			handler = got
		}, config)
		return handler
	}
	request := func(handler http.HandlerFunc, caller *sneatauth.Token, target string) *httptest.ResponseRecorder {
		t.Helper()
		apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
			return caller, nil
		}
		req := httptest.NewRequest(http.MethodGet, OperatorCustomerProfileRoute+"?userID="+target, nil)
		req = req.WithContext(facade.WithSneatDB(req.Context(), db))
		res := httptest.NewRecorder()
		handler(res, req)
		return res
	}
	admin := func(mutate func(*sneatauth.Token)) *sneatauth.Token {
		token := &sneatauth.Token{UID: operatorUID, Email: sneatauth.PlatformAdminEmail, EmailVerified: true, SignInProvider: sneatauth.SignInProviderGoogle}
		if mutate != nil {
			mutate(token)
		}
		return token
	}
	// The UID argument is ignored: listing the caller's UID grants nothing.
	handler := handlerFor(operatorUID)
	if res := request(handler, nil, targetUID); res.Code != http.StatusUnauthorized {
		t.Errorf("anonymous request status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
	for name, caller := range map[string]*sneatauth.Token{
		"customer self":          {UID: targetUID, Email: "customer@example.test", EmailVerified: true, SignInProvider: sneatauth.SignInProviderGoogle},
		"retired allow-list UID": {UID: operatorUID},
		"unverified admin email": admin(func(t *sneatauth.Token) { t.EmailVerified = false }),
		"password sign-in":       admin(func(t *sneatauth.Token) { t.SignInProvider = "password" }),
		"microsoft sign-in":      admin(func(t *sneatauth.Token) { t.SignInProvider = "microsoft.com" }),
		"former gmail admin":     admin(func(t *sneatauth.Token) { t.Email = "alexander.trakhimenok@gmail.com" }),
	} {
		for _, target := range []string{targetUID, operatorUID} {
			if res := request(handler, caller, target); res.Code != http.StatusForbidden {
				t.Errorf("%s target=%q status=%d, want %d", name, target, res.Code, http.StatusForbidden)
			}
		}
	}
	if res := request(handler, admin(nil), "missing-customer"); res.Code != http.StatusNotFound {
		t.Errorf("authorized missing target status = %d, want %d", res.Code, http.StatusNotFound)
	}
	if res := request(handler, admin(nil), "bad%20uid"); res.Code != http.StatusBadRequest {
		t.Errorf("authorized malformed target status = %d, want %d", res.Code, http.StatusBadRequest)
	}
	res := request(handlerFor(""), admin(nil), targetUID)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Customer Example") || !strings.Contains(res.Body.String(), "DataTug.app") {
		t.Errorf("platform admin response status=%d body=%s", res.Code, res.Body.String())
	}
}
