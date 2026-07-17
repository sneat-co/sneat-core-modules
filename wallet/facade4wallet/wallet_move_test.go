package facade4wallet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// faultyTx wraps a real transaction and injects failures on Exists / the Nth
// Insert, to exercise the defensive I/O error branches with real error handling.
type faultyTx struct {
	dal.ReadwriteTransaction
	failExists       error
	failInsertMulti  error
	insertCalls      int
	failInsertOnCall int // 1-based; 0 = never
}

func (t *faultyTx) InsertMulti(ctx context.Context, records []dal.Record, opts ...dal.InsertOption) error {
	if t.failInsertMulti != nil {
		return t.failInsertMulti
	}
	return t.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (t *faultyTx) Exists(ctx context.Context, key *dal.Key) (bool, error) {
	if t.failExists != nil {
		return false, t.failExists
	}
	return t.ReadwriteTransaction.Exists(ctx, key)
}

func (t *faultyTx) Insert(ctx context.Context, record dal.Record, opts ...dal.InsertOption) error {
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

// runWorker executes walletMoveTxWorker inside one memory transaction, optionally
// wrapping the tx (fault injection). Returns the worker result.
func runWorker(t *testing.T, db dal.DB, params *dal4userus.UserWorkerParams, req WalletMoveRequest, isDebit bool, wrap func(dal.ReadwriteTransaction) dal.ReadwriteTransaction) (bal int, err error) {
	t.Helper()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fctx := facade.NewContextWithUserID(ctx, params.User.ID)
		if wrap != nil {
			tx = wrap(tx)
		}
		bal, err = walletMoveTxWorker(fctx, tx, params, req, isDebit)
		return err
	})
	return bal, err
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

func TestWalletMove_DebitSuccess(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	bal, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1", Operation: "stake-hold"}, true, nil)
	if err != nil {
		t.Fatalf("debit: %v", err)
	}
	if bal != 700 || params.User.Data.Wallet["EUR"].Balance != 700 {
		t.Fatalf("balance = %d / %d, want 700", bal, params.User.Data.Wallet["EUR"].Balance)
	}
}

func TestWalletMove_CreditSuccess_NilWalletMap(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "", 0) // no wallet map at all
	bal, err := runWorker(t, db, params, WalletMoveRequest{Currency: "XTR", Amount: 50, IdempotencyKey: "settle:c1", Operation: "stake-refund"}, false, nil)
	if err != nil {
		t.Fatalf("credit: %v", err)
	}
	if bal != 50 || params.User.Data.Wallet["XTR"].Balance != 50 {
		t.Fatalf("balance = %d, want 50", bal)
	}
}

func TestWalletMove_DoesNotTouchCashIn(t *testing.T) {
	// The withdrawal ceiling (CashIn) must reflect only real top-ups — never
	// internal spend/credit. Seed a wallet with CashIn and confirm Spend/Credit
	// leave it untouched.
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	item := params.User.Data.Wallet["EUR"]
	item.CashIn = 1000
	params.User.Data.Wallet["EUR"] = item

	if _, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1"}, true, nil); err != nil {
		t.Fatalf("debit: %v", err)
	}
	if _, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 900, IdempotencyKey: "settle:c1"}, false, nil); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if got := params.User.Data.Wallet["EUR"].CashIn; got != 1000 {
		t.Fatalf("CashIn changed by internal move: got %d, want 1000", got)
	}
}

func TestWalletMove_InsufficientFunds(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 100)
	_, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1"}, true, nil)
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("want ErrInsufficientFunds, got %v", err)
	}
	if params.User.Data.Wallet["EUR"].Balance != 100 {
		t.Fatal("balance must be unchanged on insufficient funds")
	}
}

func TestWalletMove_IdempotentReplay(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	req := WalletMoveRequest{Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1", Operation: "stake-hold"}
	if _, err := runWorker(t, db, params, req, true, nil); err != nil {
		t.Fatalf("first debit: %v", err)
	}
	// Replay the SAME idempotency key: must no-op with ErrAlreadyProcessed and
	// must NOT move money a second time.
	_, err := runWorker(t, db, params, req, true, nil)
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}
	if params.User.Data.Wallet["EUR"].Balance != 700 {
		t.Fatalf("balance = %d after replay, want 700 (no double move)", params.User.Data.Wallet["EUR"].Balance)
	}
}

func TestWalletMove_ExistsError(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	boom := errors.New("exists boom")
	_, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, true,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failExists: boom}
		})
	if !errors.Is(err, boom) {
		t.Fatalf("want exists boom, got %v", err)
	}
}

func TestWalletMove_TransactionInsertError(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	_, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, true,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		})
	if err == nil || !contains(err.Error(), "insert wallet transaction") {
		t.Fatalf("want txn insert error, got %v", err)
	}
}

func TestWalletMove_IdempotencyInsertError(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	_, err := runWorker(t, db, params, WalletMoveRequest{Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, true,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		})
	if err == nil || !contains(err.Error(), "record wallet idempotency key") {
		t.Fatalf("want idempotency insert error, got %v", err)
	}
}

// --- public API (SpendFromUserWallet / CreditUserWallet / applyWalletMove) ---

func TestPublicAPI_SpendAndCredit(t *testing.T) {
	db := dalgo2memory.NewDB()
	params := seedParams("u1", "EUR", 1000)
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	bal, err := SpendFromUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 400, IdempotencyKey: "hold:c1", Operation: "stake-hold"})
	if err != nil || bal != 600 {
		t.Fatalf("spend: bal=%d err=%v", bal, err)
	}
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{Currency: "EUR", Amount: 150, IdempotencyKey: "settle:c1", Operation: "stake-refund"})
	if err != nil || bal != 750 {
		t.Fatalf("credit: bal=%d err=%v", bal, err)
	}
}

func TestPublicAPI_ValidateError(t *testing.T) {
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := SpendFromUserWallet(fctx, WalletMoveRequest{Amount: 10, IdempotencyKey: "k"}); err == nil {
		t.Fatal("want validation error for missing currency")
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

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
