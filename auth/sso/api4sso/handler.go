// Copyright 2026 Sneat.app

package api4sso

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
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
		{http.MethodPost, "/v0/sso/activation/start"},
		{http.MethodPost, "/v0/sso/login/start"},
		{http.MethodGet, "/v0/sso/callback"},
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
}

func NewHandler(service *facade4sso.Service, authenticator facade4sso.Authenticator) (*Handler, error) {
	if service == nil || authenticator == nil {
		return nil, errors.New("SSO HTTP handler dependencies are incomplete")
	}
	h := &Handler{service: service, authenticator: authenticator, mux: http.NewServeMux()}
	h.mux.HandleFunc("POST /v0/sso/discover", h.discover)
	h.mux.HandleFunc("GET /v0/sso/config", h.getConfig)
	h.mux.HandleFunc("POST /v0/sso/config", h.saveConfig)
	h.mux.HandleFunc("POST /v0/sso/activation/start", h.startActivation)
	h.mux.HandleFunc("POST /v0/sso/login/start", h.startLogin)
	h.mux.HandleFunc("GET /v0/sso/callback", h.callback)
	h.mux.HandleFunc("POST /v0/sso/session/exchange", h.exchange)
	return h, nil
}

func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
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
	decoder := json.NewDecoder(io.LimitReader(request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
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
	switch {
	case errors.Is(err, facade4sso.ErrInvalidInput), errors.Is(err, facade4sso.ErrInvalidFlow):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, facade4sso.ErrNotFound):
		status, message = http.StatusNotFound, "SSO is not configured"
	case errors.Is(err, facade4sso.ErrForbidden):
		status, message = http.StatusForbidden, "space owner or admin access required"
	case errors.Is(err, facade4sso.ErrDomainClaimed), errors.Is(err, facade4sso.ErrIdentityClaimed):
		status, message = http.StatusConflict, err.Error()
	}
	writeJSON(response, status, map[string]string{"error": message})
}

func safeError(err error) string {
	if errors.Is(err, facade4sso.ErrInvalidFlow) {
		return facade4sso.ErrInvalidFlow.Error()
	}
	return "OIDC validation failed"
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}
