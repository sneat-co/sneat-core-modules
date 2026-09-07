package common4all

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/strongo/strongoapp"
)

func TestJsonToResponsePreservesValidatedAccessControlOrigin(t *testing.T) {
	const origin = "https://localhost:4222"
	response := httptest.NewRecorder()
	response.Header().Set("Access-Control-Allow-Origin", origin)

	JsonToResponse(context.Background(), response, map[string]string{"status": "ok"})

	if got, want := response.Header().Values("Access-Control-Allow-Origin"), []string{origin}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Access-Control-Allow-Origin values = %q, want %q", got, want)
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func TestMarkResponseAsJsonDefaultsAccessControlOriginForStandaloneHandler(t *testing.T) {
	header := make(http.Header)

	MarkResponseAsJson(header)

	if got, want := header.Values("Access-Control-Allow-Origin"), []string{"*"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Access-Control-Allow-Origin values = %q, want %q", got, want)
	}
}

func TestGetEnvironment(t *testing.T) {
	tests := []struct {
		host string
		want string
	}{
		{host: "api.sneat.ws", want: "prod"},
		{host: "api.sneat.ws:443", want: "prod"},
		{host: "localhost:4300", want: strongoapp.LocalHostEnv},
		{host: "sneat-api.dev.localhost:4300", want: strongoapp.LocalHostEnv},
		{host: "127.0.0.1:4300", want: strongoapp.LocalHostEnv},
		{host: "[::1]:4300", want: strongoapp.LocalHostEnv},
	}
	for _, test := range tests {
		t.Run(test.host, func(t *testing.T) {
			request := httptest.NewRequest("GET", "https://"+test.host+"/", nil)
			if got := GetEnvironment(request); got != test.want {
				t.Fatalf("GetEnvironment() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestGetEnvironmentRejectsUnknownHost(t *testing.T) {
	request := httptest.NewRequest("GET", "https://example.test/", nil)
	defer func() {
		if recover() == nil {
			t.Fatal("GetEnvironment() did not panic for an unknown host")
		}
	}()
	GetEnvironment(request)
}
