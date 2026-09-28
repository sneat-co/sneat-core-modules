package facade4oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
)

type mockStore struct {
	createDeviceAuthFunc    func(ctx context.Context, authorizationID, userCodeHash string, authorization dbo4oauth.DeviceAuthorization, ref dbo4oauth.UserCodeRef) error
	getDeviceAuthByUserCode func(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error)
	decideDeviceAuthFunc    func(ctx context.Context, authorizationID, userID string, approve bool, now time.Time) error
	prepareDeviceExFunc     func(ctx context.Context, authorizationID, clientID string, now time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error)
	consumeDeviceAuthFunc   func(ctx context.Context, authorizationID, clientID string, now time.Time) error
	putAuthCodeFunc         func(ctx context.Context, codeID string, code dbo4oauth.AuthorizationCode) error
	getAuthCodeFunc         func(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error)
	consumeAuthCodeFunc     func(ctx context.Context, codeID string, now time.Time) error
	isGrantActiveFunc       func(ctx context.Context, grantID, userID string, now time.Time) error
	revokeGrantFunc         func(ctx context.Context, grantID, userID string, now time.Time) error
}

func (m *mockStore) CreateDeviceAuthorization(ctx context.Context, authorizationID, userCodeHash string, authorization dbo4oauth.DeviceAuthorization, ref dbo4oauth.UserCodeRef) error {
	if m.createDeviceAuthFunc != nil {
		return m.createDeviceAuthFunc(ctx, authorizationID, userCodeHash, authorization, ref)
	}
	return nil
}

func (m *mockStore) GetDeviceAuthorizationByUserCode(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error) {
	if m.getDeviceAuthByUserCode != nil {
		return m.getDeviceAuthByUserCode(ctx, userCodeHash)
	}
	return "", dbo4oauth.DeviceAuthorization{}, nil
}

func (m *mockStore) DecideDeviceAuthorization(ctx context.Context, authorizationID, userID string, approve bool, now time.Time) error {
	if m.decideDeviceAuthFunc != nil {
		return m.decideDeviceAuthFunc(ctx, authorizationID, userID, approve, now)
	}
	return nil
}

func (m *mockStore) PrepareDeviceExchange(ctx context.Context, authorizationID, clientID string, now time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error) {
	if m.prepareDeviceExFunc != nil {
		return m.prepareDeviceExFunc(ctx, authorizationID, clientID, now)
	}
	return dbo4oauth.DeviceAuthorization{}, DeviceExchangeReady, nil
}

func (m *mockStore) ConsumeDeviceAuthorization(ctx context.Context, authorizationID, clientID string, now time.Time) error {
	if m.consumeDeviceAuthFunc != nil {
		return m.consumeDeviceAuthFunc(ctx, authorizationID, clientID, now)
	}
	return nil
}

func (m *mockStore) PutAuthorizationCode(ctx context.Context, codeID string, code dbo4oauth.AuthorizationCode) error {
	if m.putAuthCodeFunc != nil {
		return m.putAuthCodeFunc(ctx, codeID, code)
	}
	return nil
}

func (m *mockStore) GetAuthorizationCode(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error) {
	if m.getAuthCodeFunc != nil {
		return m.getAuthCodeFunc(ctx, codeID)
	}
	return dbo4oauth.AuthorizationCode{}, nil
}

func (m *mockStore) ConsumeAuthorizationCode(ctx context.Context, codeID string, now time.Time) error {
	if m.consumeAuthCodeFunc != nil {
		return m.consumeAuthCodeFunc(ctx, codeID, now)
	}
	return nil
}

func (m *mockStore) IsGrantActive(ctx context.Context, grantID, userID string, now time.Time) error {
	if m.isGrantActiveFunc != nil {
		return m.isGrantActiveFunc(ctx, grantID, userID, now)
	}
	return nil
}

func (m *mockStore) RevokeGrant(ctx context.Context, grantID, userID string, now time.Time) error {
	if m.revokeGrantFunc != nil {
		return m.revokeGrantFunc(ctx, grantID, userID, now)
	}
	return nil
}

type mockIssuer struct {
	issueFunc func(ctx context.Context, userID string, claims map[string]any) (string, error)
}

func (m *mockIssuer) IssueCustomToken(ctx context.Context, userID string, claims map[string]any) (string, error) {
	if m.issueFunc != nil {
		return m.issueFunc(ctx, userID, claims)
	}
	return "mock-token", nil
}

type mockVerifier struct {
	verifyFunc func(ctx context.Context, rawToken string) (VerifiedIdentity, error)
}

func (m *mockVerifier) VerifyIDToken(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
	if m.verifyFunc != nil {
		return m.verifyFunc(ctx, rawToken)
	}
	return VerifiedIdentity{}, nil
}

func validConfig() Config {
	return Config{
		Pepper:       []byte("0123456789abcdef0123456789abcdef"),
		PublicOrigin: "https://auth.sneat.co",
	}
}

func TestNewService_Validation(t *testing.T) {
	store := &mockStore{}
	issuer := &mockIssuer{}
	verifier := &mockVerifier{}

	if _, err := NewService(nil, issuer, verifier, validConfig()); err == nil {
		t.Fatal("expected error on nil store")
	}
	if _, err := NewService(store, nil, verifier, validConfig()); err == nil {
		t.Fatal("expected error on nil issuer")
	}
	if _, err := NewService(store, issuer, nil, validConfig()); err == nil {
		t.Fatal("expected error on nil verifier")
	}

	badPepperCfg := validConfig()
	badPepperCfg.Pepper = []byte("short")
	if _, err := NewService(store, issuer, verifier, badPepperCfg); err == nil {
		t.Fatal("expected error on short pepper")
	}

	noNowCfg := validConfig()
	noNowCfg.Now = nil
	svc, err := NewService(store, issuer, verifier, noNowCfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if svc.config.Now == nil {
		t.Fatal("expected default Now func")
	}
}

func TestStartDevice_Branches(t *testing.T) {
	store := &mockStore{}
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Device validation failure
	_, err = svc.StartDevice(ctx, DeviceStartRequest{
		ClientID: const4oauth.ClientIDSneatCLI,
		Device:   dbo4oauth.DeviceInfo{Name: "bad\nname"},
	})
	if !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// Client validation failure
	_, err = svc.StartDevice(ctx, DeviceStartRequest{
		ClientID: "unknown-client",
	})
	if !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("expected ErrInvalidClient, got %v", err)
	}

	// Random token failure
	origRand := randRead
	defer func() { randRead = origRand }()

	callCount := 0
	randRead = func(b []byte) (int, error) {
		return 0, io.ErrUnexpectedEOF
	}
	_, err = svc.StartDevice(ctx, DeviceStartRequest{
		ClientID: const4oauth.ClientIDSneatCLI,
	})
	if err == nil || !strings.Contains(err.Error(), "generate OAuth secret") {
		t.Fatalf("expected secret error, got %v", err)
	}

	// Random user code failure
	randRead = func(b []byte) (int, error) {
		callCount++
		if callCount > 1 {
			return 0, io.ErrUnexpectedEOF
		}
		return origRand(b)
	}
	_, err = svc.StartDevice(ctx, DeviceStartRequest{
		ClientID: const4oauth.ClientIDSneatCLI,
	})
	if err == nil || !strings.Contains(err.Error(), "generate OAuth user code") {
		t.Fatalf("expected user code error, got %v", err)
	}

	// Store error
	randRead = origRand
	store.createDeviceAuthFunc = func(ctx context.Context, authorizationID, userCodeHash string, authorization dbo4oauth.DeviceAuthorization, ref dbo4oauth.UserCodeRef) error {
		return errors.New("db fail")
	}
	_, err = svc.StartDevice(ctx, DeviceStartRequest{
		ClientID: const4oauth.ClientIDSneatCLI,
	})
	if err == nil || err.Error() != "db fail" {
		t.Fatalf("expected db fail, got %v", err)
	}
}

func TestPreviewDevice_Branches(t *testing.T) {
	store := &mockStore{}
	now := time.Now().UTC()
	cfg := validConfig()
	cfg.Now = func() time.Time { return now }
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Store error
	store.getDeviceAuthByUserCode = func(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error) {
		return "", dbo4oauth.DeviceAuthorization{}, errors.New("not found")
	}
	if _, err = svc.PreviewDevice(ctx, "ABCD-1234"); err == nil || err.Error() != "not found" {
		t.Fatalf("expected not found, got %v", err)
	}

	// Expired
	store.getDeviceAuthByUserCode = func(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error) {
		return "id", dbo4oauth.DeviceAuthorization{
			ExpiresAt: now.Add(-time.Minute),
		}, nil
	}
	if _, err = svc.PreviewDevice(ctx, "ABCD-1234"); !errors.Is(err, ErrExpired) {
		t.Fatalf("expected ErrExpired, got %v", err)
	}

	// Unknown client in auth record
	store.getDeviceAuthByUserCode = func(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error) {
		return "id", dbo4oauth.DeviceAuthorization{
			ClientID:  "invalid-client",
			ExpiresAt: now.Add(time.Hour),
		}, nil
	}
	if _, err = svc.PreviewDevice(ctx, "ABCD-1234"); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("expected ErrInvalidClient, got %v", err)
	}
}

func TestDecideDevice_Branches(t *testing.T) {
	store := &mockStore{}
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Empty userID
	if err = svc.DecideDevice(ctx, "ABCD-1234", "  ", true); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// Store error on lookup
	store.getDeviceAuthByUserCode = func(ctx context.Context, userCodeHash string) (string, dbo4oauth.DeviceAuthorization, error) {
		return "", dbo4oauth.DeviceAuthorization{}, errors.New("lookup error")
	}
	if err = svc.DecideDevice(ctx, "ABCD-1234", "u1", true); err == nil || err.Error() != "lookup error" {
		t.Fatalf("expected lookup error, got %v", err)
	}
}

func TestExchangeDevice_Branches(t *testing.T) {
	store := &mockStore{}
	issuer := &mockIssuer{}
	now := time.Now().UTC()
	cfg := validConfig()
	cfg.Now = func() time.Time { return now }
	svc, err := NewService(store, issuer, &mockVerifier{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Store prepare error
	store.prepareDeviceExFunc = func(ctx context.Context, authorizationID, clientID string, now time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error) {
		return dbo4oauth.DeviceAuthorization{}, DeviceExchangeInvalid, errors.New("prepare error")
	}
	if _, err = svc.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, "code"); err == nil || err.Error() != "prepare error" {
		t.Fatalf("expected prepare error, got %v", err)
	}

	// Outcomes
	outcomes := []struct {
		outcome DeviceExchangeOutcome
		wantErr error
	}{
		{DeviceExchangeSlowDown, ErrSlowDown},
		{DeviceExchangeDenied, ErrAuthorizationDenied},
		{DeviceExchangeExpired, ErrExpired},
	}
	for _, tc := range outcomes {
		store.prepareDeviceExFunc = func(ctx context.Context, authorizationID, clientID string, now time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error) {
			return dbo4oauth.DeviceAuthorization{}, tc.outcome, nil
		}
		if _, err = svc.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, "code"); !errors.Is(err, tc.wantErr) {
			t.Fatalf("expected %v, got %v", tc.wantErr, err)
		}
	}

	// Issue token error
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: const4oauth.ClientIDSneatCLI,
		Audience: const4oauth.ClientIDSneatCLI,
		Product:  "sneat",
		UserID:   "uid",
	}
	store.prepareDeviceExFunc = func(ctx context.Context, authorizationID, clientID string, now time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error) {
		return auth, DeviceExchangeReady, nil
	}
	issuer.issueFunc = func(ctx context.Context, userID string, claims map[string]any) (string, error) {
		return "", errors.New("issue error")
	}
	if _, err = svc.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, "code"); err == nil || err.Error() != "issue error" {
		t.Fatalf("expected issue error, got %v", err)
	}

	// Consume error
	issuer.issueFunc = nil
	store.consumeDeviceAuthFunc = func(ctx context.Context, authorizationID, clientID string, now time.Time) error {
		return errors.New("consume error")
	}
	if _, err = svc.ExchangeDevice(ctx, const4oauth.ClientIDSneatCLI, "code"); err == nil || err.Error() != "consume error" {
		t.Fatalf("expected consume error, got %v", err)
	}
}

func TestPreviewAuthorize_Branches(t *testing.T) {
	store := &mockStore{}
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}

	// Invalid CodeChallengeMethod or State
	validChallenge := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	_, err = svc.PreviewAuthorize(AuthorizeRequest{
		ClientID:            const4oauth.ClientIDSneatWeb,
		RedirectURI:         "https://sneat.app/auth/callback",
		CodeChallengeMethod: "plain",
		CodeChallenge:       validChallenge,
		State:               "state",
	})
	if !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for method != S256, got %v", err)
	}

	_, err = svc.PreviewAuthorize(AuthorizeRequest{
		ClientID:            const4oauth.ClientIDSneatWeb,
		RedirectURI:         "https://sneat.app/auth/callback",
		CodeChallengeMethod: "S256",
		CodeChallenge:       "too-short",
		State:               "state",
	})
	if !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for short challenge, got %v", err)
	}

	_, err = svc.PreviewAuthorize(AuthorizeRequest{
		ClientID:            const4oauth.ClientIDSneatWeb,
		RedirectURI:         "https://sneat.app/auth/callback",
		CodeChallengeMethod: "S256",
		CodeChallenge:       validChallenge,
		State:               "   ",
	})
	if !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for empty state, got %v", err)
	}
}

func TestAuthorize_Branches(t *testing.T) {
	store := &mockStore{}
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	validChallenge := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	req := AuthorizeRequest{
		ClientID:            const4oauth.ClientIDSneatWeb,
		RedirectURI:         "https://sneat.app/auth/callback",
		CodeChallengeMethod: "S256",
		CodeChallenge:       validChallenge,
		State:               "state",
	}

	// Empty userID
	if _, err = svc.Authorize(ctx, "", req); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// PreviewAuthorize error
	badReq := req
	badReq.ClientID = "invalid"
	if _, err = svc.Authorize(ctx, "uid", badReq); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("expected ErrInvalidClient, got %v", err)
	}

	// Random token error
	origRand := randRead
	defer func() { randRead = origRand }()
	randRead = func(b []byte) (int, error) {
		return 0, io.ErrUnexpectedEOF
	}
	if _, err = svc.Authorize(ctx, "uid", req); err == nil || !strings.Contains(err.Error(), "generate OAuth secret") {
		t.Fatalf("expected secret error, got %v", err)
	}

	// Store error
	randRead = origRand
	store.putAuthCodeFunc = func(ctx context.Context, codeID string, code dbo4oauth.AuthorizationCode) error {
		return errors.New("put error")
	}
	if _, err = svc.Authorize(ctx, "uid", req); err == nil || err.Error() != "put error" {
		t.Fatalf("expected put error, got %v", err)
	}
}

func TestExchangeAuthorizationCode_Branches(t *testing.T) {
	store := &mockStore{}
	issuer := &mockIssuer{}
	now := time.Now().UTC()
	cfg := validConfig()
	cfg.Now = func() time.Time { return now }
	svc, err := NewService(store, issuer, &mockVerifier{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Store error
	store.getAuthCodeFunc = func(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error) {
		return dbo4oauth.AuthorizationCode{}, errors.New("db error")
	}
	if _, err = svc.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDSneatWeb, "code", "uri", verifier); err == nil || err.Error() != "db error" {
		t.Fatalf("expected db error, got %v", err)
	}

	// Mismatched challenge
	store.getAuthCodeFunc = func(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error) {
		return dbo4oauth.AuthorizationCode{
			ClientID:      const4oauth.ClientIDSneatWeb,
			RedirectURI:   "uri",
			CodeChallenge: "different-challenge-that-is-valid-length-12345678901234567890",
			ExpiresAt:     now.Add(time.Hour),
		}, nil
	}
	if _, err = svc.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDSneatWeb, "code", "uri", verifier); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// Issue token error
	store.getAuthCodeFunc = func(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error) {
		return dbo4oauth.AuthorizationCode{
			ClientID:      const4oauth.ClientIDSneatWeb,
			RedirectURI:   "uri",
			CodeChallenge: challenge,
			ExpiresAt:     now.Add(time.Hour),
		}, nil
	}
	issuer.issueFunc = func(ctx context.Context, userID string, claims map[string]any) (string, error) {
		return "", errors.New("issue fail")
	}
	if _, err = svc.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDSneatWeb, "code", "uri", verifier); err == nil || err.Error() != "issue fail" {
		t.Fatalf("expected issue fail, got %v", err)
	}

	// Consume error
	issuer.issueFunc = nil
	store.consumeAuthCodeFunc = func(ctx context.Context, codeID string, now time.Time) error {
		return errors.New("consume fail")
	}
	if _, err = svc.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDSneatWeb, "code", "uri", verifier); err == nil || err.Error() != "consume fail" {
		t.Fatalf("expected consume fail, got %v", err)
	}
}

func TestUserInfo_Branches(t *testing.T) {
	store := &mockStore{}
	verifier := &mockVerifier{}
	svc, err := NewService(store, &mockIssuer{}, verifier, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Incomplete identity
	badIdentities := []VerifiedIdentity{
		{},
		{UserID: "uid"},
		{UserID: "uid", ClientID: "cid"},
	}
	for _, ident := range badIdentities {
		verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
			return ident, nil
		}
		if _, err = svc.UserInfo(ctx, "token"); !errors.Is(err, ErrInvalidGrant) {
			t.Fatalf("expected ErrInvalidGrant for %+v, got %v", ident, err)
		}
	}
}

func TestAuthenticateBrowser(t *testing.T) {
	store := &mockStore{}
	verifier := &mockVerifier{}
	svc, err := NewService(store, &mockIssuer{}, verifier, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Error path
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{}, errors.New("verify fail")
	}
	if _, err = svc.AuthenticateBrowser(ctx, "token"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// Empty userID path
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{UserID: "  "}, nil
	}
	if _, err = svc.AuthenticateBrowser(ctx, "token"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// Happy path
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{UserID: "user123"}, nil
	}
	uid, err := svc.AuthenticateBrowser(ctx, "token")
	if err != nil || uid != "user123" {
		t.Fatalf("expected user123, got %s, %v", uid, err)
	}
}

func TestRevoke_Branches(t *testing.T) {
	store := &mockStore{}
	verifier := &mockVerifier{}
	svc, err := NewService(store, &mockIssuer{}, verifier, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Verifier error
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{}, errors.New("bad token")
	}
	if err = svc.Revoke(ctx, "token", const4oauth.ClientIDSneatCLI); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant, got %v", err)
	}

	// ClientID mismatch or unknown client
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{
			UserID:   "uid",
			GrantID:  "gid",
			ClientID: "unknown-client",
		}, nil
	}
	if err = svc.Revoke(ctx, "token", ""); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for unknown client, got %v", err)
	}

	// Audience or Product mismatch
	verifier.verifyFunc = func(ctx context.Context, rawToken string) (VerifiedIdentity, error) {
		return VerifiedIdentity{
			UserID:   "uid",
			GrantID:  "gid",
			ClientID: const4oauth.ClientIDSneatCLI,
			Audience: "wrong-aud",
			Product:  "sneat",
		}, nil
	}
	if err = svc.Revoke(ctx, "token", const4oauth.ClientIDSneatCLI); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expected ErrInvalidGrant for aud mismatch, got %v", err)
	}
}

func TestValidateClientRequest_Scopes(t *testing.T) {
	store := &mockStore{}
	svc, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}

	// Empty scope in list
	_, _, err = svc.validateClientRequest(const4oauth.ClientIDSneatCLI, []string{""}, "")
	if !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope for empty scope, got %v", err)
	}

	// Disallowed scope
	_, _, err = svc.validateClientRequest(const4oauth.ClientIDSneatCLI, []string{"nonexistent:scope"}, "")
	if !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope for disallowed scope, got %v", err)
	}
}

func TestUtilityFunctions(t *testing.T) {
	if formatUserCode("short") != "short" {
		t.Fatalf("expected formatUserCode to return unchanged for len != 8")
	}

	if validCodeChallenge("short") {
		t.Fatal("expected false for short code challenge")
	}
	if validCodeChallenge(strings.Repeat("a", 150)) {
		t.Fatal("expected false for long code challenge")
	}

	if validPKCEVerifier("short") {
		t.Fatal("expected false for short verifier")
	}
	if validPKCEVerifier(strings.Repeat("a", 150)) {
		t.Fatal("expected false for long verifier")
	}
}
