package common4all

import (
	"net/http/httptest"
	"testing"

	"github.com/strongo/strongoapp"
)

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
