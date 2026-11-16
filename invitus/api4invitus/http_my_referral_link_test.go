package api4invitus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func referralRoute(t *testing.T, mint MintReferralLink) http.HandlerFunc {
	t.Helper()
	routes := map[string]http.HandlerFunc{}
	register := func(method, path string, h http.HandlerFunc) { routes[method+" "+path] = h }
	SetReferralMint(nil)
	RegisterHttpRoutes(register)
	if _, ok := routes["POST /v0/invites/my_referral_link"]; ok {
		t.Fatal("no mint: no route")
	}
	SetReferralMint(mint)
	t.Cleanup(func() { SetReferralMint(nil) })
	RegisterHttpRoutes(register)
	h, ok := routes["POST /v0/invites/my_referral_link"]
	if !ok {
		t.Fatalf("routes = %v", routes)
	}
	prev := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = prev })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	return h
}

func postReferral(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v0/invites/my_referral_link", strings.NewReader(body))
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestMyReferralLink(t *testing.T) {
	var gotUser, gotProduct string
	h := referralRoute(t, func(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (string, error) {
		_ = remote()
		gotUser, gotProduct = ctx.User().GetUserID(), productID
		return "mi_code", nil
	})
	rr := postReferral(h, `{"productID":"askstage"}`)
	var resp MyReferralLinkResponse
	if rr.Code != http.StatusOK || json.NewDecoder(rr.Body).Decode(&resp) != nil || resp.Code != "mi_code" || gotUser != "u1" || gotProduct != "askstage" {
		t.Fatalf("status %d, resp %+v, user %q product %q", rr.Code, resp, gotUser, gotProduct)
	}
}

func TestMyReferralLink_Refusals(t *testing.T) {
	called := false
	h := referralRoute(t, func(facade.ContextWithUser, string, func() dbmodels.RemoteClientInfo) (string, error) {
		called = true
		return "", facade.ErrForbidden
	})
	for _, body := range []string{`{"productID":""}`, `{"productID":"` + strings.Repeat("a", MaxReferralProductIDLength+1) + `"}`} {
		if rr := postReferral(h, body); rr.Code != http.StatusBadRequest || called {
			t.Errorf("%s: status %d, mint called %v", body, rr.Code, called)
		}
	}
	if rr := postReferral(h, `{"productID":"askstage"}`); rr.Code != http.StatusForbidden || !called {
		t.Errorf("a mint refusal: status %d", rr.Code)
	}
}
