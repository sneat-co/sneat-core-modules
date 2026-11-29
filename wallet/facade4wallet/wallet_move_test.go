package facade4wallet

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// faultyTx wraps a real transaction and injects failures on Exists / the Nth
// Insert, to exercise the defensive I/O error branches with real error handling.
type faultyTx struct {
	dal.ReadwriteTransaction
	failExists       error
	failGet          error // fails every Get (the idempotency marker read)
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

func (t *faultyTx) Get(ctx context.Context, r dalrecord.Record) error {
	if t.failGet != nil {
		return t.failGet
	}
	return t.ReadwriteTransaction.Get(ctx, r)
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
		if !strings.Contains(currency, ":") {
			switch currency {
			case dbo4wallet.GameCoinCurrency:
				currency = "games:" + currency
			case dbo4wallet.TestXTRCurrency:
				currency = "testbed:" + currency
			default:
				currency = "sneat:" + currency
			}
		}
		user.Data.Wallet = map[string]dbo4wallet.WalletItem{currency: {Balance: balance}}
	}
	return &dal4userus.UserWorkerParams{User: user, Started: time.Now()}
}

// runWorker executes walletMoveTxWorker inside one memory transaction, optionally
// wrapping the tx (fault injection). Returns the worker result.
func runWorker(t *testing.T, db dal.DB, params *dal4userus.UserWorkerParams, req WalletMoveRequest, kind moveKind, wrap func(dal.ReadwriteTransaction) dal.ReadwriteTransaction) (bal int, err error) {
	t.Helper()
	_ = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fctx := facade.NewContextWithUserID(ctx, params.User.ID)
		if wrap != nil {
			tx = wrap(tx)
		}
		if req.Product == "" {
			req.Product = "sneat" // the helper's default; the facade refuses an empty product
		}
		walletKey, _ := dbo4wallet.WalletKey(req.Product, req.Currency)
		bal, err = walletMoveTxWorker(fctx, tx, params, req, walletKey, kind)
		return err
	})
	return bal, err
}

func TestWalletMoveRequest_validate(t *testing.T) {
	base := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "k1", Operation: "stake-hold"}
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
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	bal, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1", Operation: "stake-hold"}, moveSpend, nil)
	if err != nil {
		t.Fatalf("debit: %v", err)
	}
	if bal != 700 || params.User.Data.Wallet["sneat:EUR"].Balance != 700 {
		t.Fatalf("balance = %d / %d, want 700", bal, params.User.Data.Wallet["sneat:EUR"].Balance)
	}
}

func TestWalletMove_CreditSuccess_NilWalletMap(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0) // no wallet map at all
	bal, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "XTR", Amount: 50, IdempotencyKey: "settle:c1", Operation: "stake-refund"}, moveCredit, nil)
	if err != nil {
		t.Fatalf("credit: %v", err)
	}
	if bal != 50 || params.User.Data.Wallet["sneat:XTR"].Balance != 50 {
		t.Fatalf("balance = %d, want 50", bal)
	}
}

func TestWalletMove_DoesNotTouchCashIn(t *testing.T) {
	// The withdrawal ceiling (CashIn) must reflect only real top-ups — never
	// internal spend/credit. Seed a wallet with CashIn and confirm Spend/Credit
	// leave it untouched.
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 1000
	params.User.Data.Wallet["sneat:EUR"] = item

	if _, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1"}, moveSpend, nil); err != nil {
		t.Fatalf("debit: %v", err)
	}
	if _, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 900, IdempotencyKey: "settle:c1"}, moveCredit, nil); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"].CashIn; got != 1000 {
		t.Fatalf("CashIn changed by internal move: got %d, want 1000", got)
	}
}

func TestWalletMove_InsufficientFunds(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 100)
	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1"}, moveSpend, nil)
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("want ErrInsufficientFunds, got %v", err)
	}
	if params.User.Data.Wallet["sneat:EUR"].Balance != 100 {
		t.Fatal("balance must be unchanged on insufficient funds")
	}
}

func TestWalletMove_Withdraw_Success(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 1000 // paid in €10 → fully withdrawable
	params.User.Data.Wallet["sneat:EUR"] = item

	bal, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "wd:1", Operation: "withdrawal"}, moveWithdraw, nil)
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	got := params.User.Data.Wallet["sneat:EUR"]
	if bal != 700 || got.Balance != 700 || got.CashOut != 300 || got.CashIn != 1000 {
		t.Fatalf("after withdraw: balance=%d cashOut=%d cashIn=%d, want 700/300/1000", got.Balance, got.CashOut, got.CashIn)
	}
	if got.WithdrawableCents() != 700 {
		t.Fatalf("withdrawable = %d, want 700", got.WithdrawableCents())
	}
}

func TestWalletMove_Withdraw_InsufficientBalance(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 100)
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 1000 // plenty paid in, but only €1 spendable
	params.User.Data.Wallet["sneat:EUR"] = item

	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "wd:1"}, moveWithdraw, nil)
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("want ErrInsufficientFunds, got %v", err)
	}
}

func TestWalletMove_Withdraw_ExceedsPaidIn(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000) // €10 spendable (e.g. incl. winnings)
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 500 // but only €5 was ever paid in
	params.User.Data.Wallet["sneat:EUR"] = item

	// Balance allows 600, but paid-in caps it at 500 → invariant fires.
	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 600, IdempotencyKey: "wd:1"}, moveWithdraw, nil)
	if !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("want ErrWithdrawalExceedsPaidIn, got %v", err)
	}
	if params.User.Data.Wallet["sneat:EUR"].CashOut != 0 {
		t.Fatal("cashOut must be unchanged when the invariant blocks the withdrawal")
	}
}

func TestWalletMove_Withdraw_IdempotentReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 1000
	params.User.Data.Wallet["sneat:EUR"] = item
	req := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "wd:1", Operation: "withdrawal"}
	if _, err := runWorker(t, db, params, req, moveWithdraw, nil); err != nil {
		t.Fatalf("first withdraw: %v", err)
	}
	if _, err := runWorker(t, db, params, req, moveWithdraw, nil); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"]; got.CashOut != 300 || got.Balance != 700 {
		t.Fatalf("replay moved money twice: cashOut=%d balance=%d", got.CashOut, got.Balance)
	}
}

func TestWalletMove_IdempotentReplay(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	req := WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "hold:c1", Operation: "stake-hold"}
	if _, err := runWorker(t, db, params, req, moveSpend, nil); err != nil {
		t.Fatalf("first debit: %v", err)
	}
	// Replay the SAME idempotency key: must no-op with ErrAlreadyProcessed and
	// must NOT move money a second time.
	_, err := runWorker(t, db, params, req, moveSpend, nil)
	if !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: want ErrAlreadyProcessed, got %v", err)
	}
	if params.User.Data.Wallet["sneat:EUR"].Balance != 700 {
		t.Fatalf("balance = %d after replay, want 700 (no double move)", params.User.Data.Wallet["sneat:EUR"].Balance)
	}
}

func TestWalletMove_ConcurrentCreditWithSameIdempotencyKeyCommitsOnce(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	req := WalletMoveRequest{
		Product:        "games",
		Currency:       dbo4wallet.GameCoinCurrency,
		Amount:         100,
		IdempotencyKey: "coin:daily:u1:2026-07-24",
		Operation:      "coin_daily_grant",
	}
	const callers = 32

	start := make(chan struct{})
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			_, err := runWorker(t, db, seedParams("u1", dbo4wallet.GameCoinCurrency, 0), req, moveCredit, nil)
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

func TestWalletMove_ExistsError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	boom := errors.New("exists boom")
	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, moveSpend,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failGet: boom}
		})
	if !errors.Is(err, boom) {
		t.Fatalf("want exists boom, got %v", err)
	}
}

func TestWalletMove_TransactionInsertError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, moveSpend,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		})
	if err == nil || !contains(err.Error(), "insert wallet transaction") {
		t.Fatalf("want txn insert error, got %v", err)
	}
}

func TestWalletMove_IdempotencyInsertError(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	_, err := runWorker(t, db, params, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 10, IdempotencyKey: "k"}, moveSpend,
		func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		})
	if err == nil || !contains(err.Error(), "record wallet idempotency key") {
		t.Fatalf("want idempotency insert error, got %v", err)
	}
}

// --- public API (SpendFromUserWallet / CreditUserWallet / applyWalletMove) ---

func TestPublicAPI_SpendAndCredit(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000)
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	bal, err := SpendFromUserWallet(fctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 400, IdempotencyKey: "hold:c1", Operation: "stake-hold"})
	if err != nil || bal != 600 {
		t.Fatalf("spend: bal=%d err=%v", bal, err)
	}
	bal, err = CreditUserWallet(fctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 150, IdempotencyKey: "settle:c1", Operation: "stake-refund"})
	if err != nil || bal != 750 {
		t.Fatalf("credit: bal=%d err=%v", bal, err)
	}
}

func TestTestXTR_InternalStakeAndRefundMoveExactlyOnce(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")

	credit := WalletMoveRequest{Product: "testbed", Currency: dbo4wallet.TestXTRCurrency, Amount: 100, IdempotencyKey: "test-stake-credit:c1", Operation: "test_stake_credit"}
	if balance, err := CreditUserWallet(fctx, credit); err != nil || balance != 100 {
		t.Fatalf("test credit: balance=%d err=%v", balance, err)
	}
	if _, err := CreditUserWallet(fctx, credit); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("test credit replay: err=%v, want ErrAlreadyProcessed", err)
	}

	hold := WalletMoveRequest{Product: "testbed", Currency: dbo4wallet.TestXTRCurrency, Amount: 40, IdempotencyKey: "stake-hold:c1", Operation: "stake-hold"}
	if balance, err := SpendFromUserWallet(fctx, hold); err != nil || balance != 60 {
		t.Fatalf("stake hold: balance=%d err=%v", balance, err)
	}
	if _, err := SpendFromUserWallet(fctx, hold); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("stake hold replay: err=%v, want ErrAlreadyProcessed", err)
	}

	refund := WalletMoveRequest{Product: "testbed", Currency: dbo4wallet.TestXTRCurrency, Amount: 40, IdempotencyKey: "stake-refund:c1", Operation: "stake-refund"}
	if balance, err := CreditUserWallet(fctx, refund); err != nil || balance != 100 {
		t.Fatalf("stake refund: balance=%d err=%v", balance, err)
	}
	if _, err := CreditUserWallet(fctx, refund); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("stake refund replay: err=%v, want ErrAlreadyProcessed", err)
	}

	item := params.User.Data.Wallet["testbed:TEST_XTR"]
	if item.Balance != 100 || item.CashIn != 0 || item.CashOut != 0 {
		t.Fatalf("TEST_XTR item = %+v, want balance=100 and no cash movement", item)
	}
}

func TestPublicAPI_Withdraw(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 1000) // €10 spendable...
	item := params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = 600 // ...but only €6 was ever paid in (the rest is winnings)
	params.User.Data.Wallet["sneat:EUR"] = item
	orig := dal4userus.RunUserWorker
	defer func() { dal4userus.RunUserWorker = orig }()
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, mustExist bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return worker(facade.NewContextWithUser(c, ctx.User()), tx, params)
		})
	}
	fctx := facade.NewContextWithUserID(context.Background(), "u1")
	bal, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 400, IdempotencyKey: "wd:1", Operation: "withdrawal"})
	if err != nil || bal != 600 {
		t.Fatalf("withdraw: bal=%d err=%v", bal, err)
	}
	if got := params.User.Data.Wallet["sneat:EUR"]; got.CashOut != 400 {
		t.Fatalf("cashOut = %d, want 400", got.CashOut)
	}
	// Balance still has €6 (incl. winnings), but only €2 of paid-in cash remains
	// withdrawable — a €3 withdrawal must fail closed on the invariant, not balance.
	if _, err := WithdrawFromUserWallet(fctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 300, IdempotencyKey: "wd:2"}); !errors.Is(err, ErrWithdrawalExceedsPaidIn) {
		t.Fatalf("want ErrWithdrawalExceedsPaidIn, got %v", err)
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
