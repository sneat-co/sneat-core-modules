// Copyright 2026 Sneat.app

package sso

import (
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-go-core/extension"
)

type dummyAuth struct{}

func (dummyAuth) Authenticate(r *http.Request) (string, error) {
	return "user1", nil
}

func TestExtension(t *testing.T) {
	handle := func(method, path string, handler http.HandlerFunc) {}

	// Test success path
	cfg := Extension(&facade4sso.Service{}, dummyAuth{})
	if cfg == nil {
		t.Fatal("Extension() returned nil")
	}
	cfg.Register(extension.NewModuleRegistrationArgs(handle, nil))

	// Test panic path
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil service in RegisterRoutes, got nil")
		}
	}()
	cfgPanic := Extension(nil, nil)
	cfgPanic.Register(extension.NewModuleRegistrationArgs(handle, nil))
}
