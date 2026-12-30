package api4userus

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/userus/facade4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestRegisterHttpRoutes(t *testing.T) {
	registered := make(map[string]http.HandlerFunc)
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) {
		registered[path] = handler
	})
	if len(registered) != 7 {
		t.Fatalf("expected 7 registered routes, got %d", len(registered))
	}
	for _, path := range []string{OperatorCustomerProfileRoute, "/v0/users/primary_currency", "/v0/users/set_primary_currency"} {
		if _, ok := registered[path]; !ok {
			t.Fatalf("expected %s to be registered", path)
		}
	}

	// Call empty stubs
	httpLinkAuthAccount(nil, nil)
	httpUnlinkAuthAccount(nil, nil)
}

func TestHttpSetUserCountry(t *testing.T) {
	origVerify := apicore.VerifyAuthenticatedRequestAndDecodeBody
	defer func() { apicore.VerifyAuthenticatedRequestAndDecodeBody = origVerify }()

	apicore.VerifyAuthenticatedRequestAndDecodeBody = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions, request facade.Request) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}

	origSet := setUserCountry
	defer func() { setUserCountry = origSet }()
	called := false
	setUserCountry = func(ctx facade.ContextWithUser, request facade4userus.SetUserCountryRequest) error {
		called = true
		return nil
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v0/users/set_user_country", nil)
	httpSetUserCountry(w, r)
	if !called {
		t.Fatal("expected setUserCountry to be called")
	}
}
