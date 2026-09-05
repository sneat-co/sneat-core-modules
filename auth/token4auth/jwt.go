package token4auth

import (
	"errors"
	"net/http"

	"github.com/golang-jwt/jwt/v5"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

const SecretPrefix = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9."

func IssueTokenLegacy(string, string) string { panic("legacy code") }

type AuthInfo struct {
	UserID  string
	IsAdmin bool
	Issuer  string
}

var ErrNoToken = errors.New("no authorization token")

var getVerifiedAuthToken = func(r *http.Request, required bool) (*sneatauth.Token, error) {
	if apicore.GetAuthTokenFromHttpRequest == nil {
		return nil, errors.New("authentication verifier is not configured")
	}
	return apicore.GetAuthTokenFromHttpRequest(r, required)
}

// Authenticate delegates signature and claim verification to the host's
// configured apicore boundary. Sneat Go wires that boundary to Firebase Admin.
// The jwt.Token result remains only for source compatibility with old callers.
func Authenticate(w http.ResponseWriter, r *http.Request, required bool) (AuthInfo, *jwt.Token, error) {
	verified, err := getVerifiedAuthToken(r, required)
	if err != nil {
		writeUnauthorized(w, err)
		return AuthInfo{}, nil, err
	}
	if verified == nil || verified.UID == "" {
		if !required && verified == nil {
			return AuthInfo{}, nil, nil
		}
		writeUnauthorized(w, ErrNoToken)
		return AuthInfo{}, nil, ErrNoToken
	}
	return AuthInfo{UserID: verified.UID, Issuer: verified.Issuer, IsAdmin: verified.IsAdmin}, nil, nil
}

func writeUnauthorized(w http.ResponseWriter, err error) {
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(err.Error()))
}

type SneatClaims struct {
	jwt.RegisteredClaims
	Admin bool `json:"admin"`
}
