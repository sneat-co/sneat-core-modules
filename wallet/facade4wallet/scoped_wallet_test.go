package facade4wallet

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestGetScopedWalletItem(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	userID := "u1"
	fctx := facade.NewContextWithUserID(withDB(db, nil), userID)

	// Reject non-scoped currency
	if _, err := GetScopedWalletItem(fctx, "EUR"); err == nil {
		t.Fatal("want error for unscoped EUR")
	}
	if _, err := GetScopedWalletItem(fctx, dbo4wallet.GameCoinCurrency); err == nil {
		t.Fatal("want error for game currency")
	}

	// Missing user returns zero snapshot without error
	item, err := GetScopedWalletItem(fctx, "committedme:EUR")
	if err != nil || item.Balance != 0 || item.Held != 0 {
		t.Fatalf("missing user: item=%+v, err=%v", item, err)
	}

	// Seed user with committedme:EUR
	seedInvoiceUser(t, db, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := db.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance:        500,
			Held:           200,
			CashIn:         1000,
			CashOut:        300,
			OverdraftLimit: 1000,
			Seq:            7,
		},
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}

	got, err := GetScopedWalletItem(fctx, "committedme:EUR")
	if err != nil {
		t.Fatalf("GetScopedWalletItem: %v", err)
	}
	if got.Balance != 500 || got.Held != 200 || got.Available != 300 || got.Seq != 7 || got.CashIn != 1000 || got.CashOut != 300 || got.Withdrawable != 700 || got.OverdraftLimit != 1000 {
		t.Fatalf("unexpected snapshot: %+v", got)
	}
}

func TestGetUserWalletMove(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	userID := "u1"
	fctx := facade.NewContextWithUserID(withDB(db, nil), userID)

	// Empty idempotency key
	if _, err := GetUserWalletMove(fctx, ""); err == nil {
		t.Fatal("want error on empty idempotency key")
	}

	// Seed a transaction row and an idempotency record referencing it
	now := time.Now()
	txID := "txn_001"
	dbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -250,
		Balance:   750,
		Scope:     "committedme",
		Seq:       3,
	}
	dbo.CreatedAt = now
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, dbo)

	idemKey := newWalletIdempotencyKey(userID, "cm:charge:1")
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "debit",
		Operation:     dbo4wallet.OpCmCharge,
		Currency:      "committedme:EUR",
		Amount:        250,
		TransactionID: txID,
	}
	idemDbo.CreatedAt = now

	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, txnEntry.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo))
	}); err != nil {
		t.Fatal(err)
	}

	// Lookup by idempotency key
	entry, err := GetUserWalletMove(fctx, "cm:charge:1")
	if err != nil {
		t.Fatalf("GetUserWalletMove by idemKey: %v", err)
	}
	if entry.ID != txID || entry.Data.Amount != -250 || entry.Data.Seq != 3 {
		t.Fatalf("entry mismatch: %+v", entry.Data)
	}

	// Lookup by direct transaction ID
	directEntry, err := GetUserWalletMove(fctx, txID)
	if err != nil {
		t.Fatalf("GetUserWalletMove by txID: %v", err)
	}
	if directEntry.ID != txID {
		t.Fatalf("directEntry mismatch: %+v", directEntry)
	}

	// Lookup non-existent
	if _, err := GetUserWalletMove(fctx, "ghost_key"); err == nil {
		t.Fatal("want error for ghost key")
	}
}

func TestUpdateWalletItemBounds(t *testing.T) {
	// Scoped currency
	scopedItem := dbo4wallet.WalletItem{Balance: 200, Seq: 1}
	if err := updateWalletItemBounds(&scopedItem, "committedme:EUR", 1000); err != nil {
		t.Fatal(err)
	}
	if scopedItem.OverdraftLimit != 1000 || scopedItem.Seq != 2 {
		t.Fatalf("scoped positive: overdraftLimit=%d seq=%d", scopedItem.OverdraftLimit, scopedItem.Seq)
	}

	// Scoped with large negative balance
	scopedNeg := dbo4wallet.WalletItem{Balance: -1500, Seq: 2}
	if err := updateWalletItemBounds(&scopedNeg, "committedme:EUR", 1000); err != nil {
		t.Fatal(err)
	}
	if scopedNeg.OverdraftLimit != 1500 || scopedNeg.Seq != 3 {
		t.Fatalf("scoped negative: overdraftLimit=%d seq=%d", scopedNeg.OverdraftLimit, scopedNeg.Seq)
	}

	// Plain currency with negative balance
	plainNeg := dbo4wallet.WalletItem{Balance: -800, Seq: 5}
	if err := updateWalletItemBounds(&plainNeg, "EUR", 0); err != nil {
		t.Fatal(err)
	}
	if plainNeg.OverdraftLimit != 800 || plainNeg.Seq != 6 {
		t.Fatalf("plain negative: overdraftLimit=%d seq=%d", plainNeg.OverdraftLimit, plainNeg.Seq)
	}

	// Plain currency recovered to positive balance
	plainPos := dbo4wallet.WalletItem{Balance: 100, OverdraftLimit: 800, Seq: 6}
	if err := updateWalletItemBounds(&plainPos, "EUR", 0); err != nil {
		t.Fatal(err)
	}
	if plainPos.OverdraftLimit != 0 || plainPos.Seq != 7 {
		t.Fatalf("plain positive: overdraftLimit=%d seq=%d", plainPos.OverdraftLimit, plainPos.Seq)
	}

	// Game currency
	gameItem := dbo4wallet.WalletItem{Balance: 50, OverdraftLimit: 100, Seq: 1}
	if err := updateWalletItemBounds(&gameItem, dbo4wallet.GameCoinCurrency, 0); err != nil {
		t.Fatal(err)
	}
	if gameItem.OverdraftLimit != 0 || gameItem.Seq != 2 {
		t.Fatalf("game: overdraftLimit=%d seq=%d", gameItem.OverdraftLimit, gameItem.Seq)
	}
}
