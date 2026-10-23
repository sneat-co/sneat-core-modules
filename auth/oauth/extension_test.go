// Copyright 2026 Sneat.app

package oauth

import (
	"bytes"
	"net/http"
	"reflect"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/api4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/extension"
)

func TestExtensionRegistersFirebaseAuthDomainAsKnownHost(t *testing.T) {
	config := Extension(nil, api4oauth.FirebaseWebConfig{AuthDomain: "auth.sneat.co"})
	if got, want := config.KnownHosts(), []string{"auth.sneat.co"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("known hosts=%v, want %v", got, want)
	}
}

func TestExtensionRegistersOAuthHostAndAuthDomainAsKnownHostsWhenSplit(t *testing.T) {
	config := Extension(nil, api4oauth.FirebaseWebConfig{AuthDomain: "auth.sneat.co", OAuthHost: "oauth.sneat.co"})
	if got, want := config.KnownHosts(), []string{"oauth.sneat.co", "auth.sneat.co"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("known hosts=%v, want %v", got, want)
	}
}

func TestExtensionRegisterRoutes(t *testing.T) {
	validWeb := api4oauth.FirebaseWebConfig{
		ProjectID:         "sneat-eur3-1",
		AuthDomain:        "auth.sneat.co",
		APIKey:            "key",
		AppID:             "app",
		MessagingSenderID: "sender",
		OriginSecret:      bytes.Repeat([]byte{1}, 32),
	}
	handle := func(method, path string, handler http.HandlerFunc) {}

	// Test success path
	cfg := Extension(&facade4oauth.Service{}, validWeb)
	cfg.Register(extension.NewModuleRegistrationArgs(handle, nil))

	// Test panic path
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil service in RegisterRoutes, got nil")
		}
	}()
	cfgPanic := Extension(nil, validWeb)
	cfgPanic.Register(extension.NewModuleRegistrationArgs(handle, nil))
}
