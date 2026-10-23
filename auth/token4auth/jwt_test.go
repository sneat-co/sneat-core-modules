package token4auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestAuthenticateUsesTrustedVerifierAndPreservesClaims(t *testing.T) {
	previous := getVerifiedAuthToken
	t.Cleanup(func() { getVerifiedAuthToken = previous })
	getVerifiedAuthToken = func(_ *http.Request, required bool) (*sneatauth.Token, error) {
		if !required {
			t.Fatal("required authentication was not requested")
		}
		return &sneatauth.Token{UID: "firebase-user", Issuer: "https://securetoken.google.com/project", IsAdmin: true}, nil
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	info, parsed, err := Authenticate(w, r, true)
	if err != nil || parsed != nil || info.UserID != "firebase-user" || !info.IsAdmin || info.Issuer == "" {
		t.Fatalf("unexpected authentication result: info=%+v parsed=%v err=%v", info, parsed, err)
	}
}

func TestAuthenticateRejectsInvalidAndMissingRequiredCredentials(t *testing.T) {
	previous := getVerifiedAuthToken
	t.Cleanup(func() { getVerifiedAuthToken = previous })
	for _, tc := range []struct {
		name  string
		token *sneatauth.Token
		err   error
	}{
		{name: "invalid", err: errors.New("invalid Firebase token")},
		{name: "missing", token: nil},
		{name: "empty UID", token: &sneatauth.Token{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getVerifiedAuthToken = func(*http.Request, bool) (*sneatauth.Token, error) { return tc.token, tc.err }
			w := httptest.NewRecorder()
			_, _, err := Authenticate(w, httptest.NewRequest("GET", "/", nil), true)
			if err == nil || w.Code != 401 {
				t.Fatalf("expected 401 and error, got status=%d err=%v", w.Code, err)
			}
		})
	}
}

func TestAuthenticateDoesNotTreatQuerySecretAsVerifiedCredential(t *testing.T) {
	previous := getVerifiedAuthToken
	t.Cleanup(func() { getVerifiedAuthToken = previous })
	getVerifiedAuthToken = func(r *http.Request, required bool) (*sneatauth.Token, error) {
		if r.Header.Get("Authorization") == "" {
			return nil, ErrNoToken
		}
		return &sneatauth.Token{UID: "unexpected"}, nil
	}
	r := httptest.NewRequest("GET", "/?secret=custom-token-must-be-exchanged", nil)
	w := httptest.NewRecorder()
	if _, _, err := Authenticate(w, r, true); err == nil || w.Code != http.StatusUnauthorized {
		t.Fatalf("query secret gained access: status=%d err=%v", w.Code, err)
	}
}

func TestAuthenticateAllowsAbsentOptionalCredentialsButRejectsInvalid(t *testing.T) {
	previous := getVerifiedAuthToken
	t.Cleanup(func() { getVerifiedAuthToken = previous })
	getVerifiedAuthToken = func(*http.Request, bool) (*sneatauth.Token, error) { return nil, nil }
	w := httptest.NewRecorder()
	info, _, err := Authenticate(w, httptest.NewRequest("GET", "/", nil), false)
	if err != nil || info.UserID != "" {
		t.Fatalf("anonymous optional auth failed: info=%+v err=%v", info, err)
	}
	getVerifiedAuthToken = func(*http.Request, bool) (*sneatauth.Token, error) { return nil, errors.New("bad bearer") }
	if _, _, err = Authenticate(w, httptest.NewRequest("GET", "/", nil), false); err == nil {
		t.Fatal("invalid optional credential was accepted as anonymous")
	}
}

func TestBotToken(t *testing.T) {
	if got := GetBotIssuer("tg", "bot1"); got != "tg:bot1" {
		t.Fatalf("GetBotIssuer = %q, want tg:bot1", got)
	}

	origIssue := IssueAuthToken
	defer func() { IssueAuthToken = origIssue }()
	IssueAuthToken = func(ctx context.Context, userID, issuer string) (string, error) {
		return "tok-" + userID + "-" + issuer, nil
	}

	tok, err := IssueBotToken(context.Background(), "u1", "tg", "bot1")
	if err != nil || tok != "tok-u1-tg:bot1" {
		t.Fatalf("IssueBotToken = (%q, %v)", tok, err)
	}
}

func TestIssueTokenLegacy(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic from IssueTokenLegacy")
		}
	}()
	IssueTokenLegacy("u1", "iss1")
}

func TestGetVerifiedAuthToken(t *testing.T) {
	orig := apicore.GetAuthTokenFromHttpRequest
	defer func() { apicore.GetAuthTokenFromHttpRequest = orig }()

	// unconfigured verifier
	apicore.GetAuthTokenFromHttpRequest = nil
	r := httptest.NewRequest("GET", "/", nil)
	if _, err := getVerifiedAuthToken(r, true); err == nil {
		t.Fatal("expected error when GetAuthTokenFromHttpRequest is nil")
	}

	// configured verifier
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, required bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "user-123"}, nil
	}
	tok, err := getVerifiedAuthToken(r, true)
	if err != nil || tok.UID != "user-123" {
		t.Fatalf("unexpected token: %v, %v", tok, err)
	}
}
