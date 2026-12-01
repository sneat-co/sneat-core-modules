// Copyright 2026 Sneat.app

// Package api4oauth exposes the shared OAuth device and PKCE protocol.
package api4oauth

import (
	"context"
	"crypto/subtle"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

const maxRequestBytes = 32 * 1024

const OriginSecretHeader = "X-Sneat-OAuth-Origin-Secret"

type Handler struct {
	service   *facade4oauth.Service
	mux       *http.ServeMux
	web       FirebaseWebConfig
	csp       string
	prefix    string
	authority contract4authority.ProductAuthority
}

// FirebaseWebConfig configures the OAuth HTTP surface. The JSON fields are the
// Firebase web configuration served by /oauth/firebase-config; the fields
// tagged json:"-" are server-side settings and never leave the server.
type FirebaseWebConfig struct {
	APIKey            string `json:"apiKey"`
	AuthDomain        string `json:"authDomain"`
	ProjectID         string `json:"projectId"`
	AppID             string `json:"appId"`
	MessagingSenderID string `json:"messagingSenderId"`
	OriginSecret      []byte `json:"-"`
	// OAuthHost is the public host of the Sneat OAuth server (for example
	// "oauth.sneat.co"), as a bare lower-case host name without a scheme or
	// port. It is separate from AuthDomain, the Firebase authDomain that the
	// OAuth pages still sign in through. Empty means the OAuth server is served
	// on AuthDomain, the single-host layout used before the host split.
	// The product-only constructor also permits a canonical non-default HTTPS
	// port, validated by the shared product realm contract. Legacy stays bare-host.
	OAuthHost string `json:"-"`
}

func (v FirebaseWebConfig) Validate() error {
	if v.ProjectID != "sneat-eur3-1" || v.AuthDomain != "auth.sneat.co" ||
		strings.TrimSpace(v.APIKey) == "" || strings.TrimSpace(v.AppID) == "" || strings.TrimSpace(v.MessagingSenderID) == "" {
		return errors.New("OAuth Firebase web configuration must identify the shared Sneat project and auth host")
	}
	if len(v.OriginSecret) < 32 {
		return errors.New("OAuth origin secret must contain at least 32 bytes")
	}
	if v.OAuthHost != "" && !isBareHost(v.OAuthHost) {
		return errors.New("OAuth host must be a bare lower-case host name without a scheme, port or path")
	}
	return nil
}

// validateProduct permits only the exact server-configured v1 realm, rather
// than silently changing the legacy validator's shared-project boundary.
func (v FirebaseWebConfig) validateProduct() error {
	if v.ProjectID == "" || !isBareHost(v.AuthDomain) || sneatauth.ValidateProductDelegationRealm("https://"+v.PublicHost()+sneatauth.ProductDelegationPath, v.ProjectID, "") != nil ||
		strings.TrimSpace(v.APIKey) == "" || strings.TrimSpace(v.AppID) == "" || strings.TrimSpace(v.MessagingSenderID) == "" || len(v.OriginSecret) < 32 {
		return errors.New("product OAuth web configuration is incomplete")
	}
	return nil
}

// PublicHost returns the host the OAuth server is published on: OAuthHost, or
// AuthDomain when OAuthHost is unset.
func (v FirebaseWebConfig) PublicHost() string {
	if v.OAuthHost == "" {
		return v.AuthDomain
	}
	return v.OAuthHost
}

// ServedHosts returns every host the OAuth server answers on: PublicHost first,
// then AuthDomain when it differs. AuthDomain stays served (through the edge
// Worker, with the origin secret) until auth.sneat.co moves to Firebase
// Hosting, so device links and CLI calls already in flight keep working
// between the OAuth host switch and the DNS cutover.
func (v FirebaseWebConfig) ServedHosts() []string {
	host := v.PublicHost()
	if host == v.AuthDomain {
		return []string{host}
	}
	return []string{host, v.AuthDomain}
}

func isBareHost(host string) bool {
	parsed, err := url.Parse("https://" + host)
	return err == nil && parsed.Host == host && parsed.Hostname() == host && parsed.Path == "" &&
		parsed.User == nil && host == strings.ToLower(host)
}

func NewHandler(service *facade4oauth.Service, web FirebaseWebConfig) (*Handler, error) {
	if service != nil && service.ProductIssuer() != "" {
		return nil, errors.New("product OAuth requires its versioned HTTP constructor")
	}
	return newHandler(service, web, "")
}

// NewProductHandler is dormant until a composition root explicitly mounts it.
// It only accepts the versioned family and matching configured Firebase realm.
func NewProductHandler(service *facade4oauth.Service, web FirebaseWebConfig) (*Handler, error) {
	if service == nil || service.ProductIssuer() != "https://"+web.PublicHost()+sneatauth.ProductDelegationPath ||
		service.ProductFirebaseProject() != web.ProjectID || service.ProductAuthorityRealm() != "" {
		return nil, errors.New("product OAuth HTTP realm does not match service")
	}
	return newHandler(service, web, sneatauth.ProductDelegationPath)
}

// NewAuthorityProductHandler is composed only by the auth-owned same-DB
// bundle. Native admission is confined to these product consent routes.
func NewAuthorityProductHandler(service *facade4oauth.Service, authority contract4authority.ProductAuthority, web FirebaseWebConfig) (*Handler, error) {
	realm := "https://" + web.PublicHost() + sneatauth.ProductDelegationPath
	if service == nil || nilBrowserAuthority(authority) || service.ProductAuthorityRealm() != realm || service.ProductIssuer() != realm ||
		service.ProductFirebaseProject() != web.ProjectID || authority.AuthorityRealm() != realm || authority.FirebaseProject() != web.ProjectID {
		return nil, errors.New("authority product OAuth composition is incomplete")
	}
	handler, err := newHandler(service, web, sneatauth.ProductDelegationPath)
	if err != nil {
		return nil, err
	}
	handler.authority = authority
	return handler, nil
}

func nilBrowserAuthority(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan, reflect.Interface:
		return v.IsNil()
	default:
		return false
	}
}

func newHandler(service *facade4oauth.Service, web FirebaseWebConfig, prefix string) (*Handler, error) {
	if service == nil {
		return nil, errors.New("OAuth HTTP service is required")
	}
	validate := web.Validate
	if prefix != "" {
		validate = web.validateProduct
	}
	if err := validate(); err != nil {
		return nil, err
	}
	h := &Handler{service: service, mux: http.NewServeMux(), web: web, csp: pageCSP(web.AuthDomain), prefix: prefix}
	h.mux.HandleFunc("GET /oauth/firebase-config", h.firebaseConfig)
	h.mux.HandleFunc("POST /oauth/device/code", h.deviceCode)
	h.mux.HandleFunc("GET /device", h.devicePreview)
	h.mux.HandleFunc("POST /oauth/device/decision", h.deviceDecision)
	h.mux.HandleFunc("GET /oauth/authorize", h.authorizePreview)
	h.mux.HandleFunc("POST /oauth/authorize", h.authorize)
	h.mux.HandleFunc("POST /oauth/token", h.token)
	h.mux.HandleFunc("GET /oauth/userinfo", h.userInfo)
	h.mux.HandleFunc("POST /oauth/revoke", h.revoke)
	return h, nil
}

func RegisterHTTPRoutes(handle extension.HTTPHandleFunc, service *facade4oauth.Service, web FirebaseWebConfig) error {
	handler, err := NewHandler(service, web)
	if err != nil {
		return err
	}
	optionsRegistered := make(map[string]struct{})
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/oauth/firebase-config"},
		{http.MethodPost, "/oauth/device/code"}, {http.MethodGet, "/device"},
		{http.MethodPost, "/oauth/device/decision"},
		{http.MethodGet, "/oauth/authorize"}, {http.MethodPost, "/oauth/authorize"},
		{http.MethodPost, "/oauth/token"}, {http.MethodGet, "/oauth/userinfo"}, {http.MethodPost, "/oauth/revoke"},
	} {
		handle(route.method, route.path, handler.ServeHTTP)
		if _, exists := optionsRegistered[route.path]; !exists {
			handle(http.MethodOptions, route.path, handler.ServeHTTP)
			optionsRegistered[route.path] = struct{}{}
		}
	}
	return nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !h.allowedRequestHost(r) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "OAuth request host is not allowed")
		return
	}
	if !h.applyCORS(w, r) {
		return
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if h.prefix != "" {
		if !strings.HasPrefix(r.URL.Path, h.prefix+"/") || r.URL.RawPath != "" {
			http.NotFound(w, r)
			return
		}
		r = r.Clone(r.Context())
		u := *r.URL
		u.Path = strings.TrimPrefix(u.Path, h.prefix)
		r.URL = &u
	}
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) allowedRequestHost(r *http.Request) bool {
	if h.isServedHost(r.Host) {
		return true
	}
	originHost := strings.ToLower(hostWithoutPort(r.Host))
	forwardedHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	return strings.HasSuffix(originHost, ".run.app") &&
		!strings.Contains(forwardedHost, ",") && h.isServedHost(forwardedHost) &&
		subtle.ConstantTimeCompare([]byte(r.Header.Get(OriginSecretHeader)), h.web.OriginSecret) == 1
}

func (h *Handler) isServedHost(rawHost string) bool {
	for _, host := range h.web.ServedHosts() {
		if sameHost(rawHost, host) {
			return true
		}
	}
	return false
}

func (h *Handler) isServedOrigin(origin string) bool {
	for _, host := range h.web.ServedHosts() {
		if origin == "https://"+host {
			return true
		}
	}
	return false
}

func (h *Handler) firebaseConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.web)
}

func (h *Handler) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	w.Header().Add("Vary", "Origin")
	// Browsers send Origin on same-origin POSTs too (the device and authorize
	// pages call /oauth/device/decision and /oauth/authorize from the OAuth
	// host itself). Same-origin needs no CORS grant, so pass it through
	// without Access-Control-* headers.
	if origin == "" || h.isServedOrigin(origin) {
		return true
	}
	if origin != "https://sneat.app" && origin != "https://datatug.app" {
		writeOAuthError(w, http.StatusForbidden, "invalid_origin", "request origin is not allowed")
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "600")
	return true
}

func sameHost(rawHost, expected string) bool {
	host := strings.TrimSpace(rawHost)
	if strings.EqualFold(host, expected) {
		return true
	}
	host, _, err := net.SplitHostPort(host)
	return err == nil && strings.EqualFold(host, expected)
}

func hostWithoutPort(host string) string {
	if parsed, _, err := net.SplitHostPort(strings.TrimSpace(host)); err == nil {
		return parsed
	}
	return strings.TrimSpace(host)
}

func (h *Handler) deviceCode(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	response, err := h.service.StartDevice(r.Context(), facade4oauth.DeviceStartRequest{
		ClientID: form.Get("client_id"), Scopes: strings.Fields(form.Get("scope")),
		Device: dbo4oauth.DeviceInfo{
			Name: form.Get("device_name"), OS: form.Get("os"), Arch: form.Get("arch"), ClientVersion: form.Get("client_version"),
		},
	})
	writeResult(w, response, err)
}

func (h *Handler) devicePreview(w http.ResponseWriter, r *http.Request) {
	if wantsHTML(r) {
		h.writeHTML(w, devicePageHTML)
		return
	}
	response, err := h.service.PreviewDevice(r.Context(), r.URL.Query().Get("user_code"))
	writeResult(w, response, err)
}

func (h *Handler) deviceDecision(w http.ResponseWriter, r *http.Request) {
	ctx, userID, cleanup, ok := h.browserUser(w, r)
	if !ok {
		return
	}
	defer cleanup()
	var request struct {
		UserCode string `json:"user_code"`
		Decision string `json:"decision"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.Decision != "approve" && request.Decision != "deny" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "decision must be approve or deny")
		return
	}
	err := h.service.DecideDevice(ctx, request.UserCode, userID, request.Decision == "approve")
	writeResult(w, map[string]string{"decision": request.Decision}, err)
}

func (h *Handler) authorizePreview(w http.ResponseWriter, r *http.Request) {
	if wantsHTML(r) {
		h.writeHTML(w, authorizePageHTML)
		return
	}
	request := authorizeRequest(r.URL.Query())
	response, err := h.service.PreviewAuthorize(request)
	writeResult(w, response, err)
}

func wantsHTML(r *http.Request) bool {
	return r.URL.Query().Get("format") != "json" && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// pageCSP builds the Content-Security-Policy for the device and authorize
// pages. Firebase signInWithPopup loads Google's gapi loader from
// apis.google.com and then embeds its auth helper iframe from the Firebase
// authDomain (https://auth.sneat.co/__/auth/iframe); blocking either surfaces
// only as "Firebase: Error (auth/internal-error)". The authDomain is listed
// explicitly because the pages are served from the OAuth host, which is a
// different origin from the authDomain once the hosts are split; while they
// are the same host, the entry duplicates 'self'.
func pageCSP(authDomain string) string {
	return "default-src 'self'; " +
		"script-src 'self' 'unsafe-inline' https://www.gstatic.com https://apis.google.com; " +
		"connect-src 'self' https://*.googleapis.com https://securetoken.googleapis.com; " +
		"frame-src 'self' https://" + authDomain + " https://accounts.google.com https://*.firebaseapp.com; " +
		"frame-ancestors 'none'; style-src 'unsafe-inline'; img-src 'self' data:"
}

func (h *Handler) writeHTML(w http.ResponseWriter, page string) {
	if h.prefix != "" {
		page = strings.ReplaceAll(page, "'/oauth", "'"+h.prefix+"/oauth")
		page = strings.ReplaceAll(page, "'/device", "'"+h.prefix+"/device")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", h.csp)
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, page)
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) {
	ctx, userID, cleanup, ok := h.browserUser(w, r)
	if !ok {
		return
	}
	defer cleanup()
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	response, err := h.service.Authorize(ctx, userID, authorizeRequest(form))
	writeResult(w, response, err)
}

func (h *Handler) token(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	var response facade4oauth.TokenResponse
	var err error
	switch form.Get("grant_type") {
	case const4oauth.DeviceGrantType:
		response, err = h.service.ExchangeDevice(r.Context(), form.Get("client_id"), form.Get("device_code"))
	case const4oauth.AuthorizationGrant:
		response, err = h.service.ExchangeAuthorizationCode(
			r.Context(), form.Get("client_id"), form.Get("code"), form.Get("redirect_uri"), form.Get("code_verifier"),
		)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "unsupported grant_type")
		return
	}
	writeResult(w, response, err)
}

func (h *Handler) userInfo(w http.ResponseWriter, r *http.Request) {
	response, err := h.service.UserInfo(r.Context(), bearerToken(r))
	writeResult(w, response, err)
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	formToken, clientID, ok := revokeForm(form)
	if !ok {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "revocation request is invalid")
		return
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	bearer := bearerToken(r)
	if authorization != "" && bearer == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "authorization header is invalid")
		return
	}
	if (formToken == "") == (bearer == "") {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "provide the token in exactly one location")
		return
	}
	if formToken == "" {
		formToken = bearer
	}
	if err := h.service.Revoke(r.Context(), formToken, clientID); err != nil {
		writeResult(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func revokeForm(form url.Values) (token, clientID string, ok bool) {
	for key, values := range form {
		switch key {
		case "token", "client_id", "token_type_hint":
		default:
			return "", "", false
		}
		if len(values) != 1 {
			return "", "", false
		}
	}
	if hint := strings.TrimSpace(form.Get("token_type_hint")); hint != "" && hint != "access_token" {
		return "", "", false
	}
	token = strings.TrimSpace(form.Get("token"))
	clientID = strings.TrimSpace(form.Get("client_id"))
	return token, clientID, true
}

func (h *Handler) browserUser(w http.ResponseWriter, r *http.Request) (context.Context, string, context.CancelFunc, bool) {
	if h.authority != nil {
		ctx, cleanup, err := h.authority.AuthenticateBrowserAuthority(r.Context(), bearerToken(r))
		if err == nil && ctx != nil && cleanup != nil {
			admission, ok := contract4authority.FromContext(ctx)
			if ok && admission.AuthorityID() != "" && ctx.Err() == nil {
				return ctx, admission.AuthorityID(), cleanup, true
			}
		}
		if cleanup != nil {
			cleanup()
		}
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "a recent native sign-in is required")
		return nil, "", nil, false
	}
	ctx, userID, cleanup, err := h.service.AuthenticateBrowserContext(r.Context(), bearerToken(r))
	if err != nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "a valid Firebase ID token is required")
		return nil, "", nil, false
	}
	return ctx, userID, cleanup, true
}

func authorizeRequest(values url.Values) facade4oauth.AuthorizeRequest {
	return facade4oauth.AuthorizeRequest{
		ClientID: values.Get("client_id"), RedirectURI: values.Get("redirect_uri"), Scopes: strings.Fields(values.Get("scope")),
		State: values.Get("state"), CodeChallenge: values.Get("code_challenge"), CodeChallengeMethod: values.Get("code_challenge_method"),
	}
}

func readForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		writeOAuthError(w, http.StatusUnsupportedMediaType, "invalid_request", "application/x-www-form-urlencoded required")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err = r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return nil, false
	}
	return r.PostForm, true
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeOAuthError(w, http.StatusUnsupportedMediaType, "invalid_request", "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	decoder := jsontext.NewDecoder(r.Body)
	if err := json.UnmarshalDecode(decoder, value, jsonv1.DefaultOptionsV1(), json.RejectUnknownMembers(true)); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return false
	}
	if err := json.UnmarshalDecode(decoder, new(any), jsonv1.DefaultOptionsV1()); !errors.Is(err, io.EOF) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "JSON body must contain one value")
		return false
	}
	return true
}

func bearerToken(r *http.Request) string {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func writeResult(w http.ResponseWriter, response any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, response)
		return
	}
	switch {
	case errors.Is(err, facade4oauth.ErrInvalidClient):
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unknown OAuth client")
	case errors.Is(err, facade4oauth.ErrInvalidScope):
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", "scope is not allowed for this client")
	case errors.Is(err, facade4oauth.ErrInvalidRedirectURI):
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "redirect_uri is not registered for this client")
	case errors.Is(err, facade4oauth.ErrAuthorizationPending):
		writeOAuthError(w, http.StatusBadRequest, "authorization_pending", "authorization is still pending")
	case errors.Is(err, facade4oauth.ErrSlowDown):
		writeOAuthError(w, http.StatusBadRequest, "slow_down", "polling is faster than the permitted interval")
	case errors.Is(err, facade4oauth.ErrAuthorizationDenied):
		writeOAuthError(w, http.StatusBadRequest, "access_denied", "the user denied this authorization")
	case errors.Is(err, facade4oauth.ErrExpired):
		writeOAuthError(w, http.StatusBadRequest, "expired_token", "authorization expired")
	case errors.Is(err, facade4oauth.ErrInvalidGrant), errors.Is(err, facade4oauth.ErrRevoked), errors.Is(err, facade4oauth.ErrNotFound):
		writeOAuthError(w, http.StatusUnauthorized, "invalid_grant", "authorization is invalid or revoked")
	case errors.Is(err, facade4oauth.ErrConflict):
		writeOAuthError(w, http.StatusConflict, "invalid_grant", "authorization was already used")
	default:
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "authorization service is unavailable")
	}
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.MarshalEncode(jsontext.NewEncoder(w), value, jsonv1.DefaultOptionsV1())
}
