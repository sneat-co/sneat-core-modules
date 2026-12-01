package api4sso

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodePreservesLegacyMatchingAndStream(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"NAME":"first","name":"last"} {"ignored":true}`))
	request.Header.Set("Content-Type", "application/json")
	var value struct {
		Name string `json:"name"`
	}
	if !decode(httptest.NewRecorder(), request, &value) || value.Name != "last" {
		t.Fatalf("decoded Name = %q, want last", value.Name)
	}
}
