package dal4wallet

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

func TestNewHoldEntry(t *testing.T) {
	dbo := &dbo4wallet.WalletHoldDbo{
		Scope:    "committedme",
		Amount:   1000,
		State:    dbo4wallet.HoldStateHeld,
		Ref:      "session_hold:s1:c1",
		Currency: "committedme:EUR",
	}
	dbo.CreatedAt = time.Now()

	entry := NewHoldEntry("u1", "hold_123", dbo)
	if entry.ID != "hold_123" {
		t.Fatalf("entry ID = %s, want hold_123", entry.ID)
	}
	key := entry.Record.Key()
	if key.Collection() != HoldsCollection {
		t.Fatalf("collection = %s, want %s", key.Collection(), HoldsCollection)
	}
	if entry.Data.Amount != 1000 || entry.Data.Scope != "committedme" {
		t.Fatalf("entry data mismatch: %+v", entry.Data)
	}

	adapted := NewHoldEntryFromRecord(entry.Record)
	if adapted.ID != "hold_123" || adapted.Data.Amount != 1000 {
		t.Fatalf("adapted entry mismatch: %+v", adapted.Data)
	}
}
