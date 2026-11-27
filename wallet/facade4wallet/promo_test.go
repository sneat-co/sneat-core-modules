package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// networkAttempts counts HTTP requests and DNS lookups made by this package's
// tests. Wallet moves run on the in-memory DB only; TestMain fails on any attempt.
var networkAttempts atomic.Int32

var errNetworkGuard = errors.New("network access is not allowed in facade4wallet tests")

type guardTransport struct{}

func (guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	networkAttempts.Add(1)
	return nil, fmt.Errorf("%w: %s", errNetworkGuard, r.URL.Host)
}

func TestMain(m *testing.M) {
	http.DefaultTransport = guardTransport{}
	http.DefaultClient = &http.Client{Transport: guardTransport{}}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		networkAttempts.Add(1)
		return nil, errNetworkGuard
	}}
	code := m.Run()
	if n := networkAttempts.Load(); n > 0 {
		fmt.Fprintf(os.Stderr, "network guard: %d network attempt(s) during tests\n", n)
		code = 1
	}
	os.Exit(code)
}

func TestNetworkGuardIsActive(t *testing.T) {
	before := networkAttempts.Load()
	if _, err := http.Get("http://example.invalid/"); !errors.Is(err, errNetworkGuard) {
		t.Fatalf("the guard did not stop an HTTP request: %v", err)
	}
	networkAttempts.Store(before)
}

// promoWorld runs the public promo API against one in-memory DB and one user,
// validating the user record after every move as RunUserWorkerTx does.
type promoWorld struct {
	t      *testing.T
	db     dal.DB
	params *dal4userus.UserWorkerParams
	ctx    facade.ContextWithUser
	wrap   func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
}

func newPromoWorld(t *testing.T, balance int) *promoWorld {
	w := &promoWorld{t: t, db: sneatcoretesting.NewMemoryDB(), params: seedParams("u1", "EUR", balance)}
	w.params.Started = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	item := w.params.User.Data.Wallet["EUR"]
	item.CashIn = balance // the paid balance came from real top-ups
	w.params.User.Data.Wallet["EUR"] = item
	orig := dal4userus.RunUserWorker
	t.Cleanup(func() { dal4userus.RunUserWorker = orig })
	dal4userus.RunUserWorker = func(ctx facade.ContextWithUser, _ bool, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error) error {
		return w.db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			if w.wrap != nil {
				tx = w.wrap(tx)
			}
			if err := worker(facade.NewContextWithUser(c, ctx.User()), tx, w.params); err != nil {
				return err
			}
			return w.params.User.Data.WithWallet.Validate() // the wallet part of the user record
		})
	}
	w.ctx = facade.NewContextWithUserID(context.Background(), "u1")
	return w
}

func (w *promoWorld) item() dbo4wallet.WalletItem { return w.params.User.Data.Wallet["EUR"] }

func (w *promoWorld) grant(key string, amount int, expiresAt *time.Time) {
	w.t.Helper()
	if _, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Currency: "EUR", Amount: amount, IdempotencyKey: key, ExpiresAt: expiresAt,
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: key},
	}); err != nil {
		w.t.Fatalf("grant %s: %v", key, err)
	}
}

func (w *promoWorld) purchaseRecord(key string) *dbo4wallet.WalletPurchaseDbo {
	w.t.Helper()
	p := new(dbo4wallet.WalletPurchaseDbo)
	if err := w.db.Get(context.Background(), dalrecord.NewRecordWithData(newWalletIdempotencyKey("u1", key), p)); err != nil {
		w.t.Fatalf("read purchase %s: %v", key, err)
	}
	return p
}

func (w *promoWorld) transaction(id string) *dbo4wallet.WalletTransactionDbo {
	w.t.Helper()
	entry := dal4wallet.NewTransactionEntry("u1", id, new(dbo4wallet.WalletTransactionDbo))
	if err := w.db.Get(context.Background(), entry.Record); err != nil {
		w.t.Fatalf("read transaction %s: %v", id, err)
	}
	return entry.Data
}

func later(d time.Duration) *time.Time {
	v := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC).Add(d)
	return &v
}

// The owner's example: a EUR 29 show, a EUR 19 promo and EUR 5 paid gives
// promo 19, balance 5, card 5.
func TestPayFromWallet_OwnerExample_PromoThenBalanceThenCard(t *testing.T) {
	w := newPromoWorld(t, 500)
	w.grant("invitus:gift:inv1", 1900, nil)
	show := WalletPurchaseRequest{Currency: "EUR", Price: 2900, IdempotencyKey: "askstage:show:s1:fee:pro", Operation: "askstage-show-fee"}

	res, err := PayFromWallet(w.ctx, show)
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err=%v, want ErrInsufficientFunds", err)
	}
	if res.Promo != 1900 || res.Paid != 500 || res.Card != 500 {
		t.Fatalf("split = %+v, want promo 1900, paid 500, card 500", res.PurchaseSplit)
	}
	if got := w.item(); got.Balance != 500 || got.PromoAmount != 1900 {
		t.Fatalf("a short purchase must change nothing: %+v", got)
	}

	item := w.item() // the card tops up the missing 5 (TopupUserWallet in production)
	item.Balance, item.CashIn = 1000, 1000
	w.params.User.Data.Wallet["EUR"] = item

	if res, err = PayFromWallet(w.ctx, show); err != nil {
		t.Fatal(err)
	}
	if res.Promo != 1900 || res.Paid != 1000 || res.Card != 0 || res.Balance != 0 || res.PromoAmount != 0 {
		t.Fatalf("result = %+v", res)
	}
	got := w.item()
	if got.Promos[0].Redeemed != 1900 || got.Promos[0].Remaining != 0 || got.CashIn != 1000 || got.CashOut != 0 {
		t.Fatalf("wallet = %+v", got)
	}
	p := w.purchaseRecord(show.IdempotencyKey)
	if p.PaidAmount != 1000 || p.PromoAmount != 1900 || len(p.PromoUses) != 1 || p.PromoUses[0] != (dbo4wallet.PromoUse{CreditID: "invitus:gift:inv1", Amount: 1900}) {
		t.Fatalf("purchase record = %+v", p)
	}
	txn := w.transaction(p.TransactionID)
	if txn.Amount != -1000 || txn.PromoAmount != -1900 || txn.Balance != 0 {
		t.Fatalf("the transaction must record the paid and promo parts apart: %+v", txn)
	}
	if _, err = PayFromWallet(w.ctx, show); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay: err=%v", err)
	}
}

// A promo spend never changes the paid balance, the withdrawal figures or the
// paid Amount that VAT reads.
func TestPayFromWallet_PromoOnlyNeverTouchesPaidFigures(t *testing.T) {
	w := newPromoWorld(t, 700)
	w.grant("g1", 3000, nil)
	before := w.item()
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Currency: "EUR", Price: 1200, IdempotencyKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	after := w.item()
	if res.Paid != 0 || after.Balance != before.Balance || after.CashIn != before.CashIn || after.CashOut != before.CashOut ||
		after.WithdrawableCents() != before.WithdrawableCents() {
		t.Fatalf("paid figures moved: before %+v after %+v", before, after)
	}
	if after.PromoAmount != 1800 || after.Promos[0].Redeemed != 1200 {
		t.Fatalf("promo figures = %+v", after)
	}
	txn := w.transaction(w.purchaseRecord("p1").TransactionID)
	if txn.Amount != 0 || txn.Balance != 700 || txn.PromoAmount != -1200 {
		t.Fatalf("VAT reads Amount, which must be 0 for a promo-only spend: %+v", txn)
	}
}

func TestPromoCredits_NeverWithdrawable(t *testing.T) {
	w := newPromoWorld(t, 0)
	rec := &recordingTx{}
	w.wrap = func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction { rec.ReadwriteTransaction = tx; return rec }
	w.grant("g1", 1900, nil)
	w.wrap = nil
	if _, err := WithdrawFromUserWallet(w.ctx, WalletMoveRequest{Currency: "EUR", Amount: 100, IdempotencyKey: "wd1"}); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err=%v, want ErrInsufficientFunds", err)
	}
	if got := w.item(); got.PromoAmount != 1900 || got.CashOut != 0 {
		t.Fatalf("wallet = %+v", got)
	}
	grantTxn := rec.txns[0]
	if grantTxn.Operation != PromoGrantOperation || grantTxn.Amount != 0 || grantTxn.PromoAmount != 1900 {
		t.Fatalf("a grant is a promo-only credit, never a refundable top-up: %+v", grantTxn)
	}
}

// recordingTx keeps every inserted wallet transaction.
type recordingTx struct {
	dal.ReadwriteTransaction
	txns []*dbo4wallet.WalletTransactionDbo
}

func (t *recordingTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	if txn, ok := r.Data().(*dbo4wallet.WalletTransactionDbo); ok {
		t.txns = append(t.txns, txn)
	}
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func TestPayFromWallet_SoonestExpiryFirstSkippingExpired(t *testing.T) {
	w := newPromoWorld(t, 0)
	w.grant("never", 1000, nil)
	w.grant("late", 300, later(72*time.Hour))
	w.grant("soon", 200, later(time.Hour))
	w.grant("gone", 500, later(time.Minute))
	w.params.Started = w.params.Started.Add(2 * time.Minute) // "gone" has expired
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Currency: "EUR", Price: 900, IdempotencyKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []dbo4wallet.PromoUse{{CreditID: "soon", Amount: 200}, {CreditID: "late", Amount: 300}, {CreditID: "never", Amount: 400}}
	if fmt.Sprint(res.PromoUses) != fmt.Sprint(want) {
		t.Fatalf("uses = %v, want %v", res.PromoUses, want)
	}
	if got := w.item(); got.PromoAmount != 1100 || got.Promos[3].Remaining != 500 {
		t.Fatalf("the expired credit must be untouched: %+v", got)
	}
}

func TestPayFromWallet_BalanceOnly(t *testing.T) {
	w := newPromoWorld(t, 1000)
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Currency: "EUR", Price: 400, IdempotencyKey: "p1"})
	if err != nil || res.Paid != 400 || res.Promo != 0 || res.Balance != 600 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestCancelWalletPurchase_RestoresSameCreditsAndBalance(t *testing.T) {
	w := newPromoWorld(t, 1000)
	w.grant("soon", 300, later(time.Hour))
	w.grant("never", 500, nil)
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Currency: "EUR", Price: 1200, IdempotencyKey: "p1"}); err != nil {
		t.Fatal(err)
	}
	w.params.Started = w.params.Started.Add(2 * time.Hour) // "soon" expires before the cancel
	res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	got := w.item()
	if res.Promo != 800 || res.Paid != 400 || got.Balance != 1000 || got.PromoAmount != 800 || got.CashOut != 0 {
		t.Fatalf("res=%+v wallet=%+v", res, got)
	}
	if got.Promos[0].Remaining != 300 || got.Promos[0].Redeemed != 0 || !got.Promos[0].ExpiresAt.Equal(*later(time.Hour)) {
		t.Fatalf("the promo part must go back onto the same credit with its original expiry: %+v", got.Promos[0])
	}
	if _, err = CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"}); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("second cancel: err=%v", err)
	}
}

func TestCancelWalletPurchase_Refusals(t *testing.T) {
	w := newPromoWorld(t, 1000)
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{}); err == nil {
		t.Fatal("empty key")
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "nope"}); !errors.Is(err, ErrPurchaseNotFound) {
		t.Fatalf("unknown: err=%v", err)
	}
	w.grant("g1", 100, nil)
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "g1"}); !errors.Is(err, ErrPurchaseNotFound) {
		t.Fatalf("a grant key is not a purchase: err=%v", err)
	}
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Currency: "EUR", Price: 100, IdempotencyKey: "p1"}); err != nil {
		t.Fatal(err)
	}
	item := w.item()
	item.Promos[0].ID = "renamed" // a damaged record: the used credit is gone
	w.params.User.Data.Wallet["EUR"] = item
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"}); !errors.Is(err, ErrPromoCreditMissing) {
		t.Fatalf("missing credit: err=%v", err)
	}
}

func TestGrantPromoCredit_Refusals(t *testing.T) {
	w := newPromoWorld(t, 0)
	ok := GrantPromoCreditRequest{Currency: "EUR", Amount: 100, IdempotencyKey: "g1", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}}
	for name, mutate := range map[string]func(*GrantPromoCreditRequest){
		"zero-amount":   func(r *GrantPromoCreditRequest) { r.Amount = 0 },
		"no-key":        func(r *GrantPromoCreditRequest) { r.IdempotencyKey = "" },
		"no-source":     func(r *GrantPromoCreditRequest) { r.Source = dbo4wallet.PromoSource{} },
		"game-currency": func(r *GrantPromoCreditRequest) { r.Currency = dbo4wallet.GameCoinCurrency },
		"past-expiry":   func(r *GrantPromoCreditRequest) { r.ExpiresAt = later(-time.Hour) },
	} {
		r := ok
		mutate(&r)
		if _, err := GrantPromoCredit(w.ctx, r); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if n, err := GrantPromoCredit(w.ctx, ok); err != nil || n != 100 {
		t.Fatalf("grant: n=%d err=%v", n, err)
	}
	if _, err := GrantPromoCredit(w.ctx, ok); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay must grant once per key per person: err=%v", err)
	}
	for i := 1; i < dbo4wallet.MaxPromoCreditsPerCurrency; i++ {
		w.grant("fill"+strconv.Itoa(i), 1, nil)
	}
	r := ok
	r.IdempotencyKey = "one-too-many"
	if _, err := GrantPromoCredit(w.ctx, r); !errors.Is(err, ErrPromoCreditsFull) {
		t.Fatalf("err=%v, want ErrPromoCreditsFull", err)
	}
}

func TestPayFromWallet_RequestValidation(t *testing.T) {
	w := newPromoWorld(t, 100)
	for name, r := range map[string]WalletPurchaseRequest{
		"no-currency": {Price: 1, IdempotencyKey: "k"},
		"zero-price":  {Currency: "EUR", IdempotencyKey: "k"},
		"no-key":      {Currency: "EUR", Price: 1},
	} {
		if _, err := PayFromWallet(w.ctx, r); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// getFailTx fails every Get.
type getFailTx struct{ dal.ReadwriteTransaction }

func (getFailTx) Get(context.Context, dalrecord.Record) error {
	return errors.New("injected get failure")
}

func TestPromoMoves_StorageErrors(t *testing.T) {
	grantReq := GrantPromoCreditRequest{Currency: "EUR", Amount: 100, IdempotencyKey: "g1", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}}
	payReq := WalletPurchaseRequest{Currency: "EUR", Price: 100, IdempotencyKey: "p1"}
	cancelReq := CancelWalletPurchaseRequest{PurchaseKey: "p1"}
	pay := func(w *promoWorld) error { _, err := PayFromWallet(w.ctx, payReq); return err }
	grant := func(w *promoWorld) error { _, err := GrantPromoCredit(w.ctx, grantReq); return err }
	cancel := func(w *promoWorld) error { _, err := CancelWalletPurchase(w.ctx, cancelReq); return err }
	paid := func(w *promoWorld) { w.grant("seed", 100, nil); _ = pay(w) }
	for _, tc := range []struct {
		name  string
		setup func(*promoWorld)
		run   func(*promoWorld) error
		wrap  func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
	}{
		{"grant-exists", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("x")}
		}},
		{"grant-txn-insert", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"grant-idem-insert", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		}},
		{"pay-exists", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("x")}
		}},
		{"pay-txn-insert", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"pay-record-insert", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		}},
		{"cancel-exists", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failExists: errors.New("x")}
		}},
		{"cancel-get", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return getFailTx{tx}
		}},
		{"cancel-txn-insert", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"cancel-idem-insert", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		}},
	} {
		w := newPromoWorld(t, 100)
		if tc.setup != nil {
			tc.setup(w)
		}
		w.wrap = tc.wrap
		if err := tc.run(w); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
}

func TestSplitPurchase_DiscountsToZeroAtMost(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	c := func(id string, n int) dbo4wallet.PromoCredit {
		return dbo4wallet.PromoCredit{ID: id, Amount: n, Remaining: n, GrantedAt: now}
	}
	item := dbo4wallet.WalletItem{Balance: 900, PromoAmount: 3000, Promos: []dbo4wallet.PromoCredit{c("a", 1000), c("b", 2000)}}
	split := SplitPurchase(item, 600, now)
	if split.Promo != 600 || split.Paid != 0 || split.Card != 0 || len(split.PromoUses) != 1 {
		t.Fatalf("promo must stop at the price: %+v", split)
	}
}

func TestGrantPromoCredit_UserWithoutWallet(t *testing.T) {
	w := newPromoWorld(t, 0)
	w.params.User.Data.Wallet = nil
	w.grant("g1", 100, nil)
	if got := w.item(); got.PromoAmount != 100 || got.Balance != 0 {
		t.Fatalf("wallet = %+v", got)
	}
}
