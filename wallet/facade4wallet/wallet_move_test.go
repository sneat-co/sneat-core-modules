package facade4wallet

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type faultyTx struct {
	dal.ReadwriteTransaction
	failExists       error
	failExistsOnCall int
	existsCalls      int
	failInsertMulti  error
	insertCalls      int
	failInsertOnCall int // 1-based; 0 = never
}

func (t *faultyTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	if t.failInsertMulti != nil {
		return t.failInsertMulti
	}
	return t.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (t *faultyTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	t.existsCalls++
	if t.failExistsOnCall > 0 && t.failExistsOnCall == t.existsCalls {
		return false, t.failExists
	}
	if t.failExists != nil && t.failExistsOnCall == 0 {
		return false, t.failExists
	}
	return t.ReadwriteTransaction.Exists(ctx, key)
}

func (t *faultyTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	t.insertCalls++
	if t.failInsertOnCall == t.insertCalls {
		return errors.New("injected insert failure")
	}
	return t.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func seedParams(userID, currency string, balance int) *dal4userus.UserWorkerParams {
	user := dbo4userus.NewUserEntry(userID)
	if currency != "" {
		user.Data.Wallet = map[string]dbo4wallet.WalletItem{currency: {Balance: balance}}
	}
	return &dal4userus.UserWorkerParams{User: user, Started: time.Now()}
}

func initPersistedWallet(t *testing.T, db dal.DB, userID, currency string, balance, held, cashIn, cashOut, limit, seq int) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	if err := db.Get(context.Background(), user.Record); err != nil {
		t.Fatalf("get user %s: %v", userID, err)
	}
	if user.Data.Wallet == nil {
		user.Data.Wallet = make(map[string]dbo4wallet.WalletItem)
	}
	user.Data.Wallet[currency] = dbo4wallet.WalletItem{
		Balance:        balance,
		Held:           held,
		CashIn:         cashIn,
		CashOut:        cashOut,
		OverdraftLimit: limit,
		Seq:            seq,
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatalf("init wallet %s: %v", userID, err)
	}
}

func TestWalletMoveRequest_validate(t *testing.T) {
	base := WalletMoveRequest{Currency: "EUR", Amount: 100, IdempotencyKey: "k1", Operation: "stake-hold"}
	cases := []struct {
		name    string
		mutate  func(*WalletMoveRequest)
		wantErr bool
	}{
		{"valid", func(*WalletMoveRequest) {}, false},
		{"no-currency", func(r *WalletMoveRequest) { r.Currency = "" }, true},
		{"zero-amount", func(r *WalletMoveRequest) { r.Amount = 0 }, true},
		{"negative-amount", func(r *WalletMoveRequest) { r.Amount = -5 }, true},
		{"no-key", func(r *WalletMoveRequest) { r.IdempotencyKey = "" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.mutate(&r)
			if err := r.validate(); (err != nil) != tc.wantErr {
				t.Fatalf("validate() err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestWalletMove_DebitAndCreditNative(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedWallet(t, db, "u1", "EUR", 1000, 0, 1000, 0, 0, 0)
	fctx := invoiceContext(db, "u1")

	// Spend 300
	bal, err := SpendFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         300,
		IdempotencyKey: "hold:c1",
		Operation:      "stake-hold",
	})
	if err != nil || bal != 700 {
		t.Fatalf("spend: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != 700 || w.Seq != 1 {
		t.Fatalf("wallet after spend: %+v", w)
	}

	// CashIn must remain untouched
	if w.CashIn != 1000 {
		t.Fatalf("CashIn changed: got %d, want 1000", w.CashIn)
	}

	// Credit 150
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         150,
		IdempotencyKey: "settle:c1",
		Operation:      "stake-refund",
	})
	if err != nil || bal != 850 {
		t.Fatalf("credit: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != 850 || w.Seq != 2 || w.CashIn != 1000 {
		t.Fatalf("wallet after credit: %+v", w)
	}

	// Insufficient funds on spend
	_, err = SpendFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         900,
		IdempotencyKey: "hold:c2",
		Operation:      "stake-hold",
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("insufficient funds: want ErrInsufficientFunds, got %v", err)
	}

	// Replay spend: ErrAlreadyProcessed, no money moves
	_, err = SpendFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         300,
		IdempotencyKey: "hold:c1",
		Operation:      "stake-hold",
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("spend replay: want ErrAlreadyProcessed, got %v", err)
	}
	w = readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != 850 {
		t.Fatalf("balance mutated on replay: %d", w.Balance)
	}
}

func TestWalletMove_M1_OperationBinding(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedWallet(t, db, "u1", "committedme:EUR", 1000, 0, 0, 0, 1000, 0)
	fctx := invoiceContext(db, "u1")

	seq0 := 0

	// 1. Scoped CreditUserWallet with wrong operation "cm-charge" -> rejected
	_, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		IdempotencyKey: "k_cred_bad_op",
		Operation:      dbo4wallet.OpCmCharge,
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("credit with cm-charge: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// 2. Scoped CreditUserWallet with empty operation -> rejected
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		IdempotencyKey: "k_cred_empty_op",
		Operation:      "",
		ExpectedSeq:    &seq0,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("credit with empty op: want ErrScopedCurrencyNotAllowed, got %v", err)
	}

	// 3. Scoped CreditUserWallet with OpCmCredit -> succeeds
	bal, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		IdempotencyKey: "k_cred_ok",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    &seq0,
	})
	if err != nil || bal != 1100 {
		t.Fatalf("credit with OpCmCredit: bal=%d err=%v", bal, err)
	}

	// 4. Scoped WithdrawFromUserWallet with internal CM operation or money-in operation -> rejected
	seq1 := 1
	for _, badOp := range []string{dbo4wallet.OpCmCharge, dbo4wallet.OpCmCredit, dbo4wallet.OpCmHold, dbo4wallet.OpCmHoldRelease, dbo4wallet.OpCmReversal, "topup", "dispute_withdrawal"} {
		_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
			Currency:       "committedme:EUR",
			Amount:         50,
			IdempotencyKey: "k_wd_" + badOp,
			Operation:      badOp,
			ExpectedSeq:    &seq1,
		})
		if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
			t.Fatalf("withdraw with %s: want ErrScopedCurrencyNotAllowed, got %v", badOp, err)
		}
	}

	// 5. Scoped RecordProviderOutflow with internal CM operation, money-in operation, or requested withdrawal -> rejected
	for _, badOp := range []string{dbo4wallet.OpCmCharge, dbo4wallet.OpCmCredit, dbo4wallet.OpCmHold, dbo4wallet.OpCmHoldRelease, dbo4wallet.OpCmReversal, "topup", "wallet_refund"} {
		_, err = RecordProviderOutflow(fctx, WalletMoveRequest{
			Currency:       "committedme:EUR",
			Amount:         50,
			IdempotencyKey: "k_po_" + badOp,
			Operation:      badOp,
		})
		if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
			t.Fatalf("provider outflow with %s: want ErrScopedCurrencyNotAllowed, got %v", badOp, err)
		}
	}

	// 5b. Plain currency preserves legacy behavior: arbitrary audit operation "topup" is retained on withdrawal and provider outflow while enforcing standard wallet rules
	seedInvoiceUser(t, db, "u2")
	initPersistedWallet(t, db, "u2", "EUR", 150, 0, 150, 0, 0, 0)
	fctxPlain := invoiceContext(db, "u2")

	bal, err = WithdrawFromUserWallet(fctxPlain, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         50,
		IdempotencyKey: "k_plain_wd_topup",
		Operation:      "topup",
	})
	if err != nil || bal != 100 {
		t.Fatalf("plain withdraw with topup: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, db, "u2", "EUR")
	if w.Balance != 100 || w.Held != 0 || w.Available() != 100 || w.CashOut != 50 || w.CashIn != 150 || w.Seq != 1 {
		t.Fatalf("plain withdraw with topup committed state: %+v", w)
	}
	row, err := GetUserWalletMove(fctxPlain, "k_plain_wd_topup")
	if err != nil {
		t.Fatalf("get row k_plain_wd_topup: %v", err)
	}
	if row.Data.Operation != "topup" {
		t.Fatalf("row operation = %q, want %q", row.Data.Operation, "topup")
	}

	bal, err = RecordProviderOutflow(fctxPlain, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         50,
		IdempotencyKey: "k_plain_po_topup",
		Operation:      "topup",
	})
	if err != nil || bal != 50 {
		t.Fatalf("plain provider outflow with topup: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u2", "EUR")
	if w.Balance != 50 || w.CashOut != 100 || w.CashIn != 150 || w.Seq != 2 {
		t.Fatalf("plain provider outflow with topup committed state: %+v", w)
	}
	row, err = GetUserWalletMove(fctxPlain, "k_plain_po_topup")
	if err != nil {
		t.Fatalf("get row k_plain_po_topup: %v", err)
	}
	if row.Data.Operation != "topup" {
		t.Fatalf("row operation = %q, want %q", row.Data.Operation, "topup")
	}

	// 5c. Plain currency cross-operation labels: arbitrary labels "dispute_withdrawal" and "wallet_refund" are retained while enforcing normal withdrawal limits and mandatory provider outflow debt rules
	bal, err = WithdrawFromUserWallet(fctxPlain, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         50,
		IdempotencyKey: "k_plain_wd_po",
		Operation:      "dispute_withdrawal",
	})
	if err != nil || bal != 0 {
		t.Fatalf("plain withdraw with dispute_withdrawal: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u2", "EUR")
	if w.Balance != 0 || w.Held != 0 || w.Available() != 0 || w.CashOut != 150 || w.CashIn != 150 || w.Seq != 3 {
		t.Fatalf("plain withdraw with dispute_withdrawal committed state: %+v", w)
	}
	row, err = GetUserWalletMove(fctxPlain, "k_plain_wd_po")
	if err != nil {
		t.Fatalf("get row k_plain_wd_po: %v", err)
	}
	if row.Data.Operation != "dispute_withdrawal" {
		t.Fatalf("row operation = %q, want %q", row.Data.Operation, "dispute_withdrawal")
	}

	bal, err = RecordProviderOutflow(fctxPlain, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         50,
		IdempotencyKey: "k_plain_po_wd",
		Operation:      "wallet_refund",
	})
	if err != nil || bal != -50 {
		t.Fatalf("plain provider outflow with wallet_refund: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u2", "EUR")
	if w.Balance != -50 || w.OverdraftLimit != 50 || w.CashOut != 200 || w.CashIn != 150 || w.Seq != 4 {
		t.Fatalf("plain provider outflow with wallet_refund committed state: %+v", w)
	}
	row, err = GetUserWalletMove(fctxPlain, "k_plain_po_wd")
	if err != nil {
		t.Fatalf("get row k_plain_po_wd: %v", err)
	}
	if row.Data.Operation != "wallet_refund" {
		t.Fatalf("row operation = %q, want %q", row.Data.Operation, "wallet_refund")
	}
	if row.Data.Overdrawn != 50 {
		t.Fatalf("overdrawn = %d, want 50", row.Data.Overdrawn)
	}

	// 6. Scoped RecordProviderOutflow with dispute_withdrawal -> succeeds
	bal, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_po_ok",
		Operation:      "dispute_withdrawal",
	})
	if err != nil || bal != 1050 {
		t.Fatalf("provider outflow with dispute_withdrawal: bal=%d err=%v", bal, err)
	}

	// 7. Scoped WithdrawFromUserWallet when scope does not permit refund -> rejected
	dbo4wallet.ResetScopeRegistry()
	_ = dbo4wallet.RegisterScope(dbo4wallet.ScopeSpec{
		Product:                    "committedme",
		Currencies:                 []string{"EUR"},
		RefundableToOriginalMethod: false, // NO REFUND
		Operations:                 []string{"wallet_refund"},
	})
	_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_wd_norefund",
		Operation:      "wallet_refund",
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("withdraw without refund permission: want ErrScopedCurrencyNotAllowed, got %v", err)
	}
}

func TestWalletMove_M2_RequestedWithdrawalCeilingVsProviderOutflow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	// Balance: 1000, Held: 900 -> Available: 100; CashIn: 1000, CashOut: 0 -> Withdrawable: 1000
	initPersistedWallet(t, db, "u1", "EUR", 1000, 900, 1000, 0, 0, 0)
	fctx := invoiceContext(db, "u1")

	// 1. Requested withdrawal of 500 fails: Available is 100, cannot spend open hold
	_, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         500,
		IdempotencyKey: "wd_500",
		Operation:      "withdrawal",
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("withdraw 500: want ErrInsufficientFunds, got %v", err)
	}

	// 2. Requested withdrawal of 101 fails: Available is 100
	_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         101,
		IdempotencyKey: "wd_101",
		Operation:      "withdrawal",
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("withdraw 101: want ErrInsufficientFunds, got %v", err)
	}

	// 3. Requested withdrawal of 100 succeeds (ceiling = min(Available, CashIn - CashOut) = 100)
	bal, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         100,
		IdempotencyKey: "wd_100",
		Operation:      "withdrawal",
	})
	if err != nil || bal != 900 {
		t.Fatalf("withdraw 100: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != 900 || w.Held != 900 || w.Available() != 0 || w.CashOut != 100 || w.CashIn != 1000 {
		t.Fatalf("after withdraw 100: %+v", w)
	}

	// 4. Further requested withdrawal of even 1 cent fails (Available = 0)
	_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         1,
		IdempotencyKey: "wd_1",
		Operation:      "withdrawal",
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("withdraw with 0 available: want ErrInsufficientFunds, got %v", err)
	}

	// 5. Mandatory provider outflow of 500 on same user succeeds in full!
	// Provider outflow is NOT gated by Available or CashIn.
	bal, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         500,
		IdempotencyKey: "po_500",
		Operation:      "dispute_outflow",
	})
	if err != nil || bal != 400 {
		t.Fatalf("provider outflow 500: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != 400 || w.Held != 900 || w.Available() != -500 || w.CashOut != 600 {
		t.Fatalf("after provider outflow 500: %+v", w)
	}

	// 6. Another provider outflow of 1000 drives balance negative to -600
	bal, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         1000,
		IdempotencyKey: "po_1000",
		Operation:      "dispute_outflow_2",
	})
	if err != nil || bal != -600 {
		t.Fatalf("provider outflow 1000: bal=%d err=%v", bal, err)
	}
	w = readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Balance != -600 || w.OverdraftLimit != 600 || w.CashOut != 1600 {
		t.Fatalf("after provider outflow 1000: %+v", w)
	}

	// Verify overdrawn was stamped on the transaction row
	moveRow, err := GetUserWalletMove(fctx, "po_1000")
	if err != nil {
		t.Fatalf("get po_1000 row: %v", err)
	}
	if moveRow.Data.Overdrawn != 600 {
		t.Fatalf("overdrawn = %d, want 600", moveRow.Data.Overdrawn)
	}
}

func TestWalletMove_M3_ExpectedSeqSemantics(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedWallet(t, db, "u1", "committedme:EUR", 100, 0, 0, 0, 1000, 2)
	initPersistedWallet(t, db, "u1", "EUR", 100, 0, 100, 0, 0, 2)
	fctx := invoiceContext(db, "u1")

	// 1. Scoped CM Credit: nil ExpectedSeq -> ErrWalletStale (M3)
	_, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_nil_seq",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    nil,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("scoped credit nil seq: want ErrWalletStale, got %v", err)
	}

	// 2. Scoped CM Credit: wrong ExpectedSeq -> ErrWalletStale (M3)
	wrongSeq := 1
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_wrong_seq",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    &wrongSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("scoped credit wrong seq: want ErrWalletStale, got %v", err)
	}

	// 3. Scoped CM Credit: matching ExpectedSeq=2 -> succeeds
	seq2 := 2
	bal, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_ok_seq",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    &seq2,
	})
	if err != nil || bal != 150 {
		t.Fatalf("scoped credit matching seq: bal=%d err=%v", bal, err)
	}

	// 4. Replay of idempotency key succeeds even after sequence advanced
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         50,
		IdempotencyKey: "k_ok_seq",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    &seq2, // old seq in replay
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}

	// 5. Plain currency credit: nil ExpectedSeq succeeds (non-CM semantics preserved)
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         20,
		IdempotencyKey: "k_plain_nil_seq",
		Operation:      "stake_refund",
		ExpectedSeq:    nil,
	})
	if err != nil || bal != 120 {
		t.Fatalf("plain credit nil seq: bal=%d err=%v", bal, err)
	}

	// 6. Plain currency credit with matching ExpectedSeq=3 succeeds
	seq3 := 3
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_plain_match_seq",
		Operation:      "stake_refund",
		ExpectedSeq:    &seq3,
	})
	if err != nil || bal != 130 {
		t.Fatalf("plain credit match seq: bal=%d err=%v", bal, err)
	}

	// 7. Plain currency credit with wrong ExpectedSeq fails
	wrongSeq = 99
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_plain_wrong_seq",
		Operation:      "stake_refund",
		ExpectedSeq:    &wrongSeq,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("plain credit wrong seq: want ErrWalletStale, got %v", err)
	}

	// 8. Provider outflow with nil ExpectedSeq succeeds (provider semantics preserved)
	bal, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_po_nil_seq",
		Operation:      "dispute_outflow",
		ExpectedSeq:    nil,
	})
	if err != nil || bal != 120 {
		t.Fatalf("provider outflow nil seq: bal=%d err=%v", bal, err)
	}
}

func TestWalletMove_M4_ArithmeticChecks(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedWallet(t, db, "u1", "EUR", math.MaxInt-10, 0, 1000, 0, 0, 0)
	fctx := invoiceContext(db, "u1")

	// Credit balance overflow
	_, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         20,
		IdempotencyKey: "k_ovf_cred",
		Operation:      "credit",
	})
	if err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("credit overflow: want overflow error, got %v", err)
	}

	// Withdraw exceeding paid-in ceiling (CashIn - CashOut = 10, requested = 20)
	initPersistedWallet(t, db, "u1", "EUR", 1000, 0, math.MaxInt, math.MaxInt-10, 0, 1)
	_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         20,
		IdempotencyKey: "k_ovf_wd",
		Operation:      "withdrawal",
	})
	if !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("withdraw exceeding paid-in ceiling: want ErrWithdrawalExceedsPaidIn, got %v", err)
	}

	// CashOut overflow on provider outflow
	_, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         20,
		IdempotencyKey: "k_ovf_po",
		Operation:      "provider_outflow",
	})
	if err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("provider outflow cashout overflow: want overflow error, got %v", err)
	}
}

func TestWalletMove_M2_NegativeBalanceRecoveryAndMaxInt(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	// Start with negative balance: -400
	initPersistedWallet(t, db, "u1", "EUR", -400, 0, 1000, 0, 1000, 0)
	fctx := invoiceContext(db, "u1")

	// 1. Partial debt recovery: B = -400, credit 100 -> B = -300, Recovered = 100
	bal, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         100,
		IdempotencyKey: "k_part_rec",
		Operation:      "credit",
	})
	if err != nil || bal != -300 {
		t.Fatalf("partial debt recovery credit: bal=%d err=%v", bal, err)
	}
	row1, err := GetUserWalletMove(fctx, "k_part_rec")
	if err != nil {
		t.Fatalf("get k_part_rec: %v", err)
	}
	if row1.Data.Recovered != 100 {
		t.Fatalf("row1 Recovered = %d, want 100", row1.Data.Recovered)
	}

	// 2. Full debt recovery: B = -300, credit 300 -> B = 0, Recovered = 300
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         300,
		IdempotencyKey: "k_full_rec",
		Operation:      "credit",
	})
	if err != nil || bal != 0 {
		t.Fatalf("full debt recovery credit: bal=%d err=%v", bal, err)
	}
	row2, err := GetUserWalletMove(fctx, "k_full_rec")
	if err != nil {
		t.Fatalf("get k_full_rec: %v", err)
	}
	if row2.Data.Recovered != 300 {
		t.Fatalf("row2 Recovered = %d, want 300", row2.Data.Recovered)
	}

	// 3. Above debt recovery: start with B = -400, credit 600 -> B = 200, Recovered = 400
	initPersistedWallet(t, db, "u1", "EUR", -400, 0, 1000, 0, 1000, 2)
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         600,
		IdempotencyKey: "k_above_rec",
		Operation:      "credit",
	})
	if err != nil || bal != 200 {
		t.Fatalf("above debt recovery credit: bal=%d err=%v", bal, err)
	}
	row3, err := GetUserWalletMove(fctx, "k_above_rec")
	if err != nil {
		t.Fatalf("get k_above_rec: %v", err)
	}
	if row3.Data.Recovered != 400 {
		t.Fatalf("row3 Recovered = %d, want 400", row3.Data.Recovered)
	}

	// 4. Maximum representable credit from 0
	initPersistedWallet(t, db, "u1", "EUR", 0, 0, 0, 0, 0, 3)
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         math.MaxInt,
		IdempotencyKey: "k_max_cred",
		Operation:      "credit",
	})
	if err != nil || bal != math.MaxInt {
		t.Fatalf("max int credit: bal=%d err=%v", bal, err)
	}

	// 5. Overflow comparison safety with negative balance:
	// Balance = -100, credit math.MaxInt: safe without wrapping!
	initPersistedWallet(t, db, "u1", "EUR", -100, 0, 0, 0, 1000, 4)
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         math.MaxInt,
		IdempotencyKey: "k_neg_max_cred",
		Operation:      "credit",
	})
	if err != nil || bal != math.MaxInt-100 {
		t.Fatalf("negative balance max credit: bal=%d err=%v", bal, err)
	}

	// 6. Overflow comparison when Balance = 10 and credit math.MaxInt fails cleanly
	initPersistedWallet(t, db, "u1", "EUR", 10, 0, 0, 0, 0, 5)
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         math.MaxInt,
		IdempotencyKey: "k_pos_max_cred",
		Operation:      "credit",
	})
	if err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("overflow credit: want overflow error, got %v", err)
	}
}

func TestWalletMove_M3_SequenceExhaustion(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	// Wallet right before exhaustion: Seq = math.MaxInt - 1
	initPersistedWallet(t, db, "u1", "EUR", 500, 0, 500, 0, 0, math.MaxInt-1)
	fctx := invoiceContext(db, "u1")

	// Perform a move that advances Seq to math.MaxInt
	bal, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_last_seq",
		Operation:      "credit",
	})
	if err != nil || bal != 510 {
		t.Fatalf("advance to max seq: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, db, "u1", "EUR")
	if w.Seq != math.MaxInt {
		t.Fatalf("wallet seq = %d, want math.MaxInt", w.Seq)
	}

	// 1. Replay of the existing key k_last_seq succeeds (preserves durable replay first!)
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_last_seq",
		Operation:      "credit",
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay at max seq: want ErrAlreadyProcessed, got %v", err)
	}

	// 2. New credit attempt at exhausted sequence is refused with ErrWalletStale and no effects
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_exhausted_cred",
		Operation:      "credit",
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("new credit at max seq: want ErrWalletStale, got %v", err)
	}

	// 3. New withdraw attempt at exhausted sequence is refused with ErrWalletStale and no effects
	_, err = WithdrawFromUserWallet(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_exhausted_wd",
		Operation:      "withdrawal",
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("new withdraw at max seq: want ErrWalletStale, got %v", err)
	}

	// 4. New provider outflow attempt at exhausted sequence is refused with ErrWalletStale and no effects
	_, err = RecordProviderOutflow(fctx, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         10,
		IdempotencyKey: "k_exhausted_po",
		Operation:      "provider_outflow",
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("new provider outflow at max seq: want ErrWalletStale, got %v", err)
	}

	// Wallet remains completely untouched
	wAfter := readPersistedUserWallet(t, db, "u1", "EUR")
	if wAfter.Balance != 510 || wAfter.Seq != math.MaxInt {
		t.Fatalf("wallet mutated on exhausted sequence attempts: %+v", wAfter)
	}
}

func TestWalletMove_M7_UnregisteredScopedBalanceReadAndUnrelatedSave(t *testing.T) {
	// Registry is EMPTY: committedme is NOT registered
	dbo4wallet.ResetScopeRegistry()
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")

	// 1. Seed user directly in DAL with an unregistered scoped item
	user := dbo4userus.NewUserEntry("u1")
	if err := db.Get(context.Background(), user.Record); err != nil {
		t.Fatal(err)
	}
	user.Data.Wallet = map[string]dbo4wallet.WalletItem{
		"committedme:EUR": {
			Balance:        -400,
			OverdraftLimit: 1000,
			Seq:            3,
		},
	}
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Perform an unrelated read/modify/save of the user
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		reloaded := dbo4userus.NewUserEntry("u1")
		if err := tx.Get(ctx, reloaded.Record); err != nil {
			return err
		}
		// Modify unrelated field
		reloaded.Data.CountryID = "FR"
		return tx.Set(ctx, reloaded.Record)
	}); err != nil {
		t.Fatalf("unrelated save with unregistered scoped data failed: %v", err)
	}

	// 3. Re-read and verify both the unrelated modification and the scoped balance persisted
	reloaded := dbo4userus.NewUserEntry("u1")
	if err := db.Get(context.Background(), reloaded.Record); err != nil {
		t.Fatal(err)
	}
	if reloaded.Data.CountryID != "FR" {
		t.Fatalf("CountryID=%s, want FR", reloaded.Data.CountryID)
	}
	scopedItem := reloaded.Data.Wallet["committedme:EUR"]
	if scopedItem.Balance != -400 || scopedItem.OverdraftLimit != 1000 || scopedItem.Seq != 3 {
		t.Fatalf("unregistered scoped balance corrupted: %+v", scopedItem)
	}

	// 4. Any attempt to move money on the unregistered scope fails closed!
	fctx := invoiceContext(db, "u1")
	seq3 := 3
	_, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         100,
		IdempotencyKey: "k_unreg_cred",
		Operation:      dbo4wallet.OpCmCredit,
		ExpectedSeq:    &seq3,
	})
	if !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("move on unregistered scope must fail: got %v", err)
	}
}

func TestWalletMove_M7_TransactionalRollback(t *testing.T) {
	// 1. Stage matrix for SpendFromUserWallet:
	// Insert 1 (transaction row), Insert 2 (idempotency record),
	// Update 1 (final user update), and Commit abort.
	moveStages := []struct {
		name       string
		failInsert int
		failSet    int
		failUpdate int
		failCommit bool
	}{
		{name: "fail_insert_1_txn_row", failInsert: 1},
		{name: "fail_insert_2_idem_marker", failInsert: 2},
		{name: "fail_update_1_user_record", failUpdate: 1},
		{name: "fail_commit_abort", failCommit: true},
	}

	for _, tc := range moveStages {
		t.Run("Spend_"+tc.name, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			seedInvoiceUser(t, raw, "u1")
			initPersistedWallet(t, raw, "u1", "EUR", 1000, 0, 1000, 0, 0, 0)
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
			_, err := SpendFromUserWallet(fctxFault, WalletMoveRequest{
				Currency:       "EUR",
				Amount:         300,
				IdempotencyKey: "k_fault_" + tc.name,
				Operation:      "spend",
				ExpectedSeq:    &seq0,
			})
			if !errors.Is(err, errStagedFault) {
				t.Fatalf("want errStagedFault on %s, got %v", tc.name, err)
			}

			// Verify all-or-none rollback on raw DB
			w := readPersistedUserWallet(t, raw, "u1", "EUR")
			if w.Balance != 1000 || w.Seq != 0 {
				t.Fatalf("wallet mutated on %s rollback: %+v", tc.name, w)
			}
			idemKey := newWalletIdempotencyKey("u1", "k_fault_"+tc.name)
			assertRecordNotExists(t, raw, idemKey)
			assertNoRecordsPersisted(t, raw, staged.insertedRecords)
			assertTransactionCount(t, fctxRaw, 0)
		})
	}

	// 2. Deterministic same-callback retry with intervening native commit changing sequence:
	// After attempt 1 aborts, a legitimate intervening native transaction commits a credit,
	// advancing user wallet sequence. The retried spend callback reloads fresh committed user state,
	// detects the stale sequence mismatch (ErrWalletStale), and exits without extra effects.
	t.Run("Spend_DeterministicRetry_InterveningSequenceCommit", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedWallet(t, raw, "u1", "EUR", 1000, 0, 1000, 0, 0, 0)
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
					Currency:       "EUR",
					Amount:         50,
					IdempotencyKey: "k_inter_move_credit",
					Operation:      "credit",
					ExpectedSeq:    &seq0,
				})
				return err
			},
		}
		fctxRetry := invoiceContext(stagedRetry, "u1")

		_, err := SpendFromUserWallet(fctxRetry, WalletMoveRequest{
			Currency:       "EUR",
			Amount:         300,
			IdempotencyKey: "k_retry_spend_seq",
			Operation:      "spend",
			ExpectedSeq:    &seq0,
		})
		if !errors.Is(err, dbo4wallet.ErrWalletStale) {
			t.Fatalf("want ErrWalletStale on retry with intervening sequence change, got %v", err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", stagedRetry.attempts)
		}

		// Fresh committed state must have ONLY the legitimate intervening credit
		w := readPersistedUserWallet(t, raw, "u1", "EUR")
		if w.Balance != 1050 || w.Seq != 1 {
			t.Fatalf("retried state mismatch: %+v", w)
		}
		interIdemKey := newWalletIdempotencyKey("u1", "k_inter_move_credit")
		assertRecordExists(t, raw, interIdemKey)

		// All tentative writes from attempt 1 and retried callback must be absent
		tentativeIdemKey := newWalletIdempotencyKey("u1", "k_retry_spend_seq")
		assertRecordNotExists(t, raw, tentativeIdemKey)
		assertNoRecordsPersisted(t, raw, stagedRetry.insertedRecords)
		assertTransactionCount(t, fctxRaw, 1) // only the intervening credit
	})

	// 3. Deterministic same-callback retry with clean state (succeeds on attempt 2)
	t.Run("Spend_DeterministicRetry_CleanState", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedWallet(t, raw, "u1", "EUR", 1000, 0, 1000, 0, 0, 0)
		fctxRaw := invoiceContext(raw, "u1")

		seq0 := 0
		stagedRetry := &stagedFaultDB{DB: raw, failOnInsertCall: 2, retryOnFail: true}
		fctxRetry := invoiceContext(stagedRetry, "u1")
		bal, err := SpendFromUserWallet(fctxRetry, WalletMoveRequest{
			Currency:       "EUR",
			Amount:         300,
			IdempotencyKey: "k_retry_staged",
			Operation:      "spend",
			ExpectedSeq:    &seq0,
		})
		if err != nil || bal != 700 {
			t.Fatalf("spend retry: bal=%d err=%v", bal, err)
		}
		if stagedRetry.attempts != 2 {
			t.Fatalf("stagedRetry attempts = %d, want 2", stagedRetry.attempts)
		}
		w := readPersistedUserWallet(t, raw, "u1", "EUR")
		if w.Balance != 700 || w.Seq != 1 {
			t.Fatalf("wallet after retry mismatch: %+v", w)
		}
		idemRetryKey := newWalletIdempotencyKey("u1", "k_retry_staged")
		assertRecordExists(t, raw, idemRetryKey)
		assertTransactionCount(t, fctxRaw, 1)

		// Replay of retried key returns ErrAlreadyProcessed without extra effects
		_, err = SpendFromUserWallet(fctxRetry, WalletMoveRequest{
			Currency:       "EUR",
			Amount:         300,
			IdempotencyKey: "k_retry_staged",
			Operation:      "spend",
		})
		if !errors.Is(err, ErrAlreadyProcessed) {
			t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
		}
		assertTransactionCount(t, fctxRaw, 1)
	})

	// 4. Commit fault with stagedFaultDB failOnCommit = true
	t.Run("Spend_CommitFault_RollbackAndRecovery", func(t *testing.T) {
		raw := sneatcoretesting.NewMemoryDB()
		seedInvoiceUser(t, raw, "u1")
		initPersistedWallet(t, raw, "u1", "EUR", 700, 0, 1000, 0, 0, 1)
		fctxRaw := invoiceContext(raw, "u1")

		stagedCommit := &stagedFaultDB{DB: raw, failOnCommit: true}
		fctxFault := invoiceContext(stagedCommit, "u1")

		seq1 := 1
		_, err := SpendFromUserWallet(fctxFault, WalletMoveRequest{
			Currency:       "EUR",
			Amount:         100,
			IdempotencyKey: "k_fault_commit",
			Operation:      "spend",
			ExpectedSeq:    &seq1,
		})
		if !errors.Is(err, errStagedFault) {
			t.Fatalf("commit fault: want errStagedFault, got %v", err)
		}

		// Wallet completely unchanged
		w := readPersistedUserWallet(t, raw, "u1", "EUR")
		if w.Balance != 700 || w.Seq != 1 {
			t.Fatalf("wallet mutated on commit fault rollback: %+v", w)
		}
		assertRecordNotExists(t, raw, newWalletIdempotencyKey("u1", "k_fault_commit"))
		assertNoRecordsPersisted(t, raw, stagedCommit.insertedRecords)
		assertTransactionCount(t, fctxRaw, 0)

		// Subsequent spend on clean DB succeeds
		bal, err := SpendFromUserWallet(fctxRaw, WalletMoveRequest{
			Currency:       "EUR",
			Amount:         100,
			IdempotencyKey: "k_fault_commit",
			Operation:      "spend",
			ExpectedSeq:    &seq1,
		})
		if err != nil || bal != 600 {
			t.Fatalf("retry after commit rollback: bal=%d err=%v", bal, err)
		}
		w = readPersistedUserWallet(t, raw, "u1", "EUR")
		if w.Balance != 600 || w.Seq != 2 {
			t.Fatalf("wallet after commit retry: %+v", w)
		}
		assertRecordExists(t, raw, newWalletIdempotencyKey("u1", "k_fault_commit"))
		assertTransactionCount(t, fctxRaw, 1)
	})
}

func TestWalletMove_CrossUserIsolation(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	seedInvoiceUser(t, db, "u2")
	initPersistedWallet(t, db, "u1", "EUR", 100, 0, 100, 0, 0, 0)
	initPersistedWallet(t, db, "u2", "EUR", 100, 0, 100, 0, 0, 0)

	fctx1 := invoiceContext(db, "u1")
	fctx2 := invoiceContext(db, "u2")

	// User 1 uses key "idem_shared"
	bal1, err := SpendFromUserWallet(fctx1, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         50,
		IdempotencyKey: "idem_shared",
		Operation:      "spend",
	})
	if err != nil || bal1 != 50 {
		t.Fatalf("user 1 spend: bal=%d err=%v", bal1, err)
	}

	// User 2 uses the exact same key "idem_shared" -> must succeed because idempotency is per-user
	bal2, err := SpendFromUserWallet(fctx2, WalletMoveRequest{
		Currency:       "EUR",
		Amount:         30,
		IdempotencyKey: "idem_shared",
		Operation:      "spend",
	})
	if err != nil || bal2 != 70 {
		t.Fatalf("user 2 spend with same key: bal=%d err=%v", bal2, err)
	}
}

func TestWalletMove_ConcurrentCreditWithSameIdempotencyKeyCommitsOnce(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	fctx := invoiceContext(db, "u1")

	req := WalletMoveRequest{
		Currency:       dbo4wallet.GameCoinCurrency,
		Amount:         100,
		IdempotencyKey: "coin:daily:u1:2026-07-24",
		Operation:      "coin_daily_grant",
	}
	const callers = 16

	start := make(chan struct{})
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			_, err := CreditUserWallet(fctx, req)
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)

	var committed int
	for err := range errCh {
		switch {
		case err == nil:
			committed++
		case errors.Is(err, ErrAlreadyProcessed):
			// Expected loser: the durable marker inserted by the winner exists.
		default:
			t.Errorf("concurrent credit returned unexpected error: %v", err)
		}
	}
	if committed != 1 {
		t.Fatalf("committed credits = %d, want exactly 1", committed)
	}
}

func TestWalletMove_ErrorBranches(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	initPersistedWallet(t, db, "u1", "EUR", 1000, 0, 1000, 0, 0, 0)
	fctx := invoiceContext(db, "u1")

	// Missing currency validation error
	if _, err := SpendFromUserWallet(fctx, WalletMoveRequest{Amount: 10, IdempotencyKey: "k"}); err == nil {
		t.Fatal("want validation error for missing currency")
	}

	// Game currency withdrawal forbidden
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Currency: dbo4wallet.GameCoinCurrency, Amount: 10, IdempotencyKey: "k"}); err == nil {
		t.Fatal("want error for game currency withdrawal")
	}

	// Game currency provider outflow forbidden
	if _, err := RecordProviderOutflow(fctx, WalletMoveRequest{Currency: dbo4wallet.GameCoinCurrency, Amount: 10, IdempotencyKey: "k"}); err == nil {
		t.Fatal("want error for game currency provider outflow")
	}

	// Scoped direct spend forbidden
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()
	if _, err := SpendFromUserWallet(fctx, WalletMoveRequest{Currency: "committedme:EUR", Amount: 10, IdempotencyKey: "k"}); !errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed) {
		t.Fatalf("want ErrScopedCurrencyNotAllowed, got %v", err)
	}
}

func TestWalletMove_ScopedCreditAndWriteOff(t *testing.T) {
	registerCommittedMeScope(t)
	defer dbo4wallet.ResetScopeRegistry()

	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	// Balance: -300, OverdraftLimit: 1000, Seq: 4
	initPersistedWallet(t, db, "u1", "committedme:EUR", -300, 0, 0, 0, 1000, 4)
	fctx := invoiceContext(db, "u1")

	// WriteOff credit exceeding max(0, -Balance) is refused with stale
	seq4 := 4
	_, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         350, // exceeds -Balance 300
		IdempotencyKey: "k_wo_excess",
		Operation:      dbo4wallet.OpCmCredit,
		WriteOff:       true,
		ExpectedSeq:    &seq4,
	})
	if !errors.Is(err, dbo4wallet.ErrWalletStale) {
		t.Fatalf("excess write-off: want ErrWalletStale, got %v", err)
	}

	// WriteOff credit within max(0, -Balance) succeeds
	bal, err := CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         300,
		IdempotencyKey: "k_wo_ok",
		Operation:      dbo4wallet.OpCmCredit,
		Ref:            "overdraft_written_off:1",
		WriteOff:       true,
		ExpectedSeq:    &seq4,
	})
	if err != nil || bal != 0 {
		t.Fatalf("write-off credit: bal=%d err=%v", bal, err)
	}
	w := readPersistedUserWallet(t, db, "u1", "committedme:EUR")
	if w.CashIn != 0 {
		t.Fatalf("credit must never raise CashIn, got %d", w.CashIn)
	}
	if w.Seq != 5 {
		t.Fatalf("seq=%d, want 5", w.Seq)
	}

	// Replay of credit idempotency key returns ErrAlreadyProcessed
	_, err = CreditUserWallet(fctx, WalletMoveRequest{
		Currency:       "committedme:EUR",
		Amount:         300,
		IdempotencyKey: "k_wo_ok",
		Operation:      dbo4wallet.OpCmCredit,
	})
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}
}

func TestWalletMoveIdempotencyDbo_Validate(t *testing.T) {
	valid := &walletMoveIdempotencyDbo{Currency: "EUR", Amount: 10}
	valid.CreatedAt = time.Now()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid dbo: %v", err)
	}
	if err := (&walletMoveIdempotencyDbo{Amount: 10}).Validate(); err == nil {
		t.Fatal("want error for missing currency")
	}
	if err := (&walletMoveIdempotencyDbo{Currency: "EUR"}).Validate(); err == nil {
		t.Fatal("want error for missing amount")
	}
}
