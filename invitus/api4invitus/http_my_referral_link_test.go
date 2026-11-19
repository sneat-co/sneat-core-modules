package api4invitus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"firebase.google.com/go/v4/auth"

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
		return &sneatauth.Token{UID: "u1", Original: &auth.Token{UID: "u1", Firebase: auth.FirebaseInfo{SignInProvider: "password"}}}, nil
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

func TestMyReferralLinkRequiresPersonalFirebaseAccount(t *testing.T) {
	called := false
	h := referralRoute(t, func(facade.ContextWithUser, string, func() dbmodels.RemoteClientInfo) (string, error) {
		called = true
		return "mi_private", nil
	})
	for _, tc := range []struct {
		name     string
		original any
		allowed  bool
	}{
		{"anonymous Firebase", &auth.Token{UID: "u1", Firebase: auth.FirebaseInfo{SignInProvider: "anonymous"}}, false},
		{"missing provider", &auth.Token{UID: "u1"}, false},
		{"different account", &auth.Token{UID: "other", Firebase: auth.FirebaseInfo{SignInProvider: "password"}}, false},
		{"unsupported original", "ordinary uid alone", false},
		{"no original", nil, false},
		{"typed nil", (*auth.Token)(nil), false},
		{"federated account", &auth.Token{UID: "u1", Firebase: auth.FirebaseInfo{SignInProvider: "google.com"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
				return &sneatauth.Token{UID: "u1", Original: tc.original}, nil
			}
			rr := postReferral(h, `{"productID":"askstage"}`)
			want := http.StatusForbidden
			if tc.allowed {
				want = http.StatusOK
			}
			if rr.Code != want || called != tc.allowed {
				t.Fatalf("status=%d, mint=%v", rr.Code, called)
			}
		})
	}
}

func TestFullReferralSignInRequiresVerifiedUID(t *testing.T) {
	if FullReferralSignIn(nil) || FullReferralSignIn(&sneatauth.Token{}) {
		t.Fatal("absent signed identity accepted")
	}
}
