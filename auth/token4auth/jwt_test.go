package token4auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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

//func TestIssueTokenLegacy(t *testing.T) {
//	token := IssueTokenLegacy("123", "unit-test")
//	if token == "" {
//		t.Error("Token is empty")
//	}
//	parts := strings.Split(token, ".")
//	const expected = 2
//	if len(parts) != expected {
//		t.Errorf("Unexpected number of token parts: expected %d, got %d, token: %v", expected, len(parts), token)
//	}
//}
