package dal4wallet

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestNewTransactionID_SortableAndUnique(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	t1 := t0.Add(time.Second)

	a := NewTransactionID(t0)
	b := NewTransactionID(t0) // same instant → must still differ (random suffix)
	c := NewTransactionID(t1) // later instant → must sort after a

	if len(a) != 19+1+8 { // 19-digit nanos + "-" + 8 random
		t.Fatalf("unexpected id shape %q (len %d)", a, len(a))
	}
	if a == b {
		t.Fatalf("same-instant ids collided: %q", a)
	}
	if a >= c {
		t.Fatalf("ids not time-sortable: %q should be < %q", a, c)
	}
}

func TestNewTransactionEntry_RoundTrip(t *testing.T) {
	dbo := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeDebit, Currency: "EUR", Amount: -10, Balance: 90}
	// WalletTransactionDbo.Validate() requires createdAt. dalgo v0.64 runs
	// record validation in the framework write pipeline, so the in-memory
	// adapter no longer accepts an incomplete record on insert.
	dbo.CreatedAt = time.Now()
	id := "0001700000000000000-abcd1234"
	entry := NewTransactionEntry("u1", id, dbo)
	if entry.ID != id {
		t.Fatalf("entry.ID = %q, want %q", entry.ID, id)
	}
	if entry.Key.ID.(string) != id {
		t.Fatalf("key ID = %v, want %q", entry.Key.ID, id)
	}
	if entry.Data != dbo {
		t.Fatal("entry.Data is not the passed dbo")
	}

	// Insert then Get so the record is in a "retrieved" state, then adapt it back
	// into a typed entry (NewTransactionEntryFromRecord is for loaded records).
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	loaded := record.NewRecordWithData(newTransactionKey("u1", id), &dbo4wallet.WalletTransactionDbo{})
	if err := db.Get(ctx, loaded); err != nil {
		t.Fatalf("get: %v", err)
	}
	back := NewTransactionEntryFromRecord(loaded)
	if back.ID != id || back.Data.Amount != -10 {
		t.Fatalf("round-trip mismatch: id=%q amount=%d", back.ID, back.Data.Amount)
	}
}
