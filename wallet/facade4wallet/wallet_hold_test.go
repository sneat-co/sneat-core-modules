package facade4wallet

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type stagedFaultDB struct {
	dal.DB
	failOnInsertCall int // 1-based; 0 = never
	failOnSetCall    int // 1-based; 0 = never
	failOnUpdateCall int // 1-based; 0 = never
	failOnCommit     bool
	retryOnFail      bool // if true, clears faults after attempt 1 and retries callback
	betweenAttempts  func(db dal.DB) error
	attempts         int

	insertCalls     int
	setCalls        int
	updateCalls     int
	insertedRecords []dalrecord.Record
	setRecords      []dalrecord.Record
	updatedKeys     []*dalrecord.Key
}

type stagedFaultTx struct {
	dal.ReadwriteTransaction
	db *stagedFaultDB
}

var errStagedFault = errors.New("injected staged transaction fault")

func (db *stagedFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	for {
		db.attempts++
		db.insertCalls = 0
		db.setCalls = 0
		db.updateCalls = 0
		err := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			stx := &stagedFaultTx{ReadwriteTransaction: tx, db: db}
			err := worker(ctx, stx)
			if err == nil && db.failOnCommit {
				return errStagedFault
			}
			return err
		}, opts...)
		if err != nil && db.retryOnFail && db.attempts == 1 {
			// Clear faults so attempt 2 proceeds without attempt 1 fault
			db.failOnInsertCall = 0
			db.failOnSetCall = 0
			db.failOnUpdateCall = 0
			db.failOnCommit = false
			if db.betweenAttempts != nil {
				if hookErr := db.betweenAttempts(db.DB); hookErr != nil {
					return hookErr
				}
			}
			continue
		}
		return err
	}
}

func (tx *stagedFaultTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	tx.db.insertedRecords = append(tx.db.insertedRecords, r)
	tx.db.insertCalls++
	if tx.db.failOnInsertCall > 0 && tx.db.insertCalls == tx.db.failOnInsertCall {
		return errStagedFault
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (tx *stagedFaultTx) Set(ctx context.Context, r dalrecord.Record) error {
	tx.db.setRecords = append(tx.db.setRecords, r)
	tx.db.setCalls++
	if tx.db.failOnSetCall > 0 && tx.db.setCalls == tx.db.failOnSetCall {
		return errStagedFault
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func (tx *stagedFaultTx) Update(ctx context.Context, key *dalrecord.Key, u []update.Update, opts ...dal.Precondition) error {
	tx.db.updatedKeys = append(tx.db.updatedKeys, key)
	tx.db.updateCalls++
	if tx.db.failOnUpdateCall > 0 && tx.db.updateCalls == tx.db.failOnUpdateCall {
		return errStagedFault
	}
	return tx.ReadwriteTransaction.Update(ctx, key, u, opts...)
}

func assertNoRecordsPersisted(t *testing.T, db dal.DB, records []dalrecord.Record) {
	t.Helper()
	for _, rec := range records {
		exists, err := db.Exists(context.Background(), rec.Key())
		if err != nil {
			t.Fatalf("check record %v exists: %v", rec.Key(), err)
		}
		if exists {
			t.Fatalf("orphaned record %v persisted after rollback", rec.Key())
		}
	}
}

func assertTransactionCount(t *testing.T, fctx facade.ContextWithUser, wantCount int) {
	t.Helper()
	txns, err := ListUserTransactions(fctx, 100)
	if err != nil {
		t.Fatalf("list transactions: %v", err)
	}
	if len(txns) != wantCount {
		t.Fatalf("transaction count = %d, want %d", len(txns), wantCount)
	}
}

func assertRecordNotExists(t *testing.T, db dal.DB, key *dalrecord.Key) {
	t.Helper()
	exists, err := db.Exists(context.Background(), key)
	if err != nil {
		t.Fatalf("check record exists %v: %v", key, err)
	}
	if exists {
		t.Fatalf("record %v should not exist after rollback", key)
	}
}

func assertRecordExists(t *testing.T, db dal.DB, key *dalrecord.Key) {
	t.Helper()
	exists, err := db.Exists(context.Background(), key)
	if err != nil {
		t.Fatalf("check record exists %v: %v", key, err)
	}
	if !exists {
		t.Fatalf("record %v should exist", key)
	}
}

func registerCommittedMeScope(t *testing.T) {
	t.Helper()
	dbo4wallet.ResetScopeRegistry()
	err := dbo4wallet.RegisterScope(dbo4wallet.ScopeSpec{
		Product:                    "committedme",
		Currencies:                 []string{"EUR"},
		TopUpAllowed:               true,
		RefundableToOriginalMethod: true,
		MaxOverdraft:               1000,
		Operations: []string{
			dbo4wallet.OpCmHold,
			dbo4wallet.OpCmHoldRelease,
			dbo4wallet.OpCmCharge,
			dbo4wallet.OpCmCredit,
			dbo4wallet.OpCmReversal,
			dbo4wallet.TopupOperation,
			"wallet_refund",
			"dispute_withdrawal",
		},
	})
	if err != nil {
		t.Fatalf("register scope: %v", err)
	}
}

func initPersistedScopedWallet(t *testing.T, db dal.DB, userID string, balance, held, limit, seq int) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	if err := db.Get(context.Background(), user.Record); err != nil {
		t.Fatalf("get user %s: %v", userID, err)
	}
	if user.Data.Wallet == nil {
		user.Data.Wallet = make(map[string]dbo4wallet.WalletItem)
	}
	user.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{
		Balance:        balance,
		Held:           held,
		OverdraftLimit: limit,
		Seq:            seq,
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatalf("init wallet %s: %v", userID, err)
	}
}

func readPersistedUserWallet(t *testing.T, db dal.DB, userID, currency string) dbo4wallet.WalletItem {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	if err := db.Get(context.Background(), user.Record); err != nil {
		t.Fatalf("reload user %s: %v", userID, err)
	}
	return user.Data.Wallet[currency]
}

func TestHoldInUserWallet_ValidationAndUnregistered(t *testing.T) {
	dbo4wallet.ResetScopeRegistry()
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	fctx := invoiceContext(db, "u1")

	// Reject non-scoped currency
	_, _, _, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "EUR",
		Amount:         100,
		HoldKey:        "h1",
		IdempotencyKey: "k1",
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("unscoped EUR: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Unregistered scope fails closed
	seq0 := 0
	_, _, _, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h1",
		IdempotencyKey: "k1",
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("unregistered scope: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// Missing fields
	registerCommittedMeScope(t)
	_, _, _, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency: "committedme:EUR",
		Amount:   0,
		HoldKey:  "h1",
	})
	if err == nil {
		t.Fatal("zero amount: want validation error")
	}
}

func TestHoldInUserWallet_ExpectedSeqRequired(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 0, 1000, 0)
	fctx := invoiceContext(db, "u1")

	// Nil ExpectedSeq must be refused for new CM hold (M3)
	_, _, _, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h_nil_seq",
		IdempotencyKey: "k_nil_seq",
		ExpectedSeq:    nil,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("nil ExpectedSeq: want ErrWalletStale, got %v", err)
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 0 || w.Seq != 0 {
		t.Fatalf("mutated on nil ExpectedSeq: %+v", w)
	}

	// Stale ExpectedSeq (mismatch) refused with ErrWalletStale, no writes
	wrongSeq := 42
	_, _, _, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h_stale_seq",
		IdempotencyKey: "k_stale_seq",
		ExpectedSeq:    &wrongSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("stale ExpectedSeq: want ErrWalletStale, got %v", err)
	}
	w = readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 0 || w.Seq != 0 {
		t.Fatalf("mutated on stale ExpectedSeq: %+v", w)
	}
}

func TestHoldInUserWallet_NativeFloorAndOverdraft(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 0, 1000, 0) // Balance 500, Held 0, Available 500
	fctx := invoiceContext(db, "u1")

	// Allocation hold: cannot exceed Available (floor 0)
	seq0 := 0
	_, _, _, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         600, // Available is only 500
		HoldKey:        "alloc_too_big",
		IdempotencyKey: "k_alloc_fail",
		AllowOverdraft: false,
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrFloor) {
		t.Fatalf("allocation beyond balance: want ErrFloor, got %v", err)
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 0 {
		t.Fatal("held must not mutate on refusal")
	}

	// Allocation hold within available: succeeds and durably persists
	bal, held, avail, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         300,
		HoldKey:        "alloc_ok",
		IdempotencyKey: "k_alloc_ok",
		Ref:            "allocation_held:g1:r1",
		AllowOverdraft: false,
		ExpectedSeq:    &seq0,
	})
	if err != nil || bal != 500 || held != 300 || avail != 200 {
		t.Fatalf("alloc ok: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}
	w = readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Balance != 500 || w.Held != 300 || w.Seq != 1 || w.OverdraftLimit != 1000 {
		t.Fatalf("persisted wallet mismatch: %+v", w)
	}

	// Verify hold record durably exists in DB
	holdEntry := dal4wallet.NewHoldEntry("u1", "alloc_ok", new(dbo4wallet.WalletHoldDbo))
	if err := db.Get(context.Background(), holdEntry.Record); err != nil {
		t.Fatalf("persisted hold record not found: %v", err)
	}
	if holdEntry.Data.State != dbo4wallet.HoldStateHeld || holdEntry.Data.Amount != 300 || holdEntry.Data.Scope != "committedme" || holdEntry.Data.Currency != "committedme:EUR" {
		t.Fatalf("hold record data mismatch: %+v", holdEntry.Data)
	}

	// Session hold with AllowOverdraft: allows available down to -1000
	// Current Available = 200. Max hold allowed = 200 - (-1000) = 1200.
	// Try 1201 -> exceeds floor
	seq1 := 1
	_, _, _, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         1201,
		HoldKey:        "sess_too_big",
		IdempotencyKey: "k_sess_fail",
		AllowOverdraft: true,
		ExpectedSeq:    &seq1,
	})
	if !errors.Is(err, dbo4wallet.ErrFloor) {
		t.Fatalf("session beyond -1000 floor: want ErrFloor, got %v", err)
	}

	// Session hold for 1200 -> Available becomes -1000 exactly
	bal, held, avail, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         1200,
		HoldKey:        "sess_ok",
		IdempotencyKey: "k_sess_ok",
		Ref:            "session_hold:s1:c1",
		AllowOverdraft: true,
		ExpectedSeq:    &seq1,
	})
	if err != nil || bal != 500 || held != 1500 || avail != -1000 {
		t.Fatalf("session ok: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}
	w = readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 1500 || w.Seq != 2 {
		t.Fatalf("persisted session hold mismatch: %+v", w)
	}

	// Replay same idempotency key returns ErrAlreadyProcessed even after sequence advanced
	_, _, _, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         1200,
		HoldKey:        "sess_ok_dup",
		IdempotencyKey: "k_sess_ok",
		AllowOverdraft: true,
		ExpectedSeq:    &seq0, // old sequence in replay must succeed via idempotency
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}
}

func TestHold_ArithmeticOverflowProtection(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", -1000, 0, 1000, 0)
	fctx := invoiceContext(db, "u1")

	// MaxInt hold attempt must not wrap negative available to positive (M4)
	seq0 := 0
	_, _, _, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         math.MaxInt,
		HoldKey:        "wrap_hold",
		IdempotencyKey: "k_wrap",
		AllowOverdraft: true,
		ExpectedSeq:    &seq0,
	})
	if err == nil {
		t.Fatal("MaxInt hold must fail")
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 0 {
		t.Fatalf("held modified by wrapping attempt: %+v", w)
	}

	// Large positive balance with AllowOverdraft must not wrap headroom negative (M2)
	// B = math.MaxInt - 500, H = 0, MaxOverdraft = 1000: a 1-cent hold must succeed!
	initPersistedScopedWallet(t, db, "u1", math.MaxInt-500, 0, 1000, 0)
	bal, held, avail, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         1,
		HoldKey:        "headroom_hold",
		IdempotencyKey: "k_headroom",
		AllowOverdraft: true,
		ExpectedSeq:    &seq0,
	})
	if err != nil || bal != math.MaxInt-500 || held != 1 || avail != math.MaxInt-501 {
		t.Fatalf("headroom hold: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}
}

func TestHold_SequenceExhaustion(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 500, 100, 1000, math.MaxInt)
	fctx := invoiceContext(db, "u1")

	maxSeq := math.MaxInt
	// 1. New HoldInUserWallet at exhausted sequence must be refused before effects (M3)
	_, _, _, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		HoldKey:        "h_exhausted",
		IdempotencyKey: "k_exhausted_hold",
		ExpectedSeq:    &maxSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("exhausted hold: want ErrWalletStale, got %v", err)
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 100 || w.Seq != math.MaxInt {
		t.Fatalf("wallet mutated on sequence exhaustion: %+v", w)
	}

	// 2. New ReleaseUserWalletHold at exhausted sequence must be refused before effects
	_, _, _, err = ReleaseUserWalletHold(fctx, ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_any",
		IdempotencyKey: "k_exhausted_rel",
		ExpectedSeq:    &maxSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("exhausted release: want ErrWalletStale, got %v", err)
	}

	// 3. New ConsumeUserWalletHold at exhausted sequence must be refused before effects
	_, _, _, err = ConsumeUserWalletHold(fctx, ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_any",
		IdempotencyKey: "k_exhausted_cons",
		ExpectedSeq:    &maxSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("exhausted consume: want ErrWalletStale, got %v", err)
	}
}

func TestHold_ReleaseAndConsumeNative(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 800, 0, 1000, 0)
	fctx := invoiceContext(db, "u1")

	// 1. Place hold for 300
	seq0 := 0
	bal, held, avail, err := HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         300,
		HoldKey:        "hold_to_release",
		IdempotencyKey: "k_hold_rel",
		ExpectedSeq:    &seq0,
	})
	if err != nil || held != 300 || avail != 500 {
		t.Fatalf("hold: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// 2. Release hold
	seq1 := 1
	bal, held, avail, err = ReleaseUserWalletHold(fctx, ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "hold_to_release",
		IdempotencyKey: "k_rel_1",
		ExpectedSeq:    &seq1,
	})
	if err != nil || bal != 800 || held != 0 || avail != 800 {
		t.Fatalf("release: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// Verify hold record in DB is released
	holdEntry := dal4wallet.NewHoldEntry("u1", "hold_to_release", new(dbo4wallet.WalletHoldDbo))
	if err := db.Get(context.Background(), holdEntry.Record); err != nil {
		t.Fatalf("get hold: %v", err)
	}
	if holdEntry.Data.State != dbo4wallet.HoldStateReleased {
		t.Fatalf("hold state = %s, want released", holdEntry.Data.State)
	}

	// Releasing again returns ErrHoldNotFound
	seq2 := 2
	_, _, _, err = ReleaseUserWalletHold(fctx, ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "hold_to_release",
		IdempotencyKey: "k_rel_again",
		ExpectedSeq:    &seq2,
	})
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("re-release: want ErrHoldNotFound, got %v", err)
	}

	// 3. Place hold for 1000 with AllowOverdraft
	bal, held, avail, err = HoldInUserWallet(fctx, HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         1000,
		HoldKey:        "hold_to_consume",
		IdempotencyKey: "k_hold_cons",
		AllowOverdraft: true,
		ExpectedSeq:    &seq2,
	})
	if err != nil || held != 1000 || avail != -200 {
		t.Fatalf("session hold: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// 4. Consume hold (cm-charge)
	seq3 := 3
	bal, held, avail, err = ConsumeUserWalletHold(fctx, ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "hold_to_consume",
		IdempotencyKey: "k_cons_1",
		Ref:            "peer_session_charge:s1:c1",
		ExpectedSeq:    &seq3,
	})
	if err != nil || bal != -200 || held != 0 || avail != -200 {
		t.Fatalf("consume: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
	}

	// Verify hold record state is consumed
	holdCons := dal4wallet.NewHoldEntry("u1", "hold_to_consume", new(dbo4wallet.WalletHoldDbo))
	if err := db.Get(context.Background(), holdCons.Record); err != nil {
		t.Fatalf("get consumed hold: %v", err)
	}
	if holdCons.Data.State != dbo4wallet.HoldStateConsumed {
		t.Fatalf("hold state = %s, want consumed", holdCons.Data.State)
	}

	// Verify transaction row in DB has overdrawn=200 and seq=4
	row, err := GetUserWalletMove(fctx, "k_cons_1")
	if err != nil {
		t.Fatalf("GetUserWalletMove: %v", err)
	}
	if row.Data.Overdrawn != 200 || row.Data.Seq != 4 || row.Data.Operation != dbo4wallet.OpCmCharge {
		t.Fatalf("consume row mismatch: %+v", row.Data)
	}
}

func TestHold_MismatchedIdentityAndAggregateConsistency(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedScopedWallet(t, db, "u1", 1000, 500, 1000, 1)
	fctx := invoiceContext(db, "u1")

	// Insert hold with wrong currency (EUR instead of USD or vice-versa)
	now := time.Now()
	fakeHold := &dbo4wallet.WalletHoldDbo{
		Scope:    "committedme",
		Currency: "committedme:USD", // different currency
		Amount:   500,
		State:    dbo4wallet.HoldStateHeld,
	}
	fakeHold.CreatedAt = now
	fakeHoldEntry := dal4wallet.NewHoldEntry("u1", "fake_hold", fakeHold)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, fakeHoldEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	seq1 := 1
	// Attempt consume against committedme:EUR must refuse with ErrScopeRefused (M5)
	_, _, _, err := ConsumeUserWalletHold(fctx, ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "fake_hold",
		IdempotencyKey: "k_fake_cons",
		ExpectedSeq:    &seq1,
	})
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("wrong currency consume: want ErrScopeRefused, got %v", err)
	}

	// Test aggregate inconsistency: hold amount (800) > user held (500)
	bigHold := &dbo4wallet.WalletHoldDbo{
		Scope:    "committedme",
		Currency: "committedme:EUR",
		Amount:   800,
		State:    dbo4wallet.HoldStateHeld,
	}
	bigHold.CreatedAt = now
	bigHoldEntry := dal4wallet.NewHoldEntry("u1", "big_hold", bigHold)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, bigHoldEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}

	// Consume must reject without clamping!
	_, _, _, err = ConsumeUserWalletHold(fctx, ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "big_hold",
		IdempotencyKey: "k_big_cons",
		ExpectedSeq:    &seq1,
	})
	if err == nil {
		t.Fatal("consume with hold amount > aggregate Held must fail without clamping")
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.Held != 500 {
		t.Fatalf("held clamped on failure: %+v", w)
	}
}

func TestHold_TransactionalRollbackAndRetry(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	// 1. Stage matrix for HoldInUserWallet:
	// Insert 1 (hold record), Insert 2 (transaction row), Insert 3 (idempotency record),
	// Update 1 (final user update), and Commit abort.
	holdStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_insert_1_hold_record", failInsert: 1},
		{name: "fail_insert_2_txn_row", failInsert: 2},
		{name: "fail_insert_3_idem_marker", failInsert: 3},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range holdStages {
		t.Run("Hold_"+tc.name, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, raw, "u1")
			initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)
			fctxRaw := invoiceContext(raw, "u1")

			staged := &stagedFaultDB{
				DB:               raw,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxFault := invoiceContext(staged, "u1")

			seq0 := 0
			_, _, _, err := HoldInUserWallet(fctxFault, HoldInUserWalletRequest{
				Currency:       "committedme:EUR",
				Amount:         200,
				HoldKey:        "h_fail",
				IdempotencyKey: "k_fail",
				ExpectedSeq:    &seq0,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault, got %v", err)
			}

			// Verify complete rollback on underlying raw DB
			w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
			if w.Balance != 500 || w.Held != 0 || w.Seq != 0 {
				t.Fatalf("state not rolled back after %s: %+v", tc.name, w)
			}
			holdDalKey := dal4wallet.NewHoldKey("u1", "h_fail")
			assertRecordNotExists(t, raw, holdDalKey)
			idemKey := newWalletIdempotencyKey("u1", "k_fail")
			assertRecordNotExists(t, raw, idemKey)
			assertNoRecordsPersisted(t, raw, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 0)
		})
	}

	// 2. Deterministic same-callback retry with intervening native commit changing sequence:
	// After Attempt 1 aborts, a legitimate intervening native transaction commits a credit,
	// advancing user wallet sequence. The retried callback reloads fresh committed user state,
	// detects the sequence mismatch (ErrWalletStale), and exits without extra effects.
	t.Run("Hold_DeterministicRetry_InterveningSequenceCommit", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)
		fctxRaw := invoiceContext(raw, "u1")

		seq0 := 0
		stagedRetry := &stagedFaultDB{
			DB:               raw,
			failOnInsertCall: 2,
			retryOnFail:      true,
			betweenAttempts: func(db dal.DB) error {
				// Controlled intervening native commit advancing sequence
				fctxInter := invoiceContext(db, "u1")
				_, err := CreditUserWallet(fctxInter, WalletMoveRequest{
					Currency:       "committedme:EUR",
					Amount:         50,
					IdempotencyKey: "k_intervening_credit",
					Operation:      dbo4wallet.OpCmCredit,
					ExpectedSeq:    &seq0,
				})
				return err
			},
		}
		fctxRetry := invoiceContext(stagedRetry, "u1")

		_, _, _, err := HoldInUserWallet(fctxRetry, HoldInUserWalletRequest{
			Currency:       "committedme:EUR",
			Amount:         200,
			HoldKey:        "h_retry_seq",
			IdempotencyKey: "k_retry_seq",
			ExpectedSeq:    &seq0,
		})
		if !errors.Is(err, dbo4wallet.ErrWalletStale) {
			t.Fatalf("want ErrWalletStale on retry with intervening sequence change, got %v", err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", stagedRetry.attempts)
		}

		// Fresh committed state must have ONLY the legitimate intervening commit
		w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
		if w.Balance != 550 || w.Held != 0 || w.Seq != 1 {
			t.Fatalf("retried state mismatch: %+v", w)
		}
		interIdemKey := newWalletIdempotencyKey("u1", "k_intervening_credit")
		assertRecordExists(t, raw, interIdemKey)

		// All tentative writes from attempt 1 and retried callback must be absent
		holdDalKey := dal4wallet.NewHoldKey("u1", "h_retry_seq")
		assertRecordNotExists(t, raw, holdDalKey)
		tentativeIdemKey := newWalletIdempotencyKey("u1", "k_retry_seq")
		assertRecordNotExists(t, raw, tentativeIdemKey)
		assertNoRecordsPersisted(t, raw, stagedRetry.insertedRecords)
		assertTransactionCount(t, fctxRaw, 1) // only the intervening credit
	})

	// 3. Deterministic same-callback retry with intervening native commit of idempotency marker:
	t.Run("Hold_DeterministicRetry_InterveningIdempotencyCommit", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)
		fctxRaw := invoiceContext(raw, "u1")

		seq0 := 0
		stagedRetry := &stagedFaultDB{
			DB:               raw,
			failOnInsertCall: 2,
			retryOnFail:      true,
			betweenAttempts: func(db dal.DB) error {
				// Intervening commit inserts the idempotency marker
				idemKey := newWalletIdempotencyKey("u1", "k_retry_idem")
				idemDbo := &walletMoveIdempotencyDbo{
					Kind:      "hold",
					Operation: dbo4wallet.OpCmHold,
					Currency:  "committedme:EUR",
					Amount:    200,
				}
				idemDbo.CreatedAt = time.Now()
				return db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Insert(ctx, dalrecord.NewRecordWithData(idemKey, idemDbo))
				})
			},
		}
		fctxRetry := invoiceContext(stagedRetry, "u1")

		_, _, _, err := HoldInUserWallet(fctxRetry, HoldInUserWalletRequest{
			Currency:       "committedme:EUR",
			Amount:         200,
			HoldKey:        "h_retry_idem",
			IdempotencyKey: "k_retry_idem",
			ExpectedSeq:    &seq0,
		})
		if !errors.Is(err, ErrAlreadyProcessed) {
			t.Fatalf("want ErrAlreadyProcessed on retry with intervening idempotency marker, got %v", err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", stagedRetry.attempts)
		}

		// Wallet unchanged, tentative hold absent
		w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
		if w.Balance != 500 || w.Held != 0 || w.Seq != 0 {
			t.Fatalf("wallet changed on replay retry: %+v", w)
		}
		holdDalKey := dal4wallet.NewHoldKey("u1", "h_retry_idem")
		assertRecordNotExists(t, raw, holdDalKey)
		assertNoRecordsPersisted(t, raw, stagedRetry.insertedRecords)
		assertTransactionCount(t, fctxRaw, 0)
	})

	// 4. Deterministic same-callback retry without intervening changes (succeeds on attempt 2)
	t.Run("Hold_DeterministicRetry_CleanState", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)

		seq0 := 0
		stagedRetry := &stagedFaultDB{DB: raw, failOnInsertCall: 2, retryOnFail: true}
		fctxRetry := invoiceContext(stagedRetry, "u1")
		bal, held, avail, err := HoldInUserWallet(fctxRetry, HoldInUserWalletRequest{
			Currency:       "committedme:EUR",
			Amount:         200,
			HoldKey:        "h_retry_ok",
			IdempotencyKey: "k_retry_ok",
			ExpectedSeq:    &seq0,
		})
		if err != nil || bal != 500 || held != 200 || avail != 300 {
			t.Fatalf("retry hold: bal=%d held=%d avail=%d err=%v", bal, held, avail, err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", stagedRetry.attempts)
		}
		w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
		if w.Held != 200 || w.Seq != 1 {
			t.Fatalf("retried state mismatch: %+v", w)
		}
		holdRetryEntry := dal4wallet.NewHoldEntry("u1", "h_retry_ok", new(dbo4wallet.WalletHoldDbo))
		if err := raw.Get(context.Background(), holdRetryEntry.Record); err != nil {
			t.Fatalf("hold record must exist after retry: %v", err)
		}
		if holdRetryEntry.Data.State != dbo4wallet.HoldStateHeld {
			t.Fatalf("hold state = %s, want held", holdRetryEntry.Data.State)
		}
	})

	// 5. Stage matrix for ConsumeUserWalletHold:
	// Set 1 (hold record state update), Insert 1 (transaction row),
	// Insert 2 (idempotency record), Update 1 (final user update), Commit abort.
	consumeStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_set_1_hold_record", failSet: 1},
		{name: "fail_insert_1_txn_row", failInsert: 1},
		{name: "fail_insert_2_idem_marker", failInsert: 2},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range consumeStages {
		t.Run("Consume_"+tc.name, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, raw, "u1")
			initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)
			fctxRaw := invoiceContext(raw, "u1")

			// Create active hold first
			seq0 := 0
			_, _, _, err := HoldInUserWallet(fctxRaw, HoldInUserWalletRequest{
				Currency:       "committedme:EUR",
				Amount:         200,
				HoldKey:        "h_active",
				IdempotencyKey: "k_hold_active",
				ExpectedSeq:    &seq0,
			})
			if err != nil {
				t.Fatalf("create active hold: %v", err)
			}
			assertTransactionCount(t, fctxRaw, 1)

			seq1 := 1
			staged := &stagedFaultDB{
				DB:               raw,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxFault := invoiceContext(staged, "u1")

			_, _, _, err = ConsumeUserWalletHold(fctxFault, ConsumeUserWalletHoldRequest{
				Currency:       "committedme:EUR",
				HoldKey:        "h_active",
				IdempotencyKey: "k_cons_fail",
				ExpectedSeq:    &seq1,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on consume %s, got %v", tc.name, err)
			}

			// Verify rollback: hold MUST still be Held, not Consumed!
			holdEntry := dal4wallet.NewHoldEntry("u1", "h_active", new(dbo4wallet.WalletHoldDbo))
			if err := raw.Get(context.Background(), holdEntry.Record); err != nil {
				t.Fatalf("get hold: %v", err)
			}
			if holdEntry.Data.State != dbo4wallet.HoldStateHeld {
				t.Fatalf("hold state = %s, want held after rollback", holdEntry.Data.State)
			}
			w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
			if w.Balance != 500 || w.Held != 200 || w.Seq != 1 {
				t.Fatalf("wallet mutated on consume rollback: %+v", w)
			}
			consIdemKey := newWalletIdempotencyKey("u1", "k_cons_fail")
			assertRecordNotExists(t, raw, consIdemKey)
			assertNoRecordsPersisted(t, raw, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 1) // only initial hold transaction
		})
	}

	// 6. Stage matrix for ReleaseUserWalletHold:
	// Set 1 (hold record state update), Insert 1 (transaction row),
	// Insert 2 (idempotency record), Update 1 (final user update), Commit abort.
	releaseStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_set_1_hold_record", failSet: 1},
		{name: "fail_insert_1_txn_row", failInsert: 1},
		{name: "fail_insert_2_idem_marker", failInsert: 2},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range releaseStages {
		t.Run("Release_"+tc.name, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, raw, "u1")
			initPersistedScopedWallet(t, raw, "u1", 500, 0, 1000, 0)
			fctxRaw := invoiceContext(raw, "u1")

			// Create active hold first
			seq0 := 0
			_, _, _, err := HoldInUserWallet(fctxRaw, HoldInUserWalletRequest{
				Currency:       "committedme:EUR",
				Amount:         200,
				HoldKey:        "h_active",
				IdempotencyKey: "k_hold_active",
				ExpectedSeq:    &seq0,
			})
			if err != nil {
				t.Fatalf("create active hold: %v", err)
			}
			assertTransactionCount(t, fctxRaw, 1)

			seq1 := 1
			staged := &stagedFaultDB{
				DB:               raw,
				failOnInsertCall: tc.failInsert,
				failOnSetCall:    tc.failSet,
				failOnUpdateCall: tc.failUpdate,
				failOnCommit:     tc.failCommit,
			}
			fctxFault := invoiceContext(staged, "u1")

			_, _, _, err = ReleaseUserWalletHold(fctxFault, ReleaseUserWalletHoldRequest{
				Currency:       "committedme:EUR",
				HoldKey:        "h_active",
				IdempotencyKey: "k_rel_fail",
				ExpectedSeq:    &seq1,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on release %s, got %v", tc.name, err)
			}

			// Verify rollback: hold MUST still be Held, not Released!
			holdEntry := dal4wallet.NewHoldEntry("u1", "h_active", new(dbo4wallet.WalletHoldDbo))
			if err := raw.Get(context.Background(), holdEntry.Record); err != nil {
				t.Fatalf("get hold: %v", err)
			}
			if holdEntry.Data.State != dbo4wallet.HoldStateHeld {
				t.Fatalf("hold state = %s, want held after rollback", holdEntry.Data.State)
			}
			w := readPersistedUserWallet(t, raw, "u1", "committedme:EUR")
			if w.Balance != 500 || w.Held != 200 || w.Seq != 1 {
				t.Fatalf("wallet mutated on release rollback: %+v", w)
			}
			relIdemKey := newWalletIdempotencyKey("u1", "k_rel_fail")
			assertRecordNotExists(t, raw, relIdemKey)
			assertNoRecordsPersisted(t, raw, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 1)
		})
	}
}
