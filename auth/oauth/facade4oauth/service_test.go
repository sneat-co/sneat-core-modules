// Copyright 2026 Sneat.app

package facade4oauth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type testIssuer struct {
	userID string
	claims map[string]any
}

func (v *testIssuer) IssueCustomToken(_ context.Context, userID string, claims map[string]any) (string, error) {
	v.userID, v.claims = userID, claims
	return "firebase-custom-token", nil
}

type testVerifier struct{ identity facade4oauth.VerifiedIdentity }

func (v *testVerifier) VerifyIDToken(context.Context, string) (facade4oauth.VerifiedIdentity, error) {
	return v.identity, nil
}

func TestDeviceJourneyIssuesScopedFirebaseBootstrapAndRevokes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, time.September, 19, 12, 0, 0, 0, time.UTC)
	store, err := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	issuer := new(testIssuer)
	verifier := new(testVerifier)
	service, err := facade4oauth.NewService(store, issuer, verifier, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := service.StartDevice(ctx, facade4oauth.DeviceStartRequest{
		ClientID: const4oauth.ClientIDSneatCLI,
		Device:   dbo4oauth.DeviceInfo{Name: "Alex's Mac", OS: "darwin", Arch: "arm64", ClientVersion: "1.2.3"},
	})
	if err != nil || started.DeviceCode == "" || started.UserCode == "" || started.VerificationURI != "https://auth.sneat.co/device" {
		t.Fatalf("start = %+v, %v", started, err)
	}
	if want := "https://auth.sneat.co/device#code=" + url.QueryEscape(started.UserCode); started.VerificationURIComplete != want {
		t.Fatalf("VerificationURIComplete = %q, want %q", started.VerificationURIComplete, want)
	}
	if strings.Contains(started.VerificationURIComplete, "?") {
		t.Fatalf("VerificationURIComplete must carry the user code in the URL fragment, not the query string: %q", started.VerificationURIComplete)
	}
	preview, err := service.PreviewDevice(ctx, started.UserCode)
	if err != nil || preview.Client.ID != const4oauth.ClientIDSneatCLI || preview.Device.OS != "darwin" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if _, err = service.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, started.DeviceCode); !errors.Is(err, facade4oauth.ErrAuthorizationPending) {
		t.Fatalf("pending exchange = %v", err)
	}
	now = now.Add(5 * time.Second)
	if err = service.DecideDevice(ctx, started.UserCode, "firebase-uid", true); err != nil {
		t.Fatal(err)
	}
	response, err := service.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, started.DeviceCode)
	if err != nil || response.AccessToken != "firebase-custom-token" || response.TokenType != const4oauth.FirebaseTokenType || response.Audience != const4oauth.ClientIDSneatCLI || response.ExpiresIn != 3600 {
		t.Fatalf("exchange = %+v, %v", response, err)
	}
	if issuer.userID != "firebase-uid" || issuer.claims["auth_client_id"] != const4oauth.ClientIDSneatCLI {
		t.Fatalf("issuer = %q, %+v", issuer.userID, issuer.claims)
	}
	grantID, _ := issuer.claims["auth_grant_id"].(string)
	verifier.identity = facade4oauth.VerifiedIdentity{
		UserID: "firebase-uid", ClientID: const4oauth.ClientIDSneatCLI, Audience: const4oauth.ClientIDSneatCLI,
		Product: "sneat", Scopes: []string{"openid", "profile", "sneat:spaces:read", "sneat:spaces:write"}, GrantID: grantID,
	}
	info, err := service.UserInfo(ctx, "firebase-id-token")
	if err != nil || info.Subject != "firebase-uid" || info.Audience != const4oauth.ClientIDSneatCLI {
		t.Fatalf("userinfo = %+v, %v", info, err)
	}
	if err = service.Revoke(ctx, "firebase-id-token", const4oauth.ClientIDSneatCLI); err != nil {
		t.Fatal(err)
	}
	if _, err = service.UserInfo(ctx, "firebase-id-token"); !errors.Is(err, facade4oauth.ErrRevoked) {
		t.Fatalf("revoked userinfo = %v", err)
	}
	if _, err = service.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, started.DeviceCode); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("device code replay = %v", err)
	}
}

func TestWebAuthorizationCodeRequiresExactRedirectAndPKCE(t *testing.T) {
	now := time.Date(2026, time.September, 19, 13, 0, 0, 0, time.UTC)
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	issuer := new(testIssuer)
	service, err := facade4oauth.NewService(store, issuer, new(testVerifier), facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	sum := sha256.Sum256([]byte(verifier))
	request := facade4oauth.AuthorizeRequest{
		ClientID: const4oauth.ClientIDDataTugWeb, RedirectURI: "https://datatug.app/auth/callback",
		State: "browser-state", CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), CodeChallengeMethod: "S256",
	}
	if _, err = service.PreviewAuthorize(facade4oauth.AuthorizeRequest{
		ClientID: request.ClientID, RedirectURI: "https://evil.example/callback", State: request.State,
		CodeChallenge: request.CodeChallenge, CodeChallengeMethod: request.CodeChallengeMethod,
	}); !errors.Is(err, facade4oauth.ErrInvalidRedirectURI) {
		t.Fatalf("off-domain redirect = %v", err)
	}
	authorized, err := service.Authorize(context.Background(), "firebase-uid", request)
	if err != nil || authorized.Code == "" || authorized.State != request.State {
		t.Fatalf("authorize = %+v, %v", authorized, err)
	}
	response, err := service.ExchangeAuthorizationCode(context.Background(), request.ClientID, authorized.Code, request.RedirectURI, verifier)
	if err != nil || response.Audience != request.ClientID || response.TokenType != const4oauth.FirebaseTokenType {
		t.Fatalf("exchange = %+v, %v", response, err)
	}
	if _, err = service.ExchangeAuthorizationCode(context.Background(), request.ClientID, authorized.Code, request.RedirectURI, verifier); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("authorization code replay = %v", err)
	}
}

func TestWebAuthorizationCodeRejectsInvalidVerifierSyntax(t *testing.T) {
	now := time.Date(2026, time.September, 19, 13, 0, 0, 0, time.UTC)
	for _, verifier := range []string{
		"short",
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~!",
		strings.Repeat("a", 129),
	} {
		t.Run(verifier[:min(len(verifier), 12)], func(t *testing.T) {
			store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
			service, err := facade4oauth.NewService(store, new(testIssuer), new(testVerifier), facade4oauth.Config{
				Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: func() time.Time { return now },
			})
			if err != nil {
				t.Fatal(err)
			}
			validVerifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
			sum := sha256.Sum256([]byte(validVerifier))
			request := facade4oauth.AuthorizeRequest{
				ClientID: const4oauth.ClientIDSneatWeb, RedirectURI: "https://sneat.app/auth/callback", State: "state",
				CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), CodeChallengeMethod: "S256",
			}
			authorized, err := service.Authorize(context.Background(), "uid", request)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = service.ExchangeAuthorizationCode(context.Background(), request.ClientID, authorized.Code, request.RedirectURI, verifier); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
				t.Fatalf("verifier=%q err=%v", verifier, err)
			}
		})
	}
}

func TestNewServiceRejectsNonOriginPublicURLs(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	for _, origin := range []string{
		"https://user@auth.sneat.co", "https://auth.sneat.co?x=1", "https://auth.sneat.co#fragment", "https://auth.sneat.co/path",
	} {
		if _, err := facade4oauth.NewService(store, new(testIssuer), new(testVerifier), facade4oauth.Config{
			Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: origin,
		}); err == nil {
			t.Fatalf("origin %q accepted", origin)
		}
	}
}
