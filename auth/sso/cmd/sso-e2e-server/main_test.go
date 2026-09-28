// Copyright 2026 Sneat.app

package main

import (
	"errors"
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/sso/testoidc"
)

func TestRun(t *testing.T) {
	// Test empty URL
	called := false
	startServer := func(addr string, handler http.Handler) error {
		called = true
		return nil
	}
	if err := run("", startServer); err != nil {
		t.Fatalf("run(\"\") error = %v", err)
	}
	if !called {
		t.Fatal("expected startServer to be called")
	}

	// Test non-empty URL
	called = false
	if err := run("http://localhost:9099", startServer); err != nil {
		t.Fatalf("run non-empty error = %v", err)
	}
	if !called {
		t.Fatal("expected startServer to be called")
	}

	// Test testoidcNew error
	origNew := testoidcNew
	defer func() { testoidcNew = origNew }()
	testoidcNew = func(authEmulatorURL string) (*testoidc.Server, error) {
		return nil, errors.New("simulated new error")
	}
	if err := run("", startServer); err == nil {
		t.Fatal("expected error from testoidcNew")
	}
}

func TestMain(t *testing.T) {
	origServer := listenAndServe
	origFatal := logFatal
	defer func() {
		listenAndServe = origServer
		logFatal = origFatal
	}()

	listenAndServe = func(addr string, handler http.Handler) error {
		return nil
	}
	fatalCalled := false
	logFatal = func(v ...any) {
		fatalCalled = true
	}

	// Test successful main run
	main()
	if fatalCalled {
		t.Fatal("expected main to succeed without fatal")
	}

	// Test main fatal branch
	listenAndServe = func(addr string, handler http.Handler) error {
		return errors.New("server error")
	}
	main()
	if !fatalCalled {
		t.Fatal("expected logFatal to be called")
	}
}
