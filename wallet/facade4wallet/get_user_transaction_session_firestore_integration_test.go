//go:build integration

// Copyright 2026 Sneat
package facade4wallet

import (
	"fmt"
	"testing"
	"time"
)

func TestGetUserTransactionInSessionFirestoreIsolation(t *testing.T) {
	selectedTransactionSessionRoundtrip(t, providerEmulatorDB(t), fmt.Sprintf("selected-session-%d", time.Now().UnixNano()))
}
