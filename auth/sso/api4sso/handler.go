// Copyright 2026 Sneat.app

package api4sso

import (
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/rate4sso"
	"github.com/sneat-co/sneat-go-core/extension"
)

func RegisterHTTPRoutes(handle extension.HTTPHandleFunc, service *facade4sso.Service, authenticator facade4sso.Authenticator) error {
	handler, err := NewHandler(service, authenticator)
	if err != nil {
		return err
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/v0/sso/discover"},
		{http.MethodGet, "/v0/sso/config"},
		{http.MethodPost, "/v0/sso/config"},
		{http.MethodDelete, "/v0/sso/config"},
		{http.MethodPost, "/v0/sso/config/disable"},
		{http.MethodPost, "/v0/sso/domain/challenge"},
		{http.MethodPost, "/v0/sso/domain/verify"},
		{http.MethodPost, "/v0/sso/activation/start"},
		{http.MethodPost, "/v0/sso/login/start"},
		{http.MethodGet, "/v0/sso/callback"},
		{http.MethodGet, "/v0/sso/saml/metadata"},
		{http.MethodPost, "/v0/sso/saml/acs"},
		{http.MethodPost, "/v0/sso/session/exchange"},
	} {
		handle(route.method, route.path, handler.ServeHTTP)
	}
	return nil
}

type Handler struct {
	service       *facade4sso.Service
	authenticator facade4sso.Authenticator
	mux           *http.ServeMux
	limiter       rate4sso.Limiter
}

func NewHandler(service *facade4sso.Service, authenticator facade4sso.Authenticator) (*Handler, error) {
	if service == nil || authenticator == nil {
		return nil, errors.New("SSO HTTP handler dependencies are incomplete")
	}
	return NewHandlerWithLimiter(service, authenticator, rate4sso.NewMemoryLimiter(nil))
}

func NewHandlerWithLimiter(service *facade4sso.Service, authenticator facade4sso.Authenticator, limiter rate4sso.Limiter) (*Handler, error) {
	if service == nil || authenticator == nil || limiter == nil {
		return nil, errors.New("SSO HTTP handler dependencies are incomplete")
	}
	h := &Handler{service: service, authenticator: authenticator, mux: http.NewServeMux(), limiter: limiter}
	h.mux.HandleFunc("POST /v0/sso/discover", h.discover)
	h.mux.HandleFunc("GET /v0/sso/config", h.getConfig)
	h.mux.HandleFunc("POST /v0/sso/config", h.saveConfig)
	h.mux.HandleFunc("DELETE /v0/sso/config", h.deleteConfig)
	h.mux.HandleFunc("POST /v0/sso/config/disable", h.disableConfig)
	h.mux.HandleFunc("POST /v0/sso/domain/challenge", h.domainChallenge)
	h.mux.HandleFunc("POST /v0/sso/domain/verify", h.verifyDomain)
	h.mux.HandleFunc("POST /v0/sso/activation/start", h.startActivation)
	h.mux.HandleFunc("POST /v0/sso/login/start", h.startLogin)
	h.mux.HandleFunc("GET /v0/sso/callback", h.callback)
	h.mux.HandleFunc("GET /v0/sso/saml/metadata", h.samlMetadata)
	h.mux.HandleFunc("POST /v0/sso/saml/acs", h.samlACS)
	h.mux.HandleFunc("POST /v0/sso/session/exchange", h.exchange)
	return h, nil
}

func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	if limit, public := publicEndpointLimit(request.Method, request.URL.Path); public {
		clientKey := hashedClientKey(request)
		if allowed, retry := h.limiter.Allow(request.URL.Path, clientKey, limit, time.Minute); !allowed {
			response.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
			writeJSON(response, http.StatusTooManyRequests, map[string]string{"error": "too many SSO requests"})
			return
		}
		if allowed, retry := h.limiter.Allow(request.URL.Path, "all", limit*20, time.Minute); !allowed {
			response.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
			writeJSON(response, http.StatusTooManyRequests, map[string]string{"error": "too many SSO requests"})
			return
		}
	}
	h.mux.ServeHTTP(response, request)
}

func (h *Handler) discover(response http.ResponseWriter, request *http.Request) {
	var input dto4sso.DiscoverRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.DiscoverForHost(request.Context(), input.Email, input.LoginHost)
	writeResult(response, result, err)
}

func (h *Handler) getConfig(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	result, err := h.service.GetConfig(request.Context(), userID, request.URL.Query().Get("spaceID"))
	writeResult(response, result, err)
}

func (h *Handler) saveConfig(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	var input dto4sso.ConfigRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.SaveConfig(request.Context(), userID, input)
	writeResult(response, result, err)
}

func (h *Handler) domainChallenge(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	var input dto4sso.DomainChallengeRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.PrepareDomain(request.Context(), userID, input)
	writeResult(response, result, err)
}

func (h *Handler) verifyDomain(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	var input dto4sso.SpaceRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.VerifyDomain(request.Context(), userID, input.SpaceID)
	writeResult(response, result, err)
}

func (h *Handler) disableConfig(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	var input dto4sso.SpaceRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.Disable(request.Context(), userID, input.SpaceID)
	writeResult(response, result, err)
}

func (h *Handler) deleteConfig(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	err := h.service.Delete(request.Context(), userID, request.URL.Query().Get("spaceID"))
	writeResult(response, map[string]bool{"deleted": err == nil}, err)
}

func (h *Handler) startActivation(response http.ResponseWriter, request *http.Request) {
	userID, ok := h.requireUser(response, request)
	if !ok {
		return
	}
	var input dto4sso.ActivationStartRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.StartActivationForApplication(request.Context(), userID, input.SpaceID, input.ApplicationBaseURL)
	writeResult(response, result, err)
}

func (h *Handler) startLogin(response http.ResponseWriter, request *http.Request) {
	var input dto4sso.LoginStartRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.StartLoginForApplication(request.Context(), input.Email, input.LoginHost, input.ApplicationBaseURL)
	writeResult(response, result, err)
}

func (h *Handler) callback(response http.ResponseWriter, request *http.Request) {
	result, err := h.service.CompleteCallback(request.Context(), request.URL.Query().Get("state"), request.URL.Query().Get("code"))
	if err != nil {
		// Never include provider responses, claims, codes, or tokens in logs.
		slog.WarnContext(request.Context(), "SSO callback rejected", "error", safeError(err))
		writeError(response, err)
		return
	}
	http.Redirect(response, request, result.RedirectURL, http.StatusSeeOther)
}

func (h *Handler) samlMetadata(response http.ResponseWriter, _ *http.Request) {
	metadata, err := h.service.SAMLMetadata()
	if err != nil {
		writeError(response, err)
		return
	}
	response.Header().Set("Content-Type", "application/samlmetadata+xml")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(metadata)
}

func (h *Handler) samlACS(response http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(response, request.Body, 2<<20)
	result, err := h.service.CompleteSAMLCallback(request.Context(), request)
	if err != nil {
		slog.WarnContext(request.Context(), "SAML callback rejected", "error", safeError(err))
		writeError(response, err)
		return
	}
	http.Redirect(response, request, result.RedirectURL, http.StatusSeeOther)
}

func (h *Handler) exchange(response http.ResponseWriter, request *http.Request) {
	var input dto4sso.ExchangeRequest
	if !decode(response, request, &input) {
		return
	}
	result, err := h.service.Exchange(request.Context(), input.Code, input.BrowserBinding)
	writeResult(response, result, err)
}

func (h *Handler) requireUser(response http.ResponseWriter, request *http.Request) (string, bool) {
	userID, err := h.authenticator.Authenticate(request)
	if err != nil || strings.TrimSpace(userID) == "" {
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return "", false
	}
	return userID, true
}

func decode(response http.ResponseWriter, request *http.Request, value any) bool {
	if contentType := request.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		writeJSON(response, http.StatusUnsupportedMediaType, map[string]string{"error": "application/json required"})
		return false
	}
	if err := json.UnmarshalDecode(jsontext.NewDecoder(io.LimitReader(request.Body, 1<<20)), value, jsonv1.DefaultOptionsV1(), json.RejectUnknownMembers(true)); err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]string{"error": "invalid JSON request"})
		return false
	}
	return true
}

func writeResult(response http.ResponseWriter, value any, err error) {
	if err != nil {
		writeError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, value)
}

func writeError(response http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "SSO request failed"
	code := ""
	switch {
	case errors.Is(err, facade4sso.ErrPaymentRequired):
		status, message, code = http.StatusPaymentRequired, facade4sso.ErrPaymentRequired.Error(), "sso_payment_required"
	case errors.Is(err, facade4sso.ErrAccessUnavailable):
		status, message, code = http.StatusServiceUnavailable, facade4sso.ErrAccessUnavailable.Error(), "sso_access_unavailable"
	case errors.Is(err, facade4sso.ErrAccountEmailUnconfirmed):
		status, message, code = http.StatusConflict, facade4sso.ErrAccountEmailUnconfirmed.Error(), "sso_account_email_unconfirmed"
	case errors.Is(err, facade4sso.ErrInvalidInput), errors.Is(err, facade4sso.ErrInvalidFlow):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, facade4sso.ErrNotFound):
		status, message = http.StatusNotFound, "SSO is not configured"
	case errors.Is(err, facade4sso.ErrForbidden):
		status, message = http.StatusForbidden, "space owner or admin access required"
	case errors.Is(err, facade4sso.ErrDomainClaimed), errors.Is(err, facade4sso.ErrIdentityClaimed):
		status, message = http.StatusConflict, err.Error()
	}
	body := map[string]string{"error": message}
	if code != "" {
		body["code"] = code
	}
	writeJSON(response, status, body)
}

func safeError(err error) string {
	if errors.Is(err, facade4sso.ErrInvalidFlow) {
		return facade4sso.ErrInvalidFlow.Error()
	}
	if errors.Is(err, facade4sso.ErrAccountEmailUnconfirmed) {
		return "account email is not confirmed"
	}
	return "enterprise identity validation failed"
}

func publicEndpointLimit(method, path string) (int, bool) {
	switch method + " " + path {
	case "POST /v0/sso/discover":
		return 60, true
	case "POST /v0/sso/login/start":
		return 20, true
	case "GET /v0/sso/callback", "POST /v0/sso/saml/acs", "POST /v0/sso/session/exchange":
		return 30, true
	case "GET /v0/sso/saml/metadata":
		return 120, true
	default:
		return 0, false
	}
}

func hashedClientKey(request *http.Request) string {
	address := strings.TrimSpace(request.Header.Get("X-Forwarded-For"))
	if first, _, ok := strings.Cut(address, ","); ok {
		address = strings.TrimSpace(first)
	}
	if address == "" {
		address = request.RemoteAddr
		if host, _, err := net.SplitHostPort(address); err == nil {
			address = host
		}
	}
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:16])
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.MarshalEncode(jsontext.NewEncoder(response), value, jsonv1.DefaultOptionsV1())
}
