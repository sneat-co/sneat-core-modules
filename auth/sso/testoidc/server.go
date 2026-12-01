// Copyright 2026 Sneat.app

// Package testoidc provides the deterministic local OIDC and SSO environment
// used by browser tests. It is not registered by production binaries.
package testoidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/sneat-co/sneat-core-modules/auth/sso/api4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/testsaml"
)

const (
	Address            = "127.0.0.1:8090"
	BaseURL            = "http://" + Address
	Issuer             = BaseURL + "/oidc"
	ClientID           = "datatug-e2e"
	ClientSecret       = "e2e-client-secret"
	AliceEmail         = "alice@acme.test"
	AlicePassword      = "alice-oidc-password"
	AliceSubject       = "oidc-alice"
	SAMLEntityID       = BaseURL + "/saml-idp/metadata"
	KeycloakIssuer     = "http://127.0.0.1:8088/realms/acme"
	KeycloakAlice      = "11111111-1111-4111-8111-111111111111"
	DefaultSpaceID     = "space_acme"
	defaultApplication = "http://127.0.0.1:4200"
)

type Server struct {
	Handler      http.Handler
	store        *facade4sso.MemoryStore
	state        *state
	key          *rsa.PrivateKey
	provider     *provider
	samlMetadata string
}

type state struct {
	mu             sync.Mutex
	admins         map[string]string
	usersByEmail   map[string]string
	sneatUsers     map[string]int
	memberships    map[string]int
	lastTokenUID   string
	nextCreatedUID int
}

type provider struct {
	mu           sync.Mutex
	key          *rsa.PrivateKey
	authRequests map[string]authorizationRequest
	codes        map[string]authorizationRequest
	next         atomic.Uint64
}

type authorizationRequest struct {
	ClientID      string
	RedirectURI   string
	State         string
	Nonce         string
	CodeChallenge string
}

var (
	rsaGenerateKey  = rsa.GenerateKey
	newAESGCM       = secret4sso.NewAESGCM
	signingMaterial = testsaml.SigningMaterial
	newLocalFactory = saml4sso.NewLocalFactory
	getSPMetadata   = func(f *saml4sso.Factory) ([]byte, error) { return f.Metadata() }
	newIDP          = testsaml.NewIDP
	newService      = facade4sso.NewService
	newHandler      = api4sso.NewHandler
)

func New(authEmulatorURL string) (*Server, error) {
	key, err := rsaGenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	store := facade4sso.NewMemoryStore()
	cipher, err := newAESGCM(make([]byte, 32))
	if err != nil {
		return nil, err
	}
	state := &state{
		admins: map[string]string{}, usersByEmail: map[string]string{},
		sneatUsers: map[string]int{}, memberships: map[string]int{},
	}
	spKeyPEM, spCertificatePEM, _, _, err := signingMaterial("DataTug local SAML SP")
	if err != nil {
		return nil, err
	}
	samlFactory, err := newLocalFactory(
		spKeyPEM, spCertificatePEM, BaseURL+"/v0/sso/saml/metadata",
		BaseURL+"/v0/sso/saml/metadata", BaseURL+"/v0/sso/saml/acs",
	)
	if err != nil {
		return nil, err
	}
	spMetadata, err := getSPMetadata(samlFactory)
	if err != nil {
		return nil, err
	}
	samlIDP, samlMetadata, err := newIDP(BaseURL+"/saml-idp", spMetadata)
	if err != nil {
		return nil, err
	}
	service, err := newService(facade4sso.Options{
		Store: store, Cipher: cipher, OIDC: oidc4sso.DiscoveryFactory{AllowPrivateNetworks: true}, SAML: samlFactory,
		Trust: oidc4sso.CompositeTrustVerifier{
			Generic: oidc4sso.TrustedPairs{Issuer: {"acme.test"}},
		},
		DNS:    testDNSResolver{store: store},
		Access: access{state: state}, Users: users{state: state, key: key},
		SneatUsers: sneatUsers{state: state}, Memberships: memberships{state: state},
		CallbackURL: BaseURL + "/v0/sso/callback", ApplicationBaseURL: defaultApplication,
		AllowedApplicationBaseURLs: []string{defaultApplication},
		AllowedLoginHostSuffixes:   []string{"datatug.test"}, AllowInsecureIssuer: true,
	})
	if err != nil {
		return nil, err
	}
	ssoHandler, err := newHandler(service, emulatorAuthenticator{baseURL: authEmulatorURL})
	if err != nil {
		return nil, err
	}
	p := &provider{key: key, authRequests: map[string]authorizationRequest{}, codes: map[string]authorizationRequest{}}
	mux := http.NewServeMux()
	mux.Handle("/v0/sso/", ssoHandler)
	mux.Handle("/saml-idp/", http.StripPrefix("/saml-idp", samlIDP))
	p.register(mux)
	s := &Server{store: store, state: state, key: key, provider: p, samlMetadata: string(samlMetadata)}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) })
	mux.HandleFunc("POST /__test/seed", s.seed)
	mux.HandleFunc("GET /__test/state", s.testState)
	mux.HandleFunc("GET /__test/saml-metadata", s.testSAMLMetadata)
	s.Handler = withCORS(mux)
	return s, nil
}

type testDNSResolver struct{ store *facade4sso.MemoryStore }

func (r testDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	config, err := r.store.GetConfig(ctx, DefaultSpaceID)
	if err != nil || config.DomainVerification == nil || config.DomainVerification.RecordName != name {
		return nil, errors.New("test DNS record not found")
	}
	return []string{config.DomainVerification.RecordValue}, nil
}

func (s *Server) testSAMLMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write([]byte(s.samlMetadata))
}

func (s *Server) seed(w http.ResponseWriter, r *http.Request) {
	var input struct {
		UserID  string `json:"userID"`
		Email   string `json:"email"`
		SpaceID string `json:"spaceID"`
	}
	if err := json.UnmarshalDecode(jsontext.NewDecoder(io.LimitReader(r.Body, 1<<20)), &input, jsonv1.DefaultOptionsV1()); err != nil || input.UserID == "" || input.Email == "" || input.SpaceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid seed"})
		return
	}
	s.state.mu.Lock()
	s.state.usersByEmail[strings.ToLower(input.Email)] = input.UserID
	s.state.admins[input.SpaceID] = input.UserID
	s.state.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) testState(w http.ResponseWriter, _ *http.Request) {
	route, _ := s.store.GetDomainRoute(context.Background(), "acme.test")
	host, _ := s.store.GetHostRoute(context.Background(), "acme.datatug.test")
	identity, _ := s.store.GetExternalIdentity(context.Background(), externalIdentityKey(const4sso.ProtocolOIDC, Issuer, AliceSubject))
	if identity.UserID == "" {
		identity, _ = s.store.GetExternalIdentity(context.Background(), externalIdentityKey(const4sso.ProtocolOIDC, KeycloakIssuer, KeycloakAlice))
	}
	samlIdentity, _ := s.store.GetExternalIdentity(context.Background(), externalIdentityKey(const4sso.ProtocolSAML, SAMLEntityID, testsaml.AliceEmail))
	audits := s.store.AuditEvents()
	s.state.mu.Lock()
	result := map[string]any{
		"domainSpaceID": route.SpaceID, "hostSpaceID": host.SpaceID,
		"routeProtocol": route.Protocol, "linkedUserID": identity.UserID,
		"samlLinkedUserID": samlIdentity.UserID, "auditEventCount": len(audits),
		"userCount":            len(s.state.usersByEmail),
		"membershipCount":      s.state.memberships[identity.UserID+"/"+DefaultSpaceID],
		"sneatUserEnsureCount": s.state.sneatUsers[identity.UserID], "lastTokenUID": s.state.lastTokenUID,
	}
	s.state.mu.Unlock()
	writeJSON(w, http.StatusOK, result)
}

type access struct{ state *state }

func (a access) RequireAdmin(_ context.Context, userID, spaceID string) error {
	a.state.mu.Lock()
	defer a.state.mu.Unlock()
	if a.state.admins[spaceID] != userID {
		return errors.New("owner or admin required")
	}
	return nil
}

type users struct {
	state *state
	key   *rsa.PrivateKey
}

func (u users) FindByEmail(_ context.Context, email string) (string, bool, error) {
	u.state.mu.Lock()
	defer u.state.mu.Unlock()
	uid, found := u.state.usersByEmail[strings.ToLower(email)]
	return uid, found, nil
}

func (u users) Create(_ context.Context, email, _ string) (string, error) {
	u.state.mu.Lock()
	defer u.state.mu.Unlock()
	if uid := u.state.usersByEmail[strings.ToLower(email)]; uid != "" {
		return uid, nil
	}
	u.state.nextCreatedUID++
	uid := fmt.Sprintf("sso-created-%d", u.state.nextCreatedUID)
	u.state.usersByEmail[strings.ToLower(email)] = uid
	return uid, nil
}

func (u users) CustomToken(_ context.Context, userID, issuer string) (string, error) {
	now := time.Now().Unix()
	claims := jwt.MapClaims{
		"iss": "sso-e2e@demo-local-sneat-app.iam.gserviceaccount.com",
		"sub": "sso-e2e@demo-local-sneat-app.iam.gserviceaccount.com",
		"aud": "https://identitytoolkit.googleapis.com/google.identity.identitytoolkit.v1.IdentityToolkit",
		"iat": now, "exp": now + 3600, "uid": userID,
		"claims": map[string]string{"issuer": issuer},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	signed, err := token.SignedString(u.key)
	if err == nil {
		u.state.mu.Lock()
		u.state.lastTokenUID = userID
		u.state.mu.Unlock()
	}
	return signed, err
}

type sneatUsers struct{ state *state }

func (u sneatUsers) Ensure(_ context.Context, userID string, _ facade4sso.Identity) error {
	u.state.mu.Lock()
	u.state.sneatUsers[userID]++
	u.state.mu.Unlock()
	return nil
}

type memberships struct{ state *state }

func (m memberships) EnsureMember(_ context.Context, userID, spaceID string, _ facade4sso.Identity) error {
	m.state.mu.Lock()
	key := userID + "/" + spaceID
	if m.state.memberships[key] == 0 {
		m.state.memberships[key] = 1
	}
	m.state.mu.Unlock()
	return nil
}

type emulatorAuthenticator struct{ baseURL string }

func (a emulatorAuthenticator) Authenticate(r *http.Request) (string, error) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(header), "bearer ") {
		return "", errors.New("bearer token required")
	}
	requestBody, _ := json.Marshal(map[string]string{"idToken": strings.TrimSpace(header[len("Bearer "):])}, jsonv1.DefaultOptionsV1())
	endpoint := strings.TrimRight(a.baseURL, "/") + "/identitytoolkit.googleapis.com/v1/accounts:lookup?key=e2e"
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, strings.NewReader(string(requestBody)))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	var result struct {
		Users []struct {
			LocalID string `json:"localId"`
		} `json:"users"`
	}
	if response.StatusCode != http.StatusOK || json.UnmarshalDecode(jsontext.NewDecoder(io.LimitReader(response.Body, 1<<20)), &result, jsonv1.DefaultOptionsV1()) != nil || len(result.Users) != 1 {
		return "", errors.New("firebase emulator rejected bearer token")
	}
	return result.Users[0].LocalID, nil
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin == defaultApplication {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "authorization,content-type")
			w.Header().Set("Access-Control-Allow-Methods", "GET,POST,DELETE,OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func externalIdentityKey(protocol, issuer, subject string) string {
	sum := sha256.Sum256([]byte(protocol + "\x00" + issuer + "\x00" + subject))
	return hex.EncodeToString(sum[:])
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalEncode(jsontext.NewEncoder(w), value, jsonv1.DefaultOptionsV1())
}

func (p *provider) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /oidc/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /oidc/jwks", p.jwks)
	mux.HandleFunc("GET /oidc/authorize", p.authorizeForm)
	mux.HandleFunc("POST /oidc/authorize", p.authorizeSubmit)
	mux.HandleFunc("POST /oidc/token", p.token)
}

func (p *provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": Issuer, "authorization_endpoint": Issuer + "/authorize",
		"token_endpoint": Issuer + "/token", "jwks_uri": Issuer + "/jwks",
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (p *provider) jwks(w http.ResponseWriter, _ *http.Request) {
	n := base64.RawURLEncoding.EncodeToString(p.key.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1})
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "kid": "e2e", "alg": "RS256", "n": n, "e": e,
	}}})
}

var loginTemplate = template.Must(template.New("login").Parse(`<!doctype html>
<html><body><main>
<h1>Acme test identity provider</h1>
<form method="post" action="/oidc/authorize">
<input type="hidden" name="request_id" value="{{.}}">
<label>Work email <input name="username" type="email" autocomplete="username"></label>
<label>Password <input name="password" type="password" autocomplete="current-password"></label>
<button type="submit">Sign in</button>
</form>
</main></body></html>`))

func (p *provider) authorizeForm(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	request := authorizationRequest{
		ClientID: query.Get("client_id"), RedirectURI: query.Get("redirect_uri"), State: query.Get("state"),
		Nonce: query.Get("nonce"), CodeChallenge: query.Get("code_challenge"),
	}
	if query.Get("response_type") != "code" || query.Get("code_challenge_method") != "S256" ||
		request.ClientID != ClientID || request.RedirectURI != BaseURL+"/v0/sso/callback" ||
		request.State == "" || request.Nonce == "" || request.CodeChallenge == "" {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	id := p.nextID("request")
	p.mu.Lock()
	p.authRequests[id] = request
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = loginTemplate.Execute(w, id)
}

func (p *provider) authorizeSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("username") != AliceEmail || r.Form.Get("password") != AlicePassword {
		http.Error(w, "invalid company credentials", http.StatusUnauthorized)
		return
	}
	id := r.Form.Get("request_id")
	p.mu.Lock()
	request, found := p.authRequests[id]
	delete(p.authRequests, id)
	if !found {
		p.mu.Unlock()
		http.Error(w, "authorization request expired", http.StatusBadRequest)
		return
	}
	code := p.nextID("code")
	p.codes[code] = request
	p.mu.Unlock()
	redirect, _ := url.Parse(request.RedirectURI)
	values := redirect.Query()
	values.Set("state", request.State)
	values.Set("code", code)
	redirect.RawQuery = values.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusSeeOther)
}

func (p *provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "authorization_code" ||
		r.Form.Get("client_id") != ClientID || r.Form.Get("client_secret") != ClientSecret {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	code := r.Form.Get("code")
	p.mu.Lock()
	request, found := p.codes[code]
	delete(p.codes, code)
	p.mu.Unlock()
	verifier := r.Form.Get("code_verifier")
	challenge := sha256.Sum256([]byte(verifier))
	if !found || request.RedirectURI != r.Form.Get("redirect_uri") ||
		base64.RawURLEncoding.EncodeToString(challenge[:]) != request.CodeChallenge {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now().Unix()
	claims := jwt.MapClaims{
		"iss": Issuer, "sub": AliceSubject, "aud": ClientID, "iat": now, "exp": now + 300,
		"nonce": request.Nonce, "email": AliceEmail, "email_verified": true, "name": "Alice Acme",
	}
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	idToken.Header["kid"] = "e2e"
	signed, err := idToken.SignedString(p.key)
	if err != nil {
		http.Error(w, "token signing failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": "opaque-e2e-access-token", "token_type": "Bearer", "expires_in": 300, "id_token": signed,
	})
}

func (p *provider) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, p.next.Add(1))
}
