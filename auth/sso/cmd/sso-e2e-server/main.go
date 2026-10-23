// Copyright 2026 Sneat.app

package main

import (
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/sso/testoidc"
)

var (
	listenAndServe = http.ListenAndServe
	logFatal       = log.Fatal
	testoidcNew    = testoidc.New
)

func run(authEmulatorURL string, startServer func(addr string, handler http.Handler) error) error {
	if authEmulatorURL == "" {
		authEmulatorURL = "http://127.0.0.1:9099"
	}
	server, err := testoidcNew(authEmulatorURL)
	if err != nil {
		return err
	}
	log.Printf("SSO E2E provider and API listening on %s", testoidc.BaseURL)
	return startServer(testoidc.Address, server.Handler)
}

func main() {
	authEmulatorURL := strings.TrimSpace(os.Getenv("FIREBASE_AUTH_EMULATOR_URL"))
	if err := run(authEmulatorURL, listenAndServe); err != nil {
		logFatal(err)
	}
}
