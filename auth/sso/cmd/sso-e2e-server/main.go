// Copyright 2026 Sneat.app

package main

import (
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/sso/testoidc"
)

func main() {
	authEmulatorURL := strings.TrimSpace(os.Getenv("FIREBASE_AUTH_EMULATOR_URL"))
	if authEmulatorURL == "" {
		authEmulatorURL = "http://127.0.0.1:9099"
	}
	server, err := testoidc.New(authEmulatorURL)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("SSO E2E provider and API listening on %s", testoidc.BaseURL)
	log.Fatal(http.ListenAndServe(testoidc.Address, server.Handler))
}
