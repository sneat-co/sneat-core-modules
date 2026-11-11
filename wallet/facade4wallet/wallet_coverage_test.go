package facade4wallet

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/validation"
)

type coverageTx struct {
	dal.ReadwriteTransaction
	db *coverageFaultDB
}

func (tx *coverageTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	tx.db.existsCalls++
	if tx.db.failOnExistsCall > 0 && tx.db.existsCalls == tx.db.failOnExistsCall {
		return false, tx.db.failExistsErr
	}
	if tx.db.failExistsErr != nil && tx.db.failOnExistsCall == 0 {
		return false, tx.db.failExistsErr
	}
	return tx.ReadwriteTransaction.Exists(ctx, key)
}

func (tx *coverageTx) Get(ctx context.Context, record dalrecord.Record) error {
	tx.db.txGetCalls++
	if tx.db.failOnTxGetCall > 0 && tx.db.txGetCalls == tx.db.failOnTxGetCall {
		return tx.db.failTxGetErr
	}
	if tx.db.failTxGetErr != nil && tx.db.failOnTxGetCall == 0 {
		return tx.db.failTxGetErr
	}
	err := tx.ReadwriteTransaction.Get(ctx, record)
	if err == nil && tx.db.corruptHoldRecord {
		if hold, ok := record.Data().(*dbo4wallet.WalletHoldDbo); ok {
			hold.Amount = -1
		}
	}
	return err
}

type coverageFaultDB struct {
	dal.DB
	failOnExistsCall   int
	failExistsErr      error
	existsCalls        int
	failOnTxGetCall    int
	failTxGetErr       error
	txGetCalls         int
	failOnNonTxGetCall int
	failNonTxGetErr    error
	nonTxGetCalls      int
	// corruptHoldRecord is a defensive internal-contract simulation injecting a
	// post-read corrupted hold record to verify validation handling.
	corruptHoldRecord bool
}

func (db *coverageFaultDB) Get(ctx context.Context, record dalrecord.Record) error {
	db.nonTxGetCalls++
	if db.failOnNonTxGetCall > 0 && db.nonTxGetCalls == db.failOnNonTxGetCall {
		return db.failNonTxGetErr
	}
	if db.failNonTxGetErr != nil && db.failOnNonTxGetCall == 0 {
		return db.failNonTxGetErr
	}
	return db.DB.Get(ctx, record)
}

func (db *coverageFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, &coverageTx{
			ReadwriteTransaction: tx,
			db:                   db,
		})
	}, opts...)
}

func ptrInt(v int) *int {
	return &v
}

func newWalletHoldKey(userID, holdKey string) *dalrecord.Key {
	return dal4wallet.NewHoldKey(userID, holdKey)
}

func newWalletReversalSummaryKey(userID, origKey string) *dalrecord.Key {
	return newWalletReversalKey(userID, origKey)
}

// -----------------------------------------------------------------------------
// Group 1: scoped_wallet.go (9 statements)
// -----------------------------------------------------------------------------

func TestCoverage_ScopedWallet_MissingDB(t *testing.T) {
	errCtx := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated provider error")
	})
	fctx := facade.NewContextWithUserID(errCtx, "u1")
	_, err := GetScopedWalletItem(fctx, "committedme:EUR")
	if err == nil {
		t.Fatal("expected error without sneat db")
	}
}

func TestCoverage_ScopedWallet_DBGetError(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	fdb := &coverageFaultDB{DB: raw, failNonTxGetErr: errors.New("simulated get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), "u1")
	_, err := GetScopedWalletItem(fctx, "committedme:EUR")
	if err == nil {
		t.Fatal("expected error on db get failure")
	}
}

func TestCoverage_ScopedWallet_NilWalletMap(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_cov_nil_wallet"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	item, err := GetScopedWalletItem(fctx, "committedme:EUR")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if item.Balance != 0 || item.Available != 0 {
		t.Fatalf("expected zero item, got %+v", item)
	}
}

func TestCoverage_GetUserWalletMove_MissingDB(t *testing.T) {
	errCtx := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated provider error")
	})
	fctx := facade.NewContextWithUserID(errCtx, "u1")
	_, err := GetUserWalletMove(fctx, "some_key")
	if err == nil {
		t.Fatal("expected error without sneat db")
	}
}

func TestCoverage_GetUserWalletMove_TxGetError(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u1"
	txID := "tx_err_cov_1"
	idemKey := newWalletIdempotencyKey(userID, "idem_err_cov_1")
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "debit",
		Operation:     dbo4wallet.OpCmCharge,
		Currency:      "committedme:EUR",
		Amount:        100,
		TransactionID: txID,
	}
	idemDbo.CreatedAt = time.Now()
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(idemKey, idemDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fdb := &coverageFaultDB{DB: raw, failOnNonTxGetCall: 2, failNonTxGetErr: errors.New("simulated tx get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	_, err := GetUserWalletMove(fctx, "idem_err_cov_1")
	if err == nil || !strings.Contains(err.Error(), "failed to get transaction") {
		t.Fatalf("expected failed to get transaction error, got: %v", err)
	}
}

func TestCoverage_GetUserWalletMove_IdemGetError(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u1"
	fdb := &coverageFaultDB{DB: raw, failOnNonTxGetCall: 1, failNonTxGetErr: errors.New("simulated idem get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	_, err := GetUserWalletMove(fctx, "some_key")
	if err == nil || !strings.Contains(err.Error(), "failed to get idempotency marker") {
		t.Fatalf("expected failed to get idempotency marker error, got: %v", err)
	}
}

func TestCoverage_GetUserWalletMove_DirectTxGetError(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u1"
	fdb := &coverageFaultDB{DB: raw, failOnNonTxGetCall: 2, failNonTxGetErr: errors.New("simulated direct tx get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	_, err := GetUserWalletMove(fctx, "ghost_key")
	if err == nil || !strings.Contains(err.Error(), "failed to get transaction") {
		t.Fatalf("expected failed to get transaction error, got: %v", err)
	}
}

func TestCoverage_UpdateWalletItemBounds_SeqExhausted(t *testing.T) {
	item := dbo4wallet.WalletItem{
		Balance: 100,
		Seq:     math.MaxInt,
	}
	err := updateWalletItemBounds(&item, "committedme:EUR", 1000)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Group 2: topup_user_wallet.go (3 statements)
// -----------------------------------------------------------------------------

func TestCoverage_Topup_CashInOverflow(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_topup_overflow"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": {
			Balance: 100,
			CashIn:  math.MaxInt - 10,
			Seq:     1,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := TopupUserWalletRequest{
		Amount:                  20,
		Currency:                "EUR",
		PaymentProviderChargeID: "p_charge_1",
	}
	_, _, err := TopupUserWallet(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "cashIn overflow on topup") {
		t.Fatalf("expected cashIn overflow on topup, got: %v", err)
	}
}

func TestCoverage_Topup_SeqExhausted(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_topup_seq"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": {
			Balance: 100,
			CashIn:  100,
			Seq:     math.MaxInt,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := TopupUserWalletRequest{
		Amount:                  10,
		Currency:                "EUR",
		PaymentProviderChargeID: "p_charge_2",
	}
	_, _, err := TopupUserWallet(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Group 3: wallet_move.go (9 statements)
// -----------------------------------------------------------------------------

func TestCoverage_IsRequestedWithdrawalOperation(t *testing.T) {
	if isRequestedWithdrawalOperation("unknown_op") {
		t.Fatal("expected false for unknown operation")
	}
	for _, op := range []string{"wallet_refund", "refund", "withdrawal", "requested_refund"} {
		if !isRequestedWithdrawalOperation(op) {
			t.Fatalf("expected true for %s", op)
		}
	}
}

func TestCoverage_Move_IdempotencyExistsError(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_idem_exists_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	initialItem := dbo4wallet.WalletItem{
		Balance:        1000,
		CashIn:         1000,
		OverdraftLimit: 0,
		Seq:            1,
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": initialItem,
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}

	simErr := errors.New("simulated idempotency exists check failure")
	fdb := &coverageFaultDB{DB: raw, failExistsErr: simErr}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)

	req := WalletMoveRequest{
		Amount:         50,
		Currency:       "EUR",
		IdempotencyKey: "idem_move_fault_1",
		Operation:      "fee",
	}
	_, err := SpendFromUserWallet(fctx, req)
	if err == nil {
		t.Fatal("expected error from SpendFromUserWallet on idempotency exists failure")
	}
	if !errors.Is(err, simErr) {
		t.Fatalf("expected errors.Is propagation of simErr, got: %v", err)
	}
	const expectedMsg = "failed to check wallet idempotency key"
	if !strings.Contains(err.Error(), expectedMsg) {
		t.Fatalf("expected error message to contain %q, got: %v", expectedMsg, err)
	}

	// Assert no mutation on raw user record / wallet item
	userPost := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), userPost.Record); err != nil {
		t.Fatalf("failed to re-read user from raw DB: %v", err)
	}
	gotItem := userPost.Data.Wallet["EUR"]
	if gotItem != initialItem {
		t.Fatalf("wallet item mutated on aborted move: got %+v, want %+v", gotItem, initialItem)
	}

	// Assert idempotency record does not exist
	idemKey := newWalletIdempotencyKey(userID, req.IdempotencyKey)
	idemRec := dalrecord.NewRecordWithData(idemKey, new(walletMoveIdempotencyDbo))
	if err := raw.Get(context.Background(), idemRec); err == nil {
		t.Fatal("idempotency record must not exist after aborted move")
	} else if !dalrecord.IsNotFound(err) {
		t.Fatalf("expected record not found for idempotency record, got: %v", err)
	}
}

func TestCoverage_Move_Withdraw_UnregisteredScope(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_unreg"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := WalletMoveRequest{
		Amount:         10,
		Currency:       "unregistered:EUR",
		IdempotencyKey: "k_unreg",
		Operation:      "wallet_refund",
	}
	_, err := WithdrawFromUserWallet(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("expected ErrScopedCurrencyNotAllowed, got: %v", err)
	}
}

func TestCoverage_Move_ProviderOutflow_UnregisteredScope(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_unreg_outflow"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := WalletMoveRequest{
		Amount:         10,
		Currency:       "unregistered:EUR",
		IdempotencyKey: "k_unreg_outflow",
		Operation:      "dispute_withdrawal",
	}
	_, err := RecordProviderOutflow(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("expected ErrScopedCurrencyNotAllowed, got: %v", err)
	}
}

func TestCoverage_Move_GameCurrency_Outflow(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_game_outflow"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := walletMoveTxWorker(fctx, tx, params, WalletMoveRequest{
			Amount:         10,
			Currency:       dbo4wallet.GameCoinCurrency,
			IdempotencyKey: "k_game_outflow",
			Operation:      "withdrawal",
		}, moveWithdraw)
		return err
	})
	if !errors.Is(err, dbo4wallet.ErrGameCurrencyNotAllowed) {
		t.Fatalf("expected ErrGameCurrencyNotAllowed, got: %v", err)
	}
}

func TestCoverage_Move_Spend_NegativeAmount_PublicRejection(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_neg_spend"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	_, err := SpendFromUserWallet(fctx, WalletMoveRequest{
		Amount:         -20,
		Currency:       "EUR",
		IdempotencyKey: "k_neg_spend",
		Operation:      "fee",
	})
	if err == nil {
		t.Fatal("expected error for negative amount on SpendFromUserWallet")
	}
	var fieldErr validation.ErrBadFieldValue
	if !errors.As(err, &fieldErr) || fieldErr.Field != "amount" {
		t.Fatalf("expected ErrBadFieldValue for amount, got: %v", err)
	}
}

func TestCoverage_Move_Withdraw_NegativeAmount_PublicRejection(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_neg_withdraw"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	_, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Amount:         -20,
		Currency:       "EUR",
		IdempotencyKey: "k_neg_withdraw",
		Operation:      "refund",
	})
	if err == nil {
		t.Fatal("expected error for negative amount on WithdrawFromUserWallet")
	}
	var fieldErr validation.ErrBadFieldValue
	if !errors.As(err, &fieldErr) || fieldErr.Field != "amount" {
		t.Fatalf("expected ErrBadFieldValue for amount, got: %v", err)
	}
}

func TestCoverage_Move_ProviderOutflow_CashOutOverflow(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_provider_cashout_ovf"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": {
			Balance: 1000,
			CashOut: math.MaxInt - 10,
			Seq:     1,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := WalletMoveRequest{
		Amount:         20,
		Currency:       "EUR",
		IdempotencyKey: "k_provider_cashout_ovf",
		Operation:      "dispute_outflow",
	}
	_, err := RecordProviderOutflow(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "cashOut overflow on provider outflow") {
		t.Fatalf("expected cashOut overflow on provider outflow, got: %v", err)
	}
}

func TestCoverage_Move_ProviderOutflow_BalanceUnderflow(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_underflow_provider"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": {
			Balance:        math.MinInt + 10,
			CashIn:         1000,
			OverdraftLimit: math.MaxInt,
			Seq:            1,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := WalletMoveRequest{
		Amount:         20,
		Currency:       "EUR",
		IdempotencyKey: "k_underflow_provider",
		Operation:      "dispute_outflow",
	}
	_, err := RecordProviderOutflow(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "balance underflow on provider outflow") {
		t.Fatalf("expected balance underflow on provider outflow, got: %v", err)
	}
}

func TestCoverage_Move_SeqExhausted(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_move_seq_exhausted"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"EUR": {
			Balance: 100,
			Seq:     math.MaxInt,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := WalletMoveRequest{
		Amount:         10,
		Currency:       "EUR",
		IdempotencyKey: "k_seq_exhausted",
		Operation:      "reward",
		ExpectedSeq:    ptrInt(math.MaxInt),
	}
	_, err := CreditUserWallet(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Group 4: wallet_reversal.go (9 statements)
// -----------------------------------------------------------------------------

func TestCoverage_Reversal_IdemExistsError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_idem_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 100, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fdb := &coverageFaultDB{DB: raw, failExistsErr: errors.New("simulated idem exists err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    "tx_orig",
		IdempotencyKey: "rev_idem_1",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to check wallet idempotency key") {
		t.Fatalf("expected failed to check wallet idempotency key, got: %v", err)
	}
}

func TestCoverage_Reversal_NilWalletMap(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_nil_wallet"
	seedInvoiceUser(t, raw, userID)
	now := time.Now()
	txID := "tx_rev_orig_nil"
	origDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -100,
		Balance:   100,
		Scope:     "committedme",
		Seq:       1,
	}
	origDbo.CreatedAt = now
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, origDbo)
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, txnEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    txID,
		IdempotencyKey: "rev_idem_nil_w",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err != nil {
		t.Fatalf("expected success with nil wallet map, got: %v", err)
	}
}

func TestCoverage_Reversal_OrigTxGetError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_orig_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 100, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 on tx.Get is user record (succeeds).
	// Call 2 on tx.Get is origEntry.Record (fails).
	fdb := &coverageFaultDB{DB: raw, failOnTxGetCall: 2, failTxGetErr: errors.New("simulated orig tx get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    "tx_orig",
		IdempotencyKey: "rev_idem_orig_err",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to get original transaction") {
		t.Fatalf("expected failed to get original transaction, got: %v", err)
	}
}

func TestCoverage_Reversal_OrigIdemGetError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_orig_idem_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 100, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 is user record (succeeds).
	// Call 2 is origEntry.Record (NotFound in memory DB).
	// Call 3 is origIdemKey record (fails with injected error).
	fdb := &coverageFaultDB{DB: raw, failOnTxGetCall: 3, failTxGetErr: errors.New("simulated orig idem get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    "nonexistent_tx_so_tries_idem",
		IdempotencyKey: "rev_idem_orig_idem_err",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to get original idempotency record") {
		t.Fatalf("expected failed to get original idempotency record, got: %v", err)
	}
}

func TestCoverage_Reversal_SummaryGetError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_summary_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 100, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	txID := "tx_rev_summary_test"
	origDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -100,
		Balance:   100,
		Scope:     "committedme",
		Seq:       1,
	}
	origDbo.CreatedAt = time.Now()
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, origDbo)
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, txnEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 is user record (succeeds).
	// Call 2 is origEntry.Record (succeeds).
	// Call 3 is revSummaryRecord (fails).
	fdb := &coverageFaultDB{DB: raw, failOnTxGetCall: 3, failTxGetErr: errors.New("simulated summary get error")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    txID,
		IdempotencyKey: "rev_idem_summary_err",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to read reversal summary") {
		t.Fatalf("expected failed to read reversal summary, got: %v", err)
	}
}

// TestCoverage_Reversal_TotalReversedOverflow exercises public corrupt-storage refusal
// where an invalid negative TotalReversed summary value triggers safe integer overflow defense.
func TestCoverage_Reversal_TotalReversedOverflow(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_overflow"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 100, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	txID := "tx_rev_overflow"
	origDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -1000,
		Balance:   100,
		Scope:     "committedme",
		Seq:       1,
	}
	origDbo.CreatedAt = time.Now()
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, origDbo)
	summaryKey := newWalletReversalSummaryKey(userID, txID)
	summaryDbo := &walletReversalSummaryDbo{
		TotalReversed: -100,
	}
	summaryDbo.CreatedAt = time.Now()
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, txnEntry.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(summaryKey, summaryDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    txID,
		IdempotencyKey: "rev_idem_overflow",
		Currency:       "committedme:EUR",
		Amount:         500,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "total reversed would overflow") {
		t.Fatalf("expected total reversed would overflow, got: %v", err)
	}
}

func TestCoverage_Reversal_NegativeAmount_PublicRejection(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_neg_amount"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    "tx_any",
		IdempotencyKey: "rev_idem_neg",
		Currency:       "committedme:EUR",
		Amount:         -20,
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if err == nil {
		t.Fatal("expected error for negative amount on ReverseUserWalletMove")
	}
	var fieldErr validation.ErrBadFieldValue
	if !errors.As(err, &fieldErr) || fieldErr.Field != "amount" {
		t.Fatalf("expected ErrBadFieldValue for amount, got: %v", err)
	}
}

func TestCoverage_Reversal_SeqExhausted(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rev_seq_exhausted"
	seedInvoiceUser(t, raw, userID)
	txID := "tx_orig_seq"
	origDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    -100,
		Balance:   100,
		Scope:     "committedme",
		Seq:       1,
	}
	origDbo.CreatedAt = time.Now()
	txnEntry := dal4wallet.NewTransactionEntry(userID, txID, origDbo)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: 100,
			Seq:     math.MaxInt,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, txnEntry.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReverseUserWalletMoveRequest{
		OriginalKey:    txID,
		IdempotencyKey: "rev_idem_seq",
		Currency:       "committedme:EUR",
		Amount:         50,
		ExpectedSeq:    ptrInt(math.MaxInt),
	}
	_, _, _, err := ReverseUserWalletMove(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Group 5: wallet_hold.go (42 statements)
// -----------------------------------------------------------------------------

func TestCoverage_Hold_Validations(t *testing.T) {
	// HoldInUserWalletRequest
	if err := (HoldInUserWalletRequest{Currency: "committedme:EUR", Amount: 10, HoldKey: "", IdempotencyKey: "k"}).validate(); err == nil {
		t.Fatal("expected err for empty holdKey")
	}
	if err := (HoldInUserWalletRequest{Currency: "committedme:EUR", Amount: 10, HoldKey: "h", IdempotencyKey: ""}).validate(); err == nil {
		t.Fatal("expected err for empty idempotencyKey")
	}

	// ReleaseUserWalletHoldRequest
	if err := (ReleaseUserWalletHoldRequest{Currency: "EUR", HoldKey: "h", IdempotencyKey: "k"}).validate(); err == nil {
		t.Fatal("expected err for non-scoped currency")
	}
	if err := (ReleaseUserWalletHoldRequest{Currency: "committedme:EUR", HoldKey: "", IdempotencyKey: "k"}).validate(); err == nil {
		t.Fatal("expected err for empty holdKey")
	}
	if err := (ReleaseUserWalletHoldRequest{Currency: "committedme:EUR", HoldKey: "h", IdempotencyKey: ""}).validate(); err == nil {
		t.Fatal("expected err for empty idempotencyKey")
	}

	// ConsumeUserWalletHoldRequest
	if err := (ConsumeUserWalletHoldRequest{Currency: "EUR", HoldKey: "h", IdempotencyKey: "k"}).validate(); err == nil {
		t.Fatal("expected err for non-scoped currency")
	}
	if err := (ConsumeUserWalletHoldRequest{Currency: "committedme:EUR", HoldKey: "", IdempotencyKey: "k"}).validate(); err == nil {
		t.Fatal("expected err for empty holdKey")
	}
	if err := (ConsumeUserWalletHoldRequest{Currency: "committedme:EUR", HoldKey: "h", IdempotencyKey: ""}).validate(); err == nil {
		t.Fatal("expected err for empty idempotencyKey")
	}
}

func TestCoverage_Hold_IdemExistsError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_idem_err"
	seedInvoiceUser(t, raw, userID)
	fdb := &coverageFaultDB{DB: raw, failExistsErr: errors.New("simulated idem exists err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h1",
		IdempotencyKey: "idem1",
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to check wallet idempotency key") {
		t.Fatalf("expected failed to check wallet idempotency key, got: %v", err)
	}
}

func TestCoverage_Hold_NilWalletMap(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_nil_w"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h_nil_w",
		IdempotencyKey: "idem_nil_w",
		ExpectedSeq:    ptrInt(0),
		AllowOverdraft: true,
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if err != nil {
		t.Fatalf("expected success with nil wallet map, got: %v", err)
	}
}

func TestCoverage_Hold_HeldOverflow(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_overflow"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: math.MaxInt,
			Held:    math.MaxInt - 10,
			Seq:     1,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         20,
		HoldKey:        "h_overflow",
		IdempotencyKey: "idem_overflow",
		ExpectedSeq:    ptrInt(1),
		AllowOverdraft: true,
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "held amount would overflow") {
		t.Fatalf("expected held amount would overflow, got: %v", err)
	}
}

func TestCoverage_Hold_KeyExistsError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_key_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: 1000,
			Seq:     1,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 on Exists is idemKey (passes).
	// Call 2 on Exists is holdDalKey (fails).
	fdb := &coverageFaultDB{DB: raw, failOnExistsCall: 2, failExistsErr: errors.New("simulated hold key exists err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h_key_err",
		IdempotencyKey: "idem_key_err",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to check hold key") {
		t.Fatalf("expected failed to check hold key, got: %v", err)
	}
}

func TestCoverage_Hold_DuplicateHoldKey(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_dup"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: 1000,
			Seq:     1,
		},
	}
	holdKey := newWalletHoldKey(userID, "dup_h")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "dup_h",
		IdempotencyKey: "idem_dup_h",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected hold key already exists, got: %v", err)
	}
}

func TestCoverage_Hold_SeqExhausted(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_seq"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: 1000,
			Seq:     math.MaxInt,
		},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := HoldInUserWalletRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		HoldKey:        "h_seq",
		IdempotencyKey: "idem_seq",
		ExpectedSeq:    ptrInt(math.MaxInt),
	}
	_, _, _, err := HoldInUserWallet(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// Defensive internal-contract test verifying that direct worker invocation rejects an inconsistent scope spec.
func TestCoverage_Hold_InvalidHoldRecord(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_hold_inv_rec"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, _, err := holdInUserWalletTx(fctx, tx, params, HoldInUserWalletRequest{
			Currency:       "committedme:EUR",
			Amount:         100,
			HoldKey:        "h_inv",
			IdempotencyKey: "idem_inv",
			ExpectedSeq:    ptrInt(1),
		}, dbo4wallet.ScopeSpec{Product: "different-slug"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "invalid hold record to insert") {
		t.Fatalf("expected invalid hold record to insert, got: %v", err)
	}
}

// Release tests
func TestCoverage_Release_ValidationFailure(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	_, _, _, err := ReleaseUserWalletHold(ctx, ReleaseUserWalletHoldRequest{HoldKey: ""})
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func TestCoverage_Release_UnregisteredScope(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	fctx := facade.NewContextWithUserID(withDB(raw, nil), "u1")
	_, _, _, err := ReleaseUserWalletHold(fctx, ReleaseUserWalletHoldRequest{
		Currency:       "unregistered:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem1",
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("expected ErrScopedCurrencyNotAllowed, got: %v", err)
	}
}

func TestCoverage_Release_IdemExistsError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_idem_err"
	seedInvoiceUser(t, raw, userID)
	fdb := &coverageFaultDB{DB: raw, failExistsErr: errors.New("simulated idem exists err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_rel",
		IdempotencyKey: "idem_rel_err",
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to check wallet idempotency key") {
		t.Fatalf("expected failed to check wallet idempotency key, got: %v", err)
	}
}

func TestCoverage_Release_IdemReplay(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_replay"
	seedInvoiceUser(t, raw, userID)
	idemKey := newWalletIdempotencyKey(userID, "idem_rel_rep")
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:      "hold_release",
		Operation: dbo4wallet.OpCmHoldRelease,
		Currency:  "committedme:EUR",
		Amount:    100,
	}
	idemDbo.CreatedAt = time.Now()
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(idemKey, idemDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_rel_rep",
		IdempotencyKey: "idem_rel_rep",
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("expected ErrAlreadyProcessed, got: %v", err)
	}
}

func TestCoverage_Release_NilWalletMap(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_nil_w"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	spec, _ := dbo4wallet.GetScopeSpec("committedme")
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	// params.User.Data.Wallet is nil
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, _, err := releaseUserWalletHoldTx(fctx, tx, params, ReleaseUserWalletHoldRequest{
			Currency:       "committedme:EUR",
			HoldKey:        "h_missing",
			IdempotencyKey: "idem_nil_w_rel",
			ExpectedSeq:    ptrInt(0),
		}, spec)
		return err
	})
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("expected ErrHoldNotFound, got: %v", err)
	}
}

func TestCoverage_Release_ExpectedSeqMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_seq_mis"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem_mis",
		ExpectedSeq:    ptrInt(999),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

func TestCoverage_Release_HoldNotFound(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_notfound"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "missing_h",
		IdempotencyKey: "idem_notfound",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("expected ErrHoldNotFound, got: %v", err)
	}
}

func TestCoverage_Release_HoldGetDBError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_get_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 on tx.Get is user record (succeeds).
	// Call 2 on tx.Get is holdRecord (fails).
	fdb := &coverageFaultDB{DB: raw, failOnTxGetCall: 2, failTxGetErr: errors.New("simulated hold get err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem_get_err",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "simulated hold get err") {
		t.Fatalf("expected simulated hold get err, got: %v", err)
	}
}

func TestCoverage_Release_InvalidHoldRecord(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_inv_hold"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	holdKey := newWalletHoldKey(userID, "h_inv_rec")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fdb := &coverageFaultDB{DB: raw, corruptHoldRecord: true}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_inv_rec",
		IdempotencyKey: "idem_inv_rec",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "invalid hold record") {
		t.Fatalf("expected invalid hold record, got: %v", err)
	}
}

func TestCoverage_Release_CurrencyMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_cur_mis"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	holdKey := newWalletHoldKey(userID, "h_cur_mis")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:USD",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_cur_mis",
		IdempotencyKey: "idem_cur_mis",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("expected ErrScopeRefused, got: %v", err)
	}
}

// Defensive internal-contract test verifying that direct worker invocation rejects an inconsistent scope spec.
func TestCoverage_Release_ScopeMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_scope_mis"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	holdKey := newWalletHoldKey(userID, "h_scope_mis")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Held: 200, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, _, err := releaseUserWalletHoldTx(fctx, tx, params, ReleaseUserWalletHoldRequest{
			Currency:       "committedme:EUR",
			HoldKey:        "h_scope_mis",
			IdempotencyKey: "idem_scope_mis",
			ExpectedSeq:    ptrInt(1),
		}, dbo4wallet.ScopeSpec{Product: "other-scope"})
		return err
	})
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("expected ErrScopeRefused, got: %v", err)
	}
}

func TestCoverage_Release_InconsistentAggregateHeld(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_inconsist"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Held: 50, Seq: 1},
	}
	holdKey := newWalletHoldKey(userID, "h_inconsist")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_inconsist",
		IdempotencyKey: "idem_inconsist",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "inconsistent aggregate held") {
		t.Fatalf("expected inconsistent aggregate held, got: %v", err)
	}
}

func TestCoverage_Release_SeqExhausted(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_rel_seq_ex"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Held: 200, Seq: math.MaxInt},
	}
	holdKey := newWalletHoldKey(userID, "h_seq_ex")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ReleaseUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_seq_ex",
		IdempotencyKey: "idem_seq_ex",
		ExpectedSeq:    ptrInt(math.MaxInt),
	}
	_, _, _, err := ReleaseUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

// Consume tests
func TestCoverage_Consume_ValidationFailure(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	_, _, _, err := ConsumeUserWalletHold(ctx, ConsumeUserWalletHoldRequest{HoldKey: ""})
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func TestCoverage_Consume_UnregisteredScope(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	fctx := facade.NewContextWithUserID(withDB(raw, nil), "u1")
	_, _, _, err := ConsumeUserWalletHold(fctx, ConsumeUserWalletHoldRequest{
		Currency:       "unregistered:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem1",
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("expected ErrScopedCurrencyNotAllowed, got: %v", err)
	}
}

func TestCoverage_Consume_IdemExistsError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_idem_err"
	seedInvoiceUser(t, raw, userID)
	fdb := &coverageFaultDB{DB: raw, failExistsErr: errors.New("simulated idem exists err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_con",
		IdempotencyKey: "idem_con_err",
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "failed to check wallet idempotency key") {
		t.Fatalf("expected failed to check wallet idempotency key, got: %v", err)
	}
}

func TestCoverage_Consume_IdemReplay(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_replay"
	seedInvoiceUser(t, raw, userID)
	idemKey := newWalletIdempotencyKey(userID, "idem_con_rep")
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:      "debit",
		Operation: dbo4wallet.OpCmCharge,
		Currency:  "committedme:EUR",
		Amount:    100,
	}
	idemDbo.CreatedAt = time.Now()
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(idemKey, idemDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_con_rep",
		IdempotencyKey: "idem_con_rep",
		ExpectedSeq:    ptrInt(0),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("expected ErrAlreadyProcessed, got: %v", err)
	}
}

func TestCoverage_Consume_NilWalletMap(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_nil_w"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	spec, _ := dbo4wallet.GetScopeSpec("committedme")
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, _, err := consumeUserWalletHoldTx(fctx, tx, params, ConsumeUserWalletHoldRequest{
			Currency:       "committedme:EUR",
			HoldKey:        "h_missing",
			IdempotencyKey: "idem_nil_w_con",
			ExpectedSeq:    ptrInt(0),
		}, spec)
		return err
	})
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("expected ErrHoldNotFound, got: %v", err)
	}
}

func TestCoverage_Consume_ExpectedSeqMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_seq_mis"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem_con_mis",
		ExpectedSeq:    ptrInt(999),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}

func TestCoverage_Consume_HoldNotFound(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_notfound"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "missing_h",
		IdempotencyKey: "idem_con_notfound",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("expected ErrHoldNotFound, got: %v", err)
	}
}

func TestCoverage_Consume_HoldGetDBError(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_get_err"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	// Call 1 on tx.Get is user record (succeeds).
	// Call 2 on tx.Get is holdRecord (fails).
	fdb := &coverageFaultDB{DB: raw, failOnTxGetCall: 2, failTxGetErr: errors.New("simulated hold get err")}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h1",
		IdempotencyKey: "idem_con_get_err",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "simulated hold get err") {
		t.Fatalf("expected simulated hold get err, got: %v", err)
	}
}

func TestCoverage_Consume_InvalidHoldRecord(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_inv_hold"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	holdKey := newWalletHoldKey(userID, "h_inv_rec_con")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fdb := &coverageFaultDB{DB: raw, corruptHoldRecord: true}
	fctx := facade.NewContextWithUserID(withDB(fdb, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_inv_rec_con",
		IdempotencyKey: "idem_inv_rec_con",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "invalid hold record") {
		t.Fatalf("expected invalid hold record, got: %v", err)
	}
}

func TestCoverage_Consume_HoldStateNotHeld(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_state_not_held"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Seq: 1},
	}
	holdKey := newWalletHoldKey(userID, "h_rel_state")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateReleased,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_rel_state",
		IdempotencyKey: "idem_rel_state",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatalf("expected ErrHoldNotFound, got: %v", err)
	}
}

// Defensive internal-contract test verifying that direct worker invocation rejects an inconsistent scope spec.
func TestCoverage_Consume_ScopeMismatch(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_scope_mis"
	seedInvoiceUser(t, raw, userID)
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	holdKey := newWalletHoldKey(userID, "h_scope_mis_con")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    100,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	params := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntry(userID),
	}
	params.User.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {Balance: 1000, Held: 200, Seq: 1},
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, _, err := consumeUserWalletHoldTx(fctx, tx, params, ConsumeUserWalletHoldRequest{
			Currency:       "committedme:EUR",
			HoldKey:        "h_scope_mis_con",
			IdempotencyKey: "idem_scope_mis_con",
			ExpectedSeq:    ptrInt(1),
		}, dbo4wallet.ScopeSpec{Product: "other-scope"})
		return err
	})
	if !errors.Is(err, dbo4wallet.ErrScopeRefused) {
		t.Fatalf("expected ErrScopeRefused, got: %v", err)
	}
}

func TestCoverage_Consume_BalanceUnderflow(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_underflow"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance:        math.MinInt + 5,
			Held:           100,
			OverdraftLimit: math.MaxInt,
			Seq:            1,
		},
	}
	holdKey := newWalletHoldKey(userID, "h_underflow_con")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    20,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_underflow_con",
		IdempotencyKey: "idem_underflow_con",
		ExpectedSeq:    ptrInt(1),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if err == nil || !strings.Contains(err.Error(), "balance underflow") {
		t.Fatalf("expected balance underflow, got: %v", err)
	}
}

func TestCoverage_Consume_SeqExhausted(t *testing.T) {
	registerCommittedMeScope(t)
	raw := sneatcoretesting.NewMemoryDB()
	userID := "u_con_seq_ex"
	seedInvoiceUser(t, raw, userID)
	user := dbo4userus.NewUserEntry(userID)
	if err := raw.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance: 1000,
			Held:    100,
			Seq:     math.MaxInt,
		},
	}
	holdKey := newWalletHoldKey(userID, "h_seq_ex_con")
	holdDbo := &dbo4wallet.WalletHoldDbo{
		State:     dbo4wallet.HoldStateHeld,
		Currency:  "committedme:EUR",
		Amount:    50,
		Scope:     "committedme",
		CreatedAt: time.Now(),
	}
	if err := raw.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dalrecord.NewRecordWithData(holdKey, holdDbo))
	}); err != nil {
		t.Fatal(err)
	}
	fctx := facade.NewContextWithUserID(withDB(raw, nil), userID)
	req := ConsumeUserWalletHoldRequest{
		Currency:       "committedme:EUR",
		HoldKey:        "h_seq_ex_con",
		IdempotencyKey: "idem_seq_ex_con",
		ExpectedSeq:    ptrInt(math.MaxInt),
	}
	_, _, _, err := ConsumeUserWalletHold(fctx, req)
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("expected ErrWalletStale, got: %v", err)
	}
}
