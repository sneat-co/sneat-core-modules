// Copyright 2026 Sneat Co.

package sneat_core_modules

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/api4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/delaying"
	"github.com/strongo/strongoapp/person"
)

func TestCoreExtensionsComposesOperatorCustomerRouteOnce(t *testing.T) {
	const operatorUID = "operator-uid"
	t.Setenv(OperatorUIDsConfigEnv, operatorUID)
	configs := CoreExtensions()

	db := sneatcoretesting.NewMemoryDB()
	const customerUID = "customer-uid"
	customer := dbo4userus.NewUserEntry(customerUID)
	customer.Data.Type = briefs4contactus.ContactTypePerson
	customer.Data.Status = briefs4contactus.ContactStatusActive
	customer.Data.Gender = "unknown"
	customer.Data.AgeGroup = "unknown"
	customer.Data.CreatedBy = "test"
	customer.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	customer.Data.Names = &person.NameFields{FullName: "Customer Example"}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, customer.Record)
	}); err != nil {
		t.Fatal(err)
	}

	var handler http.HandlerFunc
	routeRegistrations := 0
	for _, config := range configs {
		config.Register(extension.NewModuleRegistrationArgs(
			func(method, path string, route http.HandlerFunc) {
				if method == http.MethodGet && path == api4userus.OperatorCustomerProfileRoute {
					routeRegistrations++
					handler = route
				}
			},
			func(string, any) delaying.Delayer { return nil },
		))
	}
	if routeRegistrations != 1 || handler == nil {
		t.Fatalf("operator customer route registrations = %d, handler=%v; want exactly one", routeRegistrations, handler != nil)
	}

	previousAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previousAuth })
	request := func(callerUID string, authenticated bool) *httptest.ResponseRecorder {
		t.Helper()
		apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
			if !authenticated {
				return nil, nil
			}
			return &sneatauth.Token{UID: callerUID}, nil
		}
		req := httptest.NewRequest(http.MethodGet, api4userus.OperatorCustomerProfileRoute+"?userID="+customerUID, nil)
		req = req.WithContext(facade.WithSneatDB(req.Context(), db))
		res := httptest.NewRecorder()
		handler(res, req)
		return res
	}

	if got := request(operatorUID, false); got.Code != http.StatusUnauthorized {
		t.Errorf("anonymous operator request status = %d, want %d", got.Code, http.StatusUnauthorized)
	}
	if got := request("other-user", true); got.Code != http.StatusForbidden {
		t.Errorf("non-operator request status = %d, want %d", got.Code, http.StatusForbidden)
	}
	if got := request(operatorUID, true); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "Customer Example") {
		t.Errorf("allowlisted operator response status=%d body=%s", got.Code, got.Body.String())
	}
}

func TestCoreExtensionsWithEmptyOperatorConfigurationDeniesProfile(t *testing.T) {
	t.Setenv(OperatorUIDsConfigEnv, "")
	configs := CoreExtensions()
	var handler http.HandlerFunc
	for _, config := range configs {
		config.Register(extension.NewModuleRegistrationArgs(
			func(method, path string, route http.HandlerFunc) {
				if method == http.MethodGet && path == api4userus.OperatorCustomerProfileRoute {
					handler = route
				}
			},
			func(string, any) delaying.Delayer { return nil },
		))
	}
	if handler == nil {
		t.Fatal("core composition did not register operator customer route")
	}
	previousAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previousAuth })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "operator-uid"}, nil
	}
	req := httptest.NewRequest(http.MethodGet, api4userus.OperatorCustomerProfileRoute+"?userID=customer-uid", nil)
	res := httptest.NewRecorder()
	handler(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("empty operator configuration status = %d, want %d", res.Code, http.StatusForbidden)
	}
}
