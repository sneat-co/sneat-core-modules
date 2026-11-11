//go:build integration

// Copyright 2026 Sneat
package facade4wallet

import (
	"fmt"
	"testing"
	"time"
)

func TestGetUserTopupByChargeInSessionFirestoreIsolation(t *testing.T) {
	chargeLookupPersistedRoundtrip(t, providerEmulatorDB(t), fmt.Sprintf("charge-session-%d", time.Now().UnixNano()))
}
