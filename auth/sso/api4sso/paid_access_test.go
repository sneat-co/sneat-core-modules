// Copyright 2026 Sneat.app

package api4sso

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
)

func TestCodedHTTPErrorContract(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"paid end", facade4sso.ErrPaymentRequired, http.StatusPaymentRequired, "sso_payment_required"},
		{"unknown authority", facade4sso.ErrAccessUnavailable, http.StatusServiceUnavailable, "sso_access_unavailable"},
		{"unconfirmed account email", facade4sso.ErrAccountEmailUnconfirmed, http.StatusConflict, "sso_account_email_unconfirmed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeError(response, fmt.Errorf("private provider diagnostic: %w", test.err))
			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != test.status || body["code"] != test.code || body["error"] != test.err.Error() {
				t.Fatalf("status=%d body=%v", response.Code, body)
			}
			if strings.Contains(response.Body.String(), "private") {
				t.Fatal("error disclosed provider diagnostics")
			}
		})
	}
}
