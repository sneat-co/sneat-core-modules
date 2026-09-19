// Copyright 2026 Sneat.app

package api4oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type handlerIssuer struct{}

func (handlerIssuer) IssueCustomToken(context.Context, string, map[string]any) (string, error) {
	return "custom-token", nil
}

type handlerVerifier struct{}

func (handlerVerifier) VerifyIDToken(context.Context, string) (facade4oauth.VerifiedIdentity, error) {
	return facade4oauth.VerifiedIdentity{UserID: "uid"}, nil
}

func TestHandlerDeviceStartAndPendingTokenContract(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(service)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"client_id": {const4oauth.ClientIDDataTugCLI}, "device_name": {"CI runner"}}
	request := httptest.NewRequest(http.MethodPost, "/oauth/device/code", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("start status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	var started facade4oauth.DeviceStartResponse
	if err = json.Unmarshal(response.Body.Bytes(), &started); err != nil || started.DeviceCode == "" {
		t.Fatalf("start response=%+v err=%v", started, err)
	}
	tokenForm := url.Values{
		"grant_type": {const4oauth.DeviceGrantType}, "client_id": {const4oauth.ClientIDDataTugCLI}, "device_code": {started.DeviceCode},
	}
	request = httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "authorization_pending") {
		t.Fatalf("pending status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAuthorizeRejectsUnregisteredRedirect(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, _ := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	handler, _ := NewHandler(service)
	request := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=sneat-web&redirect_uri=https%3A%2F%2Fevil.test%2Fcallback", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "redirect_uri") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestBrowserPagesUseFirebaseWithoutPuttingTokensInURLs(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, _ := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	handler, _ := NewHandler(service)
	for _, path := range []string{"/device?user_code=ABCD-EFGH", "/oauth/authorize?client_id=sneat-web"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Accept", "text/html")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "/__/firebase/init.json") || !strings.Contains(body, "Authorization':'Bearer '") {
			t.Fatalf("page %s status=%d body=%s", path, response.Code, body)
		}
		for _, forbidden := range []string{"id_token=", "access_token=", "refresh_token="} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("page %s contains forbidden token URL pattern %q", path, forbidden)
			}
		}
	}
}
