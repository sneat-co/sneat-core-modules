package api4oauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadJSONPreservesLegacyMatchingAndStrictTail(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
	}{
		{`{"NAME":"first","name":"last"}`, true},
		{`{"name":"last","unknown":true}`, false},
		{`{"name":"last"} {}`, false},
	} {
		t.Run(test.body, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			var value struct {
				Name string `json:"name"`
			}
			if got := readJSON(httptest.NewRecorder(), request, &value); got != test.want {
				t.Fatalf("readJSON = %v, want %v", got, test.want)
			}
			if test.want && value.Name != "last" {
				t.Fatalf("Name = %q, want last", value.Name)
			}
		})
	}
}
