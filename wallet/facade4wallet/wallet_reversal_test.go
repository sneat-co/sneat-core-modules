package facade4wallet

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestReverseUserWalletMove_ValidationAndScope(t *testing.T) {
	dbo4wallet.ResetScopeRegistry()
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	fctx := invoiceContext(db, "u1")

	// Non-scoped currency
	seq0 := 0
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "rev1",
		Amount:         100,
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("unscoped EUR: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Missing fields
	if _, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "",
		IdempotencyKey: "rev1",
		Amount:         100,
	}); err == nil {
		t.Fatal("missing originalKey: want validation error")
	}

	if _, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "",
		Amount:         100,
	}); err == nil {
		t.Fatal("missing idempotencyKey: want validation error")
	}

	if _, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "rev1",
		Amount:         0,
	}); err == nil {
		t.Fatal("zero amount: want validation error")
	}

	// Unregistered scope fails closed
	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "rev1",
		Amount:         100,
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("unregistered scope: want ErrScopedCurrencyNotAllowed, got %v", err)
	}
}

func TestReverseUserWalletMove_ExpectedSeq(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 0, 1000, 5)
	fctx := invoiceContext(db, "u1")

	// Nil ExpectedSeq (M3)
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "rev_nil",
		Amount:         100,
		ExpectedSeq:    nil,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("nil ExpectedSeq: want ErrWalletStale, got %v", err)
	}

	// Stale ExpectedSeq (M3)
	wrongSeq := 4
	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "tx1",
		IdempotencyKey: "rev_stale",
		Amount:         100,
		ExpectedSeq:    &wrongSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("stale ExpectedSeq: want ErrWalletStale, got %v", err)
	}

	// User wallet remains unchanged
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Balance != 500 || w.Seq != 5 {
		t.Fatalf("wallet mutated on sequence refusal: %+v", w)
	}
}

func TestReverseUserWalletMove_OrigNotFoundAndMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 0, 1000, 5)
	fctx := invoiceContext(db, "u1")

	seq5 := 5
	// Non-existent original transaction
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "ghost_tx",
		IdempotencyKey: "rev_ghost",
		Amount:         100,
		ExpectedSeq:    &seq5,
	})
	if err == nil || !strings.Contains(err.Error(), "original transaction not found") {
		t.Fatalf("want original transaction not found, got %v", err)
	}

	// Original transaction with mismatched currency
	otherTxID := "tx_other_curr"
	otherDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:USD",
		Amount:    -100,
		Balance:   400,
		Scope:     "committedme",
		Seq:       5,
	}
	otherDbo.CreatedAt = time.Now()
	otherEntry := dal4wallet.NewTransactionEntry("u1", otherTxID, otherDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, otherEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    otherTxID,
		IdempotencyKey: "rev_mismatch_curr",
		Amount:         100,
		ExpectedSeq:    &seq5,
	})
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("currency mismatch: want ErrScopeRefused, got %v", err)
	}

	// Unsupported operation (e.g. topup)
	topupTxID := "tx_topup"
	topupDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeCredit,
		Operation: dbo4wallet.TopupOperation,
		Currency:  "committedme:EUR",
		Amount:    500,
		Balance:   500,
		Scope:     "committedme",
		Seq:       5,
	}
	topupDbo.CreatedAt = time.Now()
	topupEntry := dal4wallet.NewTransactionEntry("u1", topupTxID, topupDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, topupEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    topupTxID,
		IdempotencyKey: "rev_bad_op",
		Amount:         100,
		ExpectedSeq:    &seq5,
	})
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("unsupported operation reversal: want ErrScopeRefused, got %v", err)
	}
}

func TestReverseUserWalletMove_ReverseCharge(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", -400, 0, 1000, 5) // Balance -400, Held 0, OverdraftLimit 1000, Seq 5
	fctx := invoiceContext(db, "u1")

	// Seed original charge row for 500
	origTxID := "charge_500"
	chargeDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -500,
		Balance:   -400,
		Scope:     "committedme",
		Seq:       5,
	}
	chargeDbo.CreatedAt = time.Now()
	chargeEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, chargeEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	// Partial reversal 1: 100 cents (partial debt recovery: -400 -> -300, recovered = 100) (M2)
	seq5 := 5
	bal, held, avail, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_1",
		Amount:         100,
		Ref:            "correction:peer_session_charge:s1:c1",
		ExpectedSeq:    &seq5,
	})
	if err != nil || bal != -300 || avail != -300 || held != 0 {
		t.Fatalf("partial reversal 1: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	revRow1, err := GetUserWalletMove(fctx, "rev_1")
	if err != nil {
		t.Fatalf("get revRow1: %v", err)
	}
	if revRow1.Data.Recovered != 100 || revRow1.Data.Reverses != origTxID || revRow1.Data.Seq != 6 {
		t.Fatalf("revRow1 mismatch: %+v", revRow1.Data)
	}

	// Verify user persisted state
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Balance != -300 || w.Held != 0 || w.Seq != 6 {
		t.Fatalf("persisted wallet after rev1: %+v", w)
	}

	// Replay reversal 1: must return ErrAlreadyProcessed even after sequence advanced
	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_1",
		Amount:         100,
		ExpectedSeq:    &seq5,
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("reversal replay: want ErrAlreadyProcessed, got %v", err)
	}

	// Partial reversal 2: 300 cents (full debt recovery: -300 -> 0, recovered = 300) (M2)
	seq6 := 6
	bal, held, avail, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_2",
		Amount:         300,
		ExpectedSeq:    &seq6,
	})
	if err != nil || bal != 0 || avail != 0 {
		t.Fatalf("partial reversal 2: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}
	revRow2, err := GetUserWalletMove(fctx, "rev_2")
	if err != nil {
		t.Fatalf("get revRow2: %v", err)
	}
	if revRow2.Data.Recovered != 300 {
		t.Fatalf("revRow2 recovered = %d, want 300", revRow2.Data.Recovered)
	}

	// Partial reversal 3: 100 cents (above debt: 0 -> 100, recovered = 0, reaching 500 total) (M2)
	seq7 := 7
	bal, held, avail, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_3",
		Amount:         100,
		ExpectedSeq:    &seq7,
	})
	if err != nil || bal != 100 || avail != 100 {
		t.Fatalf("partial reversal 3: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// Reversal 4: 1 cent more exceeds original amount 500 -> ErrInsufficientAvailable
	seq8 := 8
	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_4",
		Amount:         1,
		ExpectedSeq:    &seq8,
	})
	if !errors.Is(err, dbo4wallet.ErrInsufficientAvailable) {
		t.Fatalf("cumulative cap: want ErrInsufficientAvailable, got %v", err)
	}
}

func TestReverseUserWalletMove_ReverseCredit(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	// Balance: 400, Held: 100 -> Available = 300
	initPersistedScopedWallet(t, db, "u1", 400, 100, 1000, 10)
	fctx := invoiceContext(db, "u1")

	// Seed original credit row for 500
	origTxID := "credit_500"
	creditDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeCredit,
		Operation: dbo4wallet.OpCmCredit,
		Currency:  "committedme:EUR",
		Amount:    500,
		Balance:   400,
		Scope:     "committedme",
		Seq:       10,
	}
	creditDbo.CreatedAt = time.Now()
	creditEntry := dal4wallet.NewTransactionEntry("u1", origTxID, creditDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, creditEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	// Attempt to reverse 350 when Available is only 300 (400 - 100) -> ErrInsufficientAvailable
	seq10 := 10
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_cred_fail",
		Amount:         350,
		ExpectedSeq:    &seq10,
	})
	if !errors.Is(err, dbo4wallet.ErrInsufficientAvailable) {
		t.Fatalf("credit reversal beyond available: want ErrInsufficientAvailable, got %v", err)
	}

	// Reverse 250 (within Available 300) -> succeeds, Balance becomes 150, Available 50
	bal, held, avail, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_cred_ok",
		Amount:         250,
		ExpectedSeq:    &seq10,
	})
	if err != nil || bal != 150 || held != 100 || avail != 50 {
		t.Fatalf("credit reversal: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// Persisted wallet check
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Balance != 150 || w.Held != 100 || w.Seq != 11 {
		t.Fatalf("persisted wallet after credit rev: %+v", w)
	}

	// Replay credit reversal idempotency key returns ErrAlreadyProcessed
	_, _, _, err = ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_cred_ok",
		Amount:         250,
		ExpectedSeq:    &seq10,
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("credit reversal replay: want ErrAlreadyProcessed, got %v", err)
	}
}

func TestReverseUserWalletMove_OrigLookupByIdempotencyKey(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 0, 1000, 2)
	fctx := invoiceContext(db, "u1")

	// Seed charge row and idempotency entry
	now := time.Now()
	origTxID := "charge_by_idem_001"
	chargeDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -200,
		Balance:   500,
		Scope:     "committedme",
		Seq:       2,
	}
	chargeDbo.CreatedAt = now
	chargeEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)

	idemKey := newWalletIdempotencyKey("u1", "charge_idem_key_original")
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "debit",
		Operation:     dbo4wallet.OpCmCharge,
		Currency:      "committedme:EUR",
		Amount:        200,
		TransactionID: origTxID,
	}
	idemDbo.CreatedAt = now

	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, chargeEntry.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo))
	}); err != nil {
		t.Fatal(err)
	}

	// Reverse using the original idempotency key as OriginalKey
	seq2 := 2
	bal, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    "charge_idem_key_original",
		IdempotencyKey: "rev_via_idem",
		Amount:         200,
		ExpectedSeq:    &seq2,
	})
	if err != nil || bal != 700 {
		t.Fatalf("reverse by idem key: bal=%d err=%v", bal, err)
	}
}

func TestReverseUserWalletMove_ArithmeticOverflow(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", math.MaxInt-100, 0, 1000, 1)
	fctx := invoiceContext(db, "u1")

	// Seed charge row with large amount
	origTxID := "charge_large"
	chargeDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -500,
		Balance:   1000,
		Scope:     "committedme",
		Seq:       1,
	}
	chargeDbo.CreatedAt = time.Now()
	chargeEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, chargeEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	seq1 := 1
	// Attempt reversal of 200 cents when Balance is MaxInt - 100 -> overflow
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_overflow",
		Amount:         200,
		ExpectedSeq:    &seq1,
	})
	if err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("overflow check: want overflow error, got %v", err)
	}
}

func TestReverseUserWalletMove_SequenceExhaustion(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 200, 0, 1000, math.MaxInt)
	fctx := invoiceContext(db, "u1")

	origTxID := "charge_for_exhaust"
	chargeDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -100,
		Balance:   200,
		Scope:     "committedme",
		Seq:       math.MaxInt,
	}
	chargeDbo.CreatedAt = time.Now()
	chargeEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, chargeEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	maxSeq := math.MaxInt
	// Reversal at exhausted sequence must be refused before effects (M3)
	_, _, _, err := ReverseUserWalletMove(fctx, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_exhausted",
		Amount:         50,
		ExpectedSeq:    &maxSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("exhausted reversal: want ErrWalletStale, got %v", err)
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Balance != 200 || w.Seq != math.MaxInt {
		t.Fatalf("wallet mutated on sequence exhaustion: %+v", w)
	}
}

func TestReverseUserWalletMove_TransactionalRollback(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	raw := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, raw, "u1")
	initPersistedScopedWallet(t, raw, "u1", 200, 0, 1000, 3)

	origTxID := "charge_fault"
	chargeDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -300,
		Balance:   200,
		Scope:     "committedme",
		Seq:       3,
	}
	chargeDbo.CreatedAt = time.Now()
	chargeEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, chargeEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Stage matrix for first reversal (new reversal summary record):
	// Insert 1 (summary record), Insert 2 (reversal txn row), Insert 3 (idempotency record),
	// Update 1 (final user update), and Commit abort.
	firstRevStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_insert_1_summary_record", failInsert: 1},
		{name: "fail_insert_2_txn_row", failInsert: 2},
		{name: "fail_insert_3_idem_marker", failInsert: 3},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range firstRevStages {
		t.Run("FirstRev_"+tc.name, func(t *testing.T) {
			rawStage := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, rawStage, "u1")
			initPersistedScopedWallet(t, rawStage, "u1", 200, 0, 1000, 3)
			fctxRaw := invoiceContext(rawStage, "u1")

			// Re-seed original charge transaction
			cEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
			if err := rawStage.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Insert(ctx, cEntry.Record)
			}); err != nil {
				t.Fatal(err)
			}
			assertTransactionCount(t, fctxRaw, 1)

			staged := &stagedFaultDB{
				DB:               rawStage,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxFault := invoiceContext(staged, "u1")

			seq3 := 3
			_, _, _, err := ReverseUserWalletMove(fctxFault, ReverseUserWalletMoveRequest{
				Currency:       "committedme:EUR",
				OriginalKey:    origTxID,
				IdempotencyKey: "rev_fault_" + tc.name,
				Amount:         100,
				ExpectedSeq:    &seq3,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on %s, got %v", tc.name, err)
			}

			// Wallet must NOT be mutated in the underlying database
			w := readPersistedUserWallet(t, rawStage, "u1", "committedme:EUR")
			if w.Balance != 200 || w.Seq != 3 {
				t.Fatalf("wallet mutated on %s rollback: %+v", tc.name, w)
			}

			// Reversal summary must NOT exist
			revKey := newWalletReversalKey("u1", origTxID)
			assertRecordNotExists(t, rawStage, revKey)

			// Idempotency key must NOT exist
			idemKey := newWalletIdempotencyKey("u1", "rev_fault_"+tc.name)
			assertRecordNotExists(t, rawStage, idemKey)

			assertNoRecordsPersisted(t, rawStage, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 1)
		})
	}

	// 2. Deterministic same-callback retry with intervening native commit changing sequence:
	// After attempt 1 aborts, an intervening native transaction commits a credit, advancing
	// user wallet sequence. The retried reversal callback reloads fresh committed user state,
	// detects the stale sequence mismatch (ErrWalletStale), and exits without extra effects.
	t.Run("Reversal_DeterministicRetry_InterveningSequenceCommit", func(t *testing.T) {
		rawRetry := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, rawRetry, "u1")
		initPersistedScopedWallet(t, rawRetry, "u1", 200, 0, 1000, 3)
		fctxRaw := invoiceContext(rawRetry, "u1")

		cEntry := dal4wallet.NewTransactionEntry("u1", origTxID, chargeDbo)
		if err := rawRetry.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, cEntry.Record)
		}); err != nil {
			t.Fatal(err)
		}
		assertTransactionCount(t, fctxRaw, 1)

		seq3 := 3
		stagedRetry := &stagedFaultDB{
			DB:               rawRetry,
			failOnInsertCall: 2,
			retryOnFail:      true,
			betweenAttempts: func(db dal.DB) error {
				// Controlled intervening native commit advancing sequence
				fctxInter := invoiceContext(db, "u1")
				_, err := CreditUserWallet(fctxInter, WalletMoveRequest{
					Currency:       "committedme:EUR",
					Amount:         25,
					IdempotencyKey: "k_inter_rev_credit",
					Operation:      dbo4wallet.OpCmCredit,
					ExpectedSeq:    &seq3,
				})
				return err
			},
		}
		fctxRetry := invoiceContext(stagedRetry, "u1")

		_, _, _, err := ReverseUserWalletMove(fctxRetry, ReverseUserWalletMoveRequest{
			Currency:       "committedme:EUR",
			OriginalKey:    origTxID,
			IdempotencyKey: "rev_retry_seq",
			Amount:         100,
			ExpectedSeq:    &seq3,
		})
		if !errors.Is(err, dbo4wallet.ErrWalletStale) {
			t.Fatalf("want ErrWalletStale on retry with intervening sequence change, got %v", err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", stagedRetry.attempts)
		}

		// Fresh committed state must have ONLY the legitimate intervening credit
		w := readPersistedUserWallet(t, rawRetry, "u1", "committedme:EUR")
		if w.Balance != 225 || w.Seq != 4 {
			t.Fatalf("retried state mismatch: %+v", w)
		}
		interIdemKey := newWalletIdempotencyKey("u1", "k_inter_rev_credit")
		assertRecordExists(t, rawRetry, interIdemKey)

		// All tentative writes from attempt 1 and retried callback must be absent
		revKey := newWalletReversalKey("u1", origTxID)
		assertRecordNotExists(t, rawRetry, revKey)
		tentativeIdemKey := newWalletIdempotencyKey("u1", "rev_retry_seq")
		assertRecordNotExists(t, rawRetry, tentativeIdemKey)
		assertNoRecordsPersisted(t, rawRetry, stagedRetry.insertedRecords)
		assertTransactionCount(t, fctxRaw, 2) // orig charge + intervening credit
	})

	// 3. Clean successful reversal creates existing summary
	fctxRaw := invoiceContext(raw, "u1")
	assertTransactionCount(t, fctxRaw, 1) // orig charge

	seq3 := 3
	bal, _, _, err := ReverseUserWalletMove(fctxRaw, ReverseUserWalletMoveRequest{
		Currency:       "committedme:EUR",
		OriginalKey:    origTxID,
		IdempotencyKey: "rev_first_ok",
		Amount:         100,
		ExpectedSeq:    &seq3,
	})
	if err != nil || bal != 300 {
		t.Fatalf("first reversal: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
	if w.Balance != 300 || w.Seq != 4 {
		t.Fatalf("wallet after first reversal mismatch: %+v", w)
	}
	revKey := newWalletReversalKey("u1", origTxID)
	revEntry := record.NewRecordWithData(revKey, new(walletReversalSummaryDbo))
	if err := raw.Get(context.Background(), revEntry); err != nil {
		t.Fatalf("reversal summary must exist: %v", err)
	}
	if revEntry.Data().(*walletReversalSummaryDbo).TotalReversed != 100 {
		t.Fatalf("total reversed = %d, want 100", revEntry.Data().(*walletReversalSummaryDbo).TotalReversed)
	}
	assertTransactionCount(t, fctxRaw, 2) // orig charge + first reversal

	// 4. Stage matrix for subsequent reversal on existing summary:
	// Set 1 (existing summary update), Insert 1 (reversal txn row),
	// Insert 2 (idempotency record), Update 1 (final user update), and Commit abort.
	subRevStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_set_1_existing_summary", failSet: 1}, // M1: explicitly requested existing-summary Set failure
		{name: "fail_insert_1_txn_row", failInsert: 1},
		{name: "fail_insert_2_idem_marker", failInsert: 2},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range subRevStages {
		t.Run("SubRev_"+tc.name, func(t *testing.T) {
			stagedSub := &stagedFaultDB{
				DB:               raw,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxSubFault := invoiceContext(stagedSub, "u1")

			seq4 := 4
			_, _, _, err = ReverseUserWalletMove(fctxSubFault, ReverseUserWalletMoveRequest{
				Currency:       "committedme:EUR",
				OriginalKey:    origTxID,
				IdempotencyKey: "rev_sub_fail_" + tc.name,
				Amount:         50,
				ExpectedSeq:    &seq4,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on %s, got %v", tc.name, err)
			}

			// Verify rollback: summary TotalReversed must STILL be 100!
			if err := raw.Get(context.Background(), revEntry); err != nil {
				t.Fatal(err)
			}
			if revEntry.Data().(*walletReversalSummaryDbo).TotalReversed != 100 {
				t.Fatalf("total reversed changed on failed sub reversal %s: %d", tc.name, revEntry.Data().(*walletReversalSummaryDbo).TotalReversed)
			}
			w = readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
			if w.Balance != 300 || w.Seq != 4 {
				t.Fatalf("wallet mutated on sub reversal %s: %+v", tc.name, w)
			}
			idemKey := newWalletIdempotencyKey("u1", "rev_sub_fail_"+tc.name)
			assertRecordNotExists(t, raw, idemKey)
			assertNoRecordsPersisted(t, raw, stagedSub.insertedRecords)
			assertTransactionCount(t, fctxRaw, 2)
		})
	}

	// 5. Complete state inspection on later refusal:
	// a) Refusal when cumulative reversal exceeds original charge (300 total, 100 already reversed, requesting 201 against remaining 200)
	t.Run("Reversal_Refusal_ExcessCumulative", func(t *testing.T) {
		seq4 := 4
		_, _, _, err = ReverseUserWalletMove(fctxRaw, ReverseUserWalletMoveRequest{
			Currency:       "committedme:EUR",
			OriginalKey:    origTxID,
			IdempotencyKey: "rev_refuse_excess",
			Amount:         201,
			ExpectedSeq:    &seq4,
		})
		if !errors.Is(err, dbo4wallet.ErrInsufficientAvailable) {
			t.Fatalf("want ErrInsufficientAvailable on excess reversal, got %v", err)
		}

		// Inspect all affected persisted state: wallet, summary, transaction rows, markers
		w = readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
		if w.Balance != 300 || w.Held != 0 || w.Seq != 4 {
			t.Fatalf("wallet mutated on refusal: %+v", w)
		}
		if err := raw.Get(context.Background(), revEntry); err != nil {
			t.Fatal(err)
		}
		if revEntry.Data().(*walletReversalSummaryDbo).TotalReversed != 100 {
			t.Fatalf("summary mutated on refusal: %d", revEntry.Data().(*walletReversalSummaryDbo).TotalReversed)
		}
		assertRecordNotExists(t, raw, newWalletIdempotencyKey("u1", "rev_refuse_excess"))
		assertTransactionCount(t, fctxRaw, 2)
	})

	// b) Refusal on sequence mismatch
	t.Run("Reversal_Refusal_SequenceMismatch", func(t *testing.T) {
		badSeq := 99
		_, _, _, err = ReverseUserWalletMove(fctxRaw, ReverseUserWalletMoveRequest{
			Currency:       "committedme:EUR",
			OriginalKey:    origTxID,
			IdempotencyKey: "rev_refuse_seq",
			Amount:         50,
			ExpectedSeq:    &badSeq,
		})
		if !errors.Is(err, dbo4wallet.ErrWalletStale) {
			t.Fatalf("want ErrWalletStale on seq mismatch, got %v", err)
		}

		w = readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
		if w.Balance != 300 || w.Seq != 4 {
			t.Fatalf("wallet mutated on seq mismatch refusal: %+v", w)
		}
		if err := raw.Get(context.Background(), revEntry); err != nil {
			t.Fatal(err)
		}
		if revEntry.Data().(*walletReversalSummaryDbo).TotalReversed != 100 {
			t.Fatalf("summary mutated on refusal: %d", revEntry.Data().(*walletReversalSummaryDbo).TotalReversed)
		}
		assertRecordNotExists(t, raw, newWalletIdempotencyKey("u1", "rev_refuse_seq"))
		assertTransactionCount(t, fctxRaw, 2)
	})
}
