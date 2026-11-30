// Copyright 2026 Sneat
package api4notificator

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestRegisterHttpRoutes(t *testing.T) {
	routes := make(map[string]bool)
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) {
		routes[method+" "+path] = true
	})
	expected := []string{
		"POST /v0/notificator/mark_notification_read",
		"POST /v0/notificator/mark_all_notifications_read",
		"GET /v0/notificator/preferences",
		"POST /v0/notificator/preferences",
	}
	for _, r := range expected {
		if !routes[r] {
			t.Errorf("missing expected route: %s", r)
		}
	}
}

func TestHandlers_AuthError(t *testing.T) {
	origVerifyBody := verifyAuthenticatedRequestAndDecodeBody
	origVerify := verifyAuthenticatedRequest
	t.Cleanup(func() {
		verifyAuthenticatedRequestAndDecodeBody = origVerifyBody
		verifyAuthenticatedRequest = origVerify
	})

	verifyAuthenticatedRequestAndDecodeBody = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions, target facade.Request) (facade.ContextWithUser, error) {
		return nil, errors.New("auth/decode error")
	}
	verifyAuthenticatedRequest = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return nil, errors.New("auth error")
	}

	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_notification_read", nil)
	w := httptest.NewRecorder()
	httpPostMarkNotificationRead(w, req)

	req = httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_all_notifications_read", nil)
	w = httptest.NewRecorder()
	httpPostMarkAllNotificationsRead(w, req)

	req = httptest.NewRequest(http.MethodGet, "/v0/notificator/preferences", nil)
	w = httptest.NewRecorder()
	httpGetNotificationPreferences(w, req)

	req = httptest.NewRequest(http.MethodPost, "/v0/notificator/preferences", nil)
	w = httptest.NewRecorder()
	httpPostNotificationPreferences(w, req)
}
