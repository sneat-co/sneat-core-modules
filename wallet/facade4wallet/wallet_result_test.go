package facade4wallet

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestWalletResultPersisted(t *testing.T) {
	walletResultRoundtrip(t, sneatcoretesting.NewMemoryDB(), "receipt-user")
}

// Also exercised by the real SDK integration test; all assertions reload rows.
func walletResultRoundtrip(t *testing.T, db dal.DB, userID string) {
	t.Helper()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	const currency = "committedme:EUR"
	seedInvoiceUser(t, db, userID)
	initPersistedWallet(t, db, userID, currency, 100, 0, 123, 7, 1000, 0)
	ctx := invoiceContext(db, userID)
	seq := 0
	hold := HoldInUserWalletRequest{Currency: currency, Amount: 40, HoldKey: "h", IdempotencyKey: "hold", ExpectedSeq: &seq}
	if _, _, _, err := HoldInUserWallet(ctx, hold); err != nil {
		t.Fatal(err)
	}
	want := dbo4wallet.WalletMoveResult{Balance: 100, Held: 40, Available: 60, CashIn: 123, CashOut: 7, Seq: 1}
	assertResult := func(key string, want dbo4wallet.WalletMoveResult) {
		t.Helper()
		entry, err := GetUserWalletMove(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Data.Result == nil || *entry.Data.Result != want {
			t.Fatalf("%s receipt = %+v, want %+v", key, entry.Data.Result, want)
		}
		// Mutating a returned object must not affect subsequent persistence reads.
		entry.Data.Result.Balance = 99999
	}
	assertResult("hold", want)
	if _, err := RecordProviderOutflow(ctx, WalletMoveRequest{Currency: currency, Amount: 130, IdempotencyKey: "provider", Operation: "dispute_withdrawal"}); err != nil {
		t.Fatal(err)
	}
	assertResult("provider", dbo4wallet.WalletMoveResult{Balance: -30, Held: 40, Available: -70, CashIn: 123, CashOut: 137, Seq: 2, Overdrawn: 30})
	if _, _, _, err := HoldInUserWallet(ctx, hold); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: %v", err)
	}
	assertResult("hold", want)
	seq = 2
	if _, _, _, err := ConsumeUserWalletHold(ctx, ConsumeUserWalletHoldRequest{Currency: currency, HoldKey: "h", IdempotencyKey: "consume", ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	assertResult("consume", dbo4wallet.WalletMoveResult{Balance: -70, Available: -70, CashIn: 123, CashOut: 137, Seq: 3, Overdrawn: 40})
	seq = 3
	if _, _, _, err := ReverseUserWalletMove(ctx, ReverseUserWalletMoveRequest{Currency: currency, OriginalKey: "consume", IdempotencyKey: "reverse", Amount: 40, ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	assertResult("reverse", dbo4wallet.WalletMoveResult{Balance: -30, Available: -30, CashIn: 123, CashOut: 137, Seq: 4, Recovered: 40})
	seq = 4
	if _, err := CreditUserWallet(ctx, WalletMoveRequest{Currency: currency, Amount: 50, IdempotencyKey: "credit", Operation: dbo4wallet.OpCmCredit, ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	assertResult("credit", dbo4wallet.WalletMoveResult{Balance: 20, Available: 20, CashIn: 123, CashOut: 137, Seq: 5, Recovered: 30})
	seq = 5
	hold.HoldKey = "h2"
	hold.IdempotencyKey = "hold2"
	hold.Amount = 10
	hold.ExpectedSeq = &seq
	if _, _, _, err := HoldInUserWallet(ctx, hold); err != nil {
		t.Fatal(err)
	}
	seq = 6
	if _, _, _, err := ReleaseUserWalletHold(ctx, ReleaseUserWalletHoldRequest{Currency: currency, HoldKey: "h2", IdempotencyKey: "release", ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	assertResult("release", dbo4wallet.WalletMoveResult{Balance: 20, Available: 20, CashIn: 123, CashOut: 137, Seq: 7})
	current, err := GetScopedWalletItem(ctx, currency)
	if err != nil || current.Seq != 7 {
		t.Fatalf("current = %+v, %v", current, err)
	}
	assertResult("hold", want)
	txID, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Currency: currency, Amount: 15, PaymentProviderChargeID: "receipt-topup-" + userID})
	if err != nil {
		t.Fatal(err)
	}
	assertResult(txID, dbo4wallet.WalletMoveResult{Balance: 35, Available: 35, CashIn: 138, CashOut: 137, Seq: 8})
	assertResult("hold", want)
	if _, err := GetUserWalletMove(invoiceContext(db, userID+"-other"), "hold"); err == nil {
		t.Fatal("other owner read receipt")
	}
	if _, err := GetUserWalletMove(ctx, "missing-key"); err == nil {
		t.Fatal("wrong key read receipt")
	}
}

func TestWalletResultZeroVersusLegacy(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := invoiceContext(db, "zero-owner")
	for _, id := range []string{"zero", "legacy"} {
		dbo := &dbo4wallet.WalletTransactionDbo{Currency: "EUR", Amount: 1, Type: dbo4wallet.TransactionTypeCredit}
		dbo.CreatedAt = time.Now()
		if id == "zero" {
			dbo.Result = &dbo4wallet.WalletMoveResult{}
		}
		entry := dal4wallet.NewTransactionEntry("zero-owner", id, dbo)
		if err := db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(c, entry.Record) }); err != nil {
			t.Fatal(err)
		}
		loaded, err := GetUserWalletMove(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if (loaded.Data.Result != nil) != (id == "zero") {
			t.Fatalf("%s presence = %+v", id, loaded.Data.Result)
		}
		wire, err := json.Marshal(loaded.Data)
		if err != nil {
			t.Fatal(err)
		}
		var decoded dbo4wallet.WalletTransactionDbo
		if err = json.Unmarshal(wire, &decoded); err != nil {
			t.Fatal(err)
		}
		if (decoded.Result != nil) != (id == "zero") {
			t.Fatalf("%s JSON lost presence", id)
		}
	}
}

func TestWalletResultAbortAtomic(t *testing.T) {
	for _, fault := range []string{"index", "commit"} {
		t.Run(fault, func(t *testing.T) {
			memory := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, memory, "abort-user")
			initPersistedWallet(t, memory, "abort-user", "EUR", 100, 0, 80, 3, 0, 0)
			db := &stagedFaultDB{DB: memory}
			if fault == "index" {
				db.failOnInsertCall = 2
			} else {
				db.failOnCommit = true
			}
			_, err := CreditUserWallet(invoiceContext(db, "abort-user"), WalletMoveRequest{Currency: "EUR", Amount: 20, IdempotencyKey: "abort", Operation: "credit"})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("fault: %v", err)
			}
			assertNoRecordsPersisted(t, memory, db.insertedRecords)
			item := readPersistedUserWallet(t, memory, "abort-user", "EUR")
			if item.Balance != 100 || item.Seq != 0 || item.CashIn != 80 || item.CashOut != 3 {
				t.Fatalf("partial wallet: %+v", item)
			}
			if _, err = GetUserWalletMove(invoiceContext(memory, "abort-user"), "abort"); err == nil {
				t.Fatal("aborted receipt readable")
			}
		})
	}
}
