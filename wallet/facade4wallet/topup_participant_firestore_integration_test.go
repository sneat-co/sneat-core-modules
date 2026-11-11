//go:build integration

package facade4wallet

import (
	"fmt"
	"testing"
	"time"
)

// Reuses the exact credit+participant+marker/replay roundtrip and existing
// owned-loopback Firestore fixture. Native SDK execution is a Root-owned gate.
func TestWalletTopupParticipantFirestoreAtomicRoundtrip(t *testing.T) {
	topupParticipantRoundtrip(t, providerEmulatorDB(t), fmt.Sprintf("topup-participant-sdk-%d", time.Now().UnixNano()))
}
