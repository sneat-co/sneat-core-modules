package api4userus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"firebase.google.com/go/v4/auth"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCurrencySessionRequiresNativeSelf(t *testing.T) {
	const owner = "actor"
	require.ErrorIs(t, requireNativeCurrencySession(nil), facade.ErrUnauthorized)
	require.ErrorIs(t, requireNativeCurrencySession(facade.NewContextWithUserID(t.Context(), owner)), facade.ErrUnauthorized)
	for _, test := range []struct {
		provider string
		claims   map[string]any
		err      error
	}{
		{provider: "password"},
		{provider: "google.com"},
		{provider: "google.com", claims: map[string]any{"auth_grant_id": "delegated"}, err: facade.ErrForbidden},
		{provider: "anonymous", err: facade.ErrForbidden},
		{provider: "custom", err: facade.ErrForbidden},
	} {
		firebase := &auth.Token{UID: owner, Firebase: auth.FirebaseInfo{SignInProvider: test.provider}, Claims: test.claims}
		base := sneatauth.NewContextWithAuthToken(t.Context(), &sneatauth.Token{UID: owner, Original: firebase})
		err := requireNativeCurrencySession(facade.NewContextWithUserID(base, owner))
		require.ErrorIs(t, err, test.err)
		require.ErrorIs(t, requireNativeCurrencySession(facade.NewContextWithUserID(base, "other")), facade.ErrUnauthorized)
	}
	base := sneatauth.NewContextWithAuthToken(t.Context(), &sneatauth.Token{UID: owner})
	require.ErrorIs(t, requireNativeCurrencySession(facade.NewContextWithUserID(base, owner)), facade.ErrForbidden)
}

func TestCurrencyPreferenceRoutesUseAuthenticatedAccount(t *testing.T) {
	const owner = "actor"
	base, db := sneatcoretesting.ContextWithMemoryDB(t.Context())
	user := dbo4userus.NewUserEntry(owner)
	user.Data.Status = dbmodels.StatusActive
	user.Data.CountryID = "BR"
	require.NoError(t, db.RunReadwriteTransaction(base, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return dal.WithoutValidation(tx).Set(ctx, user.Record)
	}))
	previousVerify := apicore.VerifyRequestAndCreateUserContext
	t.Cleanup(func() { apicore.VerifyRequestAndCreateUserContext = previousVerify })
	var provider string
	var authError error
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, _ *http.Request, _ verify.RequestOptions) (facade.ContextWithUser, error) {
		if authError != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return nil, authError
		}
		firebase := &auth.Token{UID: owner, Firebase: auth.FirebaseInfo{SignInProvider: provider}}
		authCtx := sneatauth.NewContextWithAuthToken(base, &sneatauth.Token{UID: owner, Original: firebase})
		return facade.NewContextWithUserID(authCtx, owner), nil
	}
	mux := http.NewServeMux()
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) { mux.HandleFunc(method+" "+path, handler) })
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v0/users/primary_currency", nil))
		return w
	}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/users/set_primary_currency", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(w, r)
		return w
	}
	const choice = `{"userID":"actor","expectedRevision":"0","currency":"BRL"}`
	authError = facade.ErrUnauthorized
	require.Equal(t, http.StatusUnauthorized, get().Code)
	authError, provider = nil, "custom"
	require.Equal(t, http.StatusForbidden, get().Code)
	require.Equal(t, http.StatusForbidden, post(choice).Code)
	provider = "password"
	initial := get()
	require.Equal(t, http.StatusOK, initial.Code, initial.Body.String())
	require.Equal(t, "no-store", initial.Header().Get("Cache-Control"))
	var view dto4userus.CurrencyPreference
	require.NoError(t, json.Unmarshal(initial.Body.Bytes(), &view))
	require.Equal(t, owner, view.UserID)
	require.Equal(t, "0", view.Revision)
	require.EqualValues(t, "BRL", view.SuggestedCurrency)
	require.Equal(t, http.StatusUnauthorized, post(strings.Replace(choice, owner, "other", 1)).Code)
	saved := post(choice)
	require.Equal(t, http.StatusNoContent, saved.Code, saved.Body.String())
	updated := get()
	require.NoError(t, json.Unmarshal(updated.Body.Bytes(), &view))
	require.Equal(t, "1", view.Revision)
	require.EqualValues(t, "BRL", view.PrimaryCurrency)
}
