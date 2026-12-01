package api4aicloud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
)

func TestErrorResponsePreservesLegacyJSON(t *testing.T) {
	var expected bytes.Buffer
	value := cloudproto.ErrorResponse{Error: ai.Error{Code: "invalid", Message: "<invalid>&"}}
	if err := json.NewEncoder(&expected).Encode(value); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	writeErrorResponse(response, http.StatusBadRequest, value.Error.Code, value.Error.Message)
	if response.Code != http.StatusBadRequest || !bytes.Equal(response.Body.Bytes(), expected.Bytes()) {
		t.Fatalf("response = %d %q, want 400 %q", response.Code, response.Body.Bytes(), expected.Bytes())
	}
}
