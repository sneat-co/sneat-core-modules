package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/logus"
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

// registerTestProducts registers the product wallets used by this package's
// tests: top-ups are allowed for committedme and qnastage; askstage has top-ups
// disabled.
func registerTestProducts() {
	if err := dbo4wallet.RegisterCoreScopes(); err != nil {
		panic(err)
	}
	for _, spec := range []dbo4wallet.ScopeSpec{
		{Product: "committedme", Currencies: []string{"EUR", "USD", "XTR"}, TopUpAllowed: true},
		{Product: "qnastage", Currencies: []string{"EUR"}, TopUpAllowed: true},
		{Product: "askstage", Currencies: []string{"EUR", "XTR"}},
		{Product: "testbed", Currencies: []string{"TEST_XTR"}},
	} {
		if err := dbo4wallet.RegisterScope(spec); err != nil {
			panic(err)
		}
	}
}

func TestMain(m *testing.M) {
	registerTestProducts()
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
	item := w.params.User.Data.Wallet["sneat:EUR"]
	item.CashIn = balance // the paid balance came from real top-ups
	w.params.User.Data.Wallet["sneat:EUR"] = item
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

func (w *promoWorld) item() dbo4wallet.WalletItem { return w.params.User.Data.Wallet["sneat:EUR"] }

func (w *promoWorld) grant(key string, amount int, expiresAt *time.Time) {
	w.t.Helper()
	if _, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:  "sneat",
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
	show := WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 2900, IdempotencyKey: "askstage:show:s1:fee:pro", Operation: "askstage-show-fee"}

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
	w.params.User.Data.Wallet["sneat:EUR"] = item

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
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 1200, IdempotencyKey: "p1"})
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
	if _, err := WithdrawFromUserWallet(w.ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "wd1"}); !errors.Is(err, ErrInsufficientFunds) {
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
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 900, IdempotencyKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []dbo4wallet.PromoUse{{CreditID: "soon", Amount: 200}, {CreditID: "late", Amount: 300}, {CreditID: "never", Amount: 400}}
	if fmt.Sprint(res.PromoUses) != fmt.Sprint(want) {
		t.Fatalf("uses = %v, want %v", res.PromoUses, want)
	}
	if got := w.item(); got.PromoAmount != 600 || len(got.Promos) != 3 {
		t.Fatalf("the expired credit must be pruned and PromoAmount lowered: %+v", got)
	}
}

func TestPayFromWallet_BalanceOnly(t *testing.T) {
	w := newPromoWorld(t, 1000)
	res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 400, IdempotencyKey: "p1"})
	if err != nil || res.Paid != 400 || res.Promo != 0 || res.Balance != 600 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestCancelWalletPurchase_RestoresSameCreditsAndBalance(t *testing.T) {
	w := newPromoWorld(t, 1000)
	w.grant("soon", 300, later(time.Hour))
	w.grant("never", 500, nil)
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 1200, IdempotencyKey: "p1"}); err != nil {
		t.Fatal(err)
	}
	w.params.Started = w.params.Started.Add(30 * time.Minute) // "soon" is still alive
	res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	got := w.item()
	if res.Promo != 800 || res.ForfeitedPromo != 0 || res.Paid != 400 || got.Balance != 1000 || got.PromoAmount != 800 || got.CashOut != 0 {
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
	for _, bad := range invalidDocumentIDs {
		if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: bad.id}); err == nil {
			t.Fatalf("bad purchaseKey %s (%q): expected error", bad.name, bad.id)
		}
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "nope"}); !errors.Is(err, ErrPurchaseNotFound) {
		t.Fatalf("unknown: err=%v", err)
	}
	w.grant("g1", 100, nil)
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "g1"}); !errors.Is(err, ErrPurchaseNotFound) {
		t.Fatalf("a grant key is not a purchase: err=%v", err)
	}
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 100, IdempotencyKey: "p1"}); err != nil {
		t.Fatal(err)
	}
	item := w.item()
	item.Promos[0].Redeemed = 0 // a damaged record: live credit claims less redeemed than purchase used
	item.Promos[0].Remaining = 100
	item.PromoAmount = 100
	w.params.User.Data.Wallet["sneat:EUR"] = item
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"}); !errors.Is(err, ErrPromoCreditInconsistent) || errors.Is(err, ErrPromoCreditMissing) {
		t.Fatalf("damaged live credit: err=%v, want ErrPromoCreditInconsistent", err)
	}
	if p := w.purchaseRecord("p1"); p.CancelledAt != nil {
		t.Fatalf("under-redeemed cancel must not mark purchase cancelled: %+v", p)
	}
}

func TestGrantPromoCredit_Refusals(t *testing.T) {
	w := newPromoWorld(t, 0)
	ok := GrantPromoCreditRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "g1", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}}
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
	for _, bad := range invalidDocumentIDs {
		r := ok
		r.IdempotencyKey = bad.id
		if _, err := GrantPromoCredit(w.ctx, r); err == nil {
			t.Errorf("bad idempotencyKey %s (%q): expected an error", bad.name, bad.id)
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

// noReadDB fails the test immediately if any transaction or read is attempted.
type noReadDB struct {
	dal.DB
	t *testing.T
}

func (d noReadDB) RunReadwriteTransaction(context.Context, dal.RWTxWorker, ...dal.TransactionOption) error {
	d.t.Helper()
	d.t.Fatal("unexpected RunReadwriteTransaction before request validation")
	return errors.New("unexpected RunReadwriteTransaction")
}

func (d noReadDB) RunReadonlyTransaction(context.Context, dal.ROTxWorker, ...dal.TransactionOption) error {
	d.t.Helper()
	d.t.Fatal("unexpected RunReadonlyTransaction before request validation")
	return errors.New("unexpected RunReadonlyTransaction")
}

func (d noReadDB) Get(context.Context, dalrecord.Record) error {
	d.t.Helper()
	d.t.Fatal("unexpected Get before request validation")
	return errors.New("unexpected Get")
}

func (d noReadDB) Exists(context.Context, *dalrecord.Key) (bool, error) {
	d.t.Helper()
	d.t.Fatal("unexpected Exists before request validation")
	return false, errors.New("unexpected Exists")
}

func TestGrantPromoCredit_KeyLengthLimit(t *testing.T) {
	tooLongKey := strings.Repeat("k", dbo4wallet.MaxPromoCreditIDLength+1)
	tooLongReq := GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       "EUR",
		Amount:         100,
		IdempotencyKey: tooLongKey,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	}

	// Public GrantPromoCredit must reject a 129-byte key BEFORE entering RunUserWorker
	// or performing any DB read (uses the real dal4userus.RunUserWorker).
	_, err := GrantPromoCredit(invoiceContext(noReadDB{t: t}, "u1"), tooLongReq)
	if err == nil || !contains(err.Error(), "idempotencyKey") || !contains(err.Error(), "128") {
		t.Fatalf("public GrantPromoCredit 129-byte key: err=%v, want error mentioning idempotencyKey and 128", err)
	}

	w := newPromoWorld(t, 0)
	maxKey := strings.Repeat("k", dbo4wallet.MaxPromoCreditIDLength)
	amt, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       "EUR",
		Amount:         100,
		IdempotencyKey: maxKey,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	})
	if err != nil || amt != 100 || len(w.item().Promos) != 1 || w.item().Promos[0].ID != maxKey {
		t.Fatalf("128-byte key: amt=%d err=%v promos=%+v", amt, err, w.item().Promos)
	}

	// GrantPromoCreditTx must also reject a 129-byte key before any transaction read.
	guard := &faultyTx{failExists: errors.New("unexpected DB read before key-length check")}
	_, err = GrantPromoCreditTx(w.ctx, guard, w.params, tooLongReq)
	if err == nil || !contains(err.Error(), "idempotencyKey") || !contains(err.Error(), "128") {
		t.Fatalf("GrantPromoCreditTx 129-byte key: err=%v, want error mentioning idempotencyKey and 128", err)
	}
	if guard.existsCalls != 0 {
		t.Fatalf("expected 0 Exists calls before key-length rejection, got %d", guard.existsCalls)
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
	for _, bad := range invalidDocumentIDs {
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 1, IdempotencyKey: bad.id}); err == nil {
			t.Errorf("bad idempotencyKey %s (%q): expected an error", bad.name, bad.id)
		}
	}
}

// getFailTx fails every Get, or the Nth Get when failOnCall > 0.
type getFailTx struct {
	dal.ReadwriteTransaction
	failOnCall int
	getCalls   int
}

func (t *getFailTx) Get(ctx context.Context, r dalrecord.Record) error {
	t.getCalls++
	if t.failOnCall == 0 || t.getCalls == t.failOnCall {
		return errors.New("injected get failure")
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}

func TestPromoMoves_StorageErrors(t *testing.T) {
	grantReq := GrantPromoCreditRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "g1", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"}}
	payReq := WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 100, IdempotencyKey: "p1"}
	cancelReq := CancelWalletPurchaseRequest{PurchaseKey: "p1"}
	pay := func(w *promoWorld) error { _, err := PayFromWallet(w.ctx, payReq); return err }
	grant := func(w *promoWorld) error { _, err := GrantPromoCredit(w.ctx, grantReq); return err }
	cancel := func(w *promoWorld) error { _, err := CancelWalletPurchase(w.ctx, cancelReq); return err }
	paid := func(w *promoWorld) { w.grant("seed", 100, nil); _ = pay(w) }
	paidWithMissingCredit := func(w *promoWorld) {
		paid(w)
		item := w.item()
		item.Promos = nil
		w.params.User.Data.Wallet["sneat:EUR"] = item
	}
	for _, tc := range []struct {
		name  string
		setup func(*promoWorld)
		run   func(*promoWorld) error
		wrap  func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
	}{
		{"grant-exists", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failGet: errors.New("x")}
		}},
		{"grant-txn-insert", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"grant-idem-insert", nil, grant, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		}},
		{"pay-get", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &getFailTx{ReadwriteTransaction: tx}
		}},
		{"pay-txn-insert", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"pay-record-insert", nil, pay, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 2}
		}},
		{"cancel-get", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &getFailTx{ReadwriteTransaction: tx}
		}},
		{"cancel-grant-get", paidWithMissingCredit, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &getFailTx{ReadwriteTransaction: tx, failOnCall: 2}
		}},
		{"cancel-txn-insert", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyTx{ReadwriteTransaction: tx, failInsertOnCall: 1}
		}},
		{"cancel-purchase-set", paid, cancel, func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return &faultyGetTx{ReadwriteTransaction: tx, failSet: errors.New("set boom")}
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

func TestCancelWalletPurchase_RefusesInvalidPurchaseReceipt(t *testing.T) {
	w := newPromoWorld(t, 500)
	// Store a corrupted document directly (bypassing WalletPurchaseDbo.Validate on write).
	bad := map[string]any{
		"createdAt":     w.params.Started,
		"kind":          dbo4wallet.WalletPurchaseKind,
		"currency":      "EUR",
		"amount":        100,
		"paidAmount":    1000, // inconsistent: PaidAmount > Amount
		"promoAmount":   0,
		"transactionID": "t-bad",
	}
	if err := w.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(newWalletIdempotencyKey("u1", "bad-p"), &bad))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "bad-p"}); err == nil {
		t.Fatal("inconsistent purchase receipt must be refused")
	}
	if got := w.item(); got.Balance != 500 || got.PromoAmount != 0 {
		t.Fatalf("refused cancel must not modify wallet: %+v", got)
	}
	if got := w.purchaseRecord("bad-p"); got.CancelledAt != nil {
		t.Fatalf("refused cancel must not mark purchase cancelled: %+v", got)
	}
}

func TestCancelWalletPurchase_NoKeyCollisionAcrossOperationKinds(t *testing.T) {
	w := newPromoWorld(t, 5000)

	// 1. Purchase "p" and purchase "p:cancel" do not block each other.
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 100, IdempotencyKey: "p"}); err != nil {
		t.Fatalf("pay p: %v", err)
	}
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 200, IdempotencyKey: "p:cancel"}); err != nil {
		t.Fatalf("pay p:cancel: %v", err)
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p"}); err != nil {
		t.Fatalf("cancel p blocked by p:cancel purchase: %v", err)
	}
	if pCancel := w.purchaseRecord("p:cancel"); pCancel.CancelledAt != nil {
		t.Fatalf("cancelling p must not touch p:cancel: %+v", pCancel)
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p:cancel"}); err != nil {
		t.Fatalf("cancel p:cancel: %v", err)
	}

	// 2. Grant "q:cancel" does not block cancelling purchase "q".
	w.grant("q:cancel", 300, nil)
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 150, IdempotencyKey: "q"}); err != nil {
		t.Fatalf("pay q: %v", err)
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "q"}); err != nil {
		t.Fatalf("cancel q blocked by grant q:cancel: %v", err)
	}

	// 3. Wallet move "m:cancel" does not block cancelling purchase "m".
	if _, err := SpendFromUserWallet(w.ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 50, IdempotencyKey: "m:cancel", Operation: "stake"}); err != nil {
		t.Fatalf("spend m:cancel: %v", err)
	}
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 250, IdempotencyKey: "m"}); err != nil {
		t.Fatalf("pay m: %v", err)
	}
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "m"}); err != nil {
		t.Fatalf("cancel m blocked by spend m:cancel: %v", err)
	}
}

func TestPayFromWallet_ReplayConflictAndCancelled(t *testing.T) {
	w := newPromoWorld(t, 1000)
	w.grant("g1", 200, nil)

	// Key already used by a grant returns ErrPurchaseConflict, not ErrAlreadyProcessed.
	if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 200, IdempotencyKey: "g1"}); !errors.Is(err, ErrPurchaseConflict) {
		t.Fatalf("pay reusing grant key: err=%v, want ErrPurchaseConflict", err)
	}

	req := WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 500, IdempotencyKey: "p1", Operation: "show-fee"}
	if _, err := PayFromWallet(w.ctx, req); err != nil {
		t.Fatalf("pay: %v", err)
	}
	// Exact replay -> ErrAlreadyProcessed.
	if _, err := PayFromWallet(w.ctx, req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("exact replay: err=%v, want ErrAlreadyProcessed", err)
	}
	// Same key, different price -> ErrPurchaseConflict.
	diffPrice := req
	diffPrice.Price = 600
	if _, err := PayFromWallet(w.ctx, diffPrice); !errors.Is(err, ErrPurchaseConflict) {
		t.Fatalf("mismatched price replay: err=%v, want ErrPurchaseConflict", err)
	}
	// Same key, different currency -> ErrPurchaseConflict.
	diffCurrency := req
	diffCurrency.Currency = "USD"
	if _, err := PayFromWallet(w.ctx, diffCurrency); !errors.Is(err, ErrPurchaseConflict) {
		t.Fatalf("mismatched currency replay: err=%v, want ErrPurchaseConflict", err)
	}

	// Pay -> Cancel -> Pay must return ErrPurchaseCancelled, never ErrAlreadyProcessed.
	if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := PayFromWallet(w.ctx, req); !errors.Is(err, ErrPurchaseCancelled) {
		t.Fatalf("pay after cancel: err=%v, want ErrPurchaseCancelled", err)
	}
	if got := w.item(); got.Balance != 1000 || got.PromoAmount != 200 {
		t.Fatalf("pay after cancel must not move money: %+v", got)
	}
}

func TestGrantPromoCredit_ReplayAfterExpiryAndTimestampCanonicalization(t *testing.T) {
	w := newPromoWorld(t, 0)
	cet := time.FixedZone("CET", 3600)
	w.params.Started = time.Date(2026, 11, 16, 13, 0, 0, 123456789, cet)
	exp := time.Date(2026, 11, 16, 14, 0, 0, 987654321, cet)
	req := GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       "EUR",
		Amount:         500,
		IdempotencyKey: "g-exp",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourcePromotion, ID: "promo1"},
	}
	if _, err := GrantPromoCredit(w.ctx, req); err != nil {
		t.Fatalf("grant: %v", err)
	}
	got := w.item().Promos[0]
	if got.GrantedAt.Location() != time.UTC || got.GrantedAt.Nanosecond() != 123456000 {
		t.Fatalf("GrantedAt not canonicalized: %v (%v)", got.GrantedAt, got.GrantedAt.Location())
	}
	if got.ExpiresAt == nil || got.ExpiresAt.Location() != time.UTC || got.ExpiresAt.Nanosecond() != 987654000 {
		t.Fatalf("ExpiresAt not canonicalized: %v", got.ExpiresAt)
	}

	// Retry of completed grant AFTER its expiry must return ErrAlreadyProcessed.
	w.params.Started = exp.Add(time.Hour)
	if _, err := GrantPromoCredit(w.ctx, req); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("replay after expiry: err=%v, want ErrAlreadyProcessed", err)
	}
}

func TestPromo_OverflowGuards(t *testing.T) {
	// 1. GrantPromoCredit PromoAmount += overflow.
	w := newPromoWorld(t, 0)
	w.grant("big", math.MaxInt-50, nil)
	if _, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:  "sneat",
		Currency: "EUR", Amount: 100, IdempotencyKey: "overflow-grant",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	}); err == nil || !contains(err.Error(), "promo amount") {
		t.Fatalf("grant overflow: err=%v", err)
	}
	if got := w.item(); got.PromoAmount != math.MaxInt-50 || len(got.Promos) != 1 {
		t.Fatalf("grant overflow mutated wallet: %+v", got)
	}

	// 2. CancelWalletPurchase Balance += PaidAmount overflow.
	w2 := newPromoWorld(t, 500)
	if _, err := PayFromWallet(w2.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 100, IdempotencyKey: "p-bal"}); err != nil {
		t.Fatal(err)
	}
	item := w2.item()
	item.Balance = math.MaxInt - 50
	w2.params.User.Data.Wallet["sneat:EUR"] = item
	if _, err := CancelWalletPurchase(w2.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-bal"}); err == nil || !contains(err.Error(), "balance") {
		t.Fatalf("cancel balance overflow: err=%v", err)
	}
	if w2.item().Balance != math.MaxInt-50 {
		t.Fatalf("cancel balance overflow mutated wallet: %+v", w2.item())
	}

	// 3. CancelWalletPurchase PromoAmount += PromoAmount overflow.
	w3 := newPromoWorld(t, 0)
	w3.grant("a", math.MaxInt, nil)
	if _, err := PayFromWallet(w3.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 100, IdempotencyKey: "p-promo"}); err != nil {
		t.Fatal(err)
	}
	w3.grant("b", 100, nil) // PromoAmount is now math.MaxInt again
	if _, err := CancelWalletPurchase(w3.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-promo"}); err == nil || !contains(err.Error(), "promo amount") {
		t.Fatalf("cancel promo overflow: err=%v", err)
	}
	if w3.item().PromoAmount != math.MaxInt {
		t.Fatalf("cancel promo overflow mutated wallet: %+v", w3.item())
	}
}

// TestPromo_RealPersistence exercises GrantPromoCredit, PayFromWallet and
// CancelWalletPurchase through the real dal4userus.RunUserWorker against the
// in-memory DB, reloading the committed user record after injected failures,
// successes and replays.
func TestPromo_RealPersistence(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "promo-real-u1"
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	// Seed paid balance via real TopupUserWallet.
	if _, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Product:  "sneat",
		Currency: dbo4wallet.EUR, Amount: 1000, PaymentProviderChargeID: "topup-promo-real", PaymentMode: PaymentModeTest,
	}); err != nil || bal != 1000 {
		t.Fatalf("seed topup: bal=%d err=%v", bal, err)
	}
	baseWallet := readCommittedWallet(t, db, userID, dbo4wallet.EUR)

	cet := time.FixedZone("CET", 3600)
	exp := time.Now().Add(24*time.Hour + 456*time.Nanosecond).In(cet)
	grantReq := GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-real-g1",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-real-1"},
	}

	// 1. GrantPromoCredit: injected failures commit nothing.
	for _, fault := range []string{"insert", "wallet", "commit"} {
		if _, err := GrantPromoCredit(invoiceContext(walletFaultDB{db, fault}, userID), grantReq); !errors.Is(err, errWalletFault) {
			t.Fatalf("grant fault %s: err=%v", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, baseWallet) {
			t.Fatalf("grant fault %s committed wallet: %+v", fault, got)
		}
	}
	// Success commits PromoAmount and canonicalized Promos[0] on the user record.
	if promoAmt, err := GrantPromoCredit(ctx, grantReq); err != nil || promoAmt != 500 {
		t.Fatalf("grant success: promoAmt=%d err=%v", promoAmt, err)
	}
	afterGrant := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	if afterGrant.Balance != 1000 || afterGrant.PromoAmount != 500 || len(afterGrant.Promos) != 1 ||
		afterGrant.Promos[0].Remaining != 500 || afterGrant.Promos[0].Redeemed != 0 ||
		afterGrant.Promos[0].ExpiresAt == nil || !afterGrant.Promos[0].ExpiresAt.Equal(dbo4wallet.CanonicalTime(exp)) {
		t.Fatalf("after grant: wallet=%+v", afterGrant)
	}
	// Replay returns ErrAlreadyProcessed and leaves user unchanged.
	if _, err := GrantPromoCredit(ctx, grantReq); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("grant replay: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterGrant) {
		t.Fatalf("after grant replay: wallet=%+v want=%+v", got, afterGrant)
	}

	// 2. PayFromWallet: injected failures commit nothing.
	payReq := WalletPurchaseRequest{Product: "sneat", Currency: dbo4wallet.EUR, Price: 800, IdempotencyKey: "promo-real-p1", Operation: "show-fee"}
	for _, fault := range []string{"insert", "wallet", "commit"} {
		if _, err := PayFromWallet(invoiceContext(walletFaultDB{db, fault}, userID), payReq); !errors.Is(err, errWalletFault) {
			t.Fatalf("pay fault %s: err=%v", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterGrant) {
			t.Fatalf("pay fault %s committed wallet: %+v", fault, got)
		}
	}
	// Success spends 500 promo + 300 paid balance.
	if res, err := PayFromWallet(ctx, payReq); err != nil || res.Promo != 500 || res.Paid != 300 || res.Balance != 700 || res.PromoAmount != 0 {
		t.Fatalf("pay success: res=%+v err=%v", res, err)
	}
	afterPay := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	if afterPay.Balance != 700 || afterPay.PromoAmount != 0 || afterPay.Promos[0].Redeemed != 500 || afterPay.Promos[0].Remaining != 0 {
		t.Fatalf("after pay: wallet=%+v", afterPay)
	}
	// Replay returns ErrAlreadyProcessed and leaves user unchanged.
	if _, err := PayFromWallet(ctx, payReq); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("pay replay: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterPay) {
		t.Fatalf("after pay replay: wallet=%+v want=%+v", got, afterPay)
	}

	// 3. CancelWalletPurchase: injected failures commit nothing.
	cancelReq := CancelWalletPurchaseRequest{PurchaseKey: payReq.IdempotencyKey}
	for _, fault := range []string{"insert", "set", "wallet", "commit"} {
		if _, err := CancelWalletPurchase(invoiceContext(walletFaultDB{db, fault}, userID), cancelReq); !errors.Is(err, errWalletFault) {
			t.Fatalf("cancel fault %s: err=%v", fault, err)
		}
		if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterPay) {
			t.Fatalf("cancel fault %s committed wallet: %+v", fault, got)
		}
	}
	// Success restores Balance and Promos[0] and stamps CancelledAt on the purchase record.
	if res, err := CancelWalletPurchase(ctx, cancelReq); err != nil || res.Promo != 500 || res.Paid != 300 || res.Balance != 1000 || res.PromoAmount != 500 {
		t.Fatalf("cancel success: res=%+v err=%v", res, err)
	}
	if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterGrant) {
		t.Fatalf("after cancel: wallet=%+v want=%+v", got, afterGrant)
	}
	// Replay cancel returns ErrAlreadyProcessed and leaves user unchanged.
	if _, err := CancelWalletPurchase(ctx, cancelReq); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatalf("cancel replay: err=%v, want ErrAlreadyProcessed", err)
	}
	if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterGrant) {
		t.Fatalf("after cancel replay: wallet=%+v want=%+v", got, afterGrant)
	}
	// Replay pay after cancel returns ErrPurchaseCancelled and leaves user unchanged.
	if _, err := PayFromWallet(ctx, payReq); !errors.Is(err, ErrPurchaseCancelled) {
		t.Fatalf("pay after cancel: err=%v, want ErrPurchaseCancelled", err)
	}
	if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, afterGrant) {
		t.Fatalf("after cancelled pay replay: wallet=%+v want=%+v", got, afterGrant)
	}
}

func promoIDs(credits []dbo4wallet.PromoCredit) []string {
	out := make([]string, len(credits))
	for i, c := range credits {
		out[i] = c.ID
	}
	return out
}

func TestPromoPruning_AllWritePathsAndRetentionRules(t *testing.T) {
	t.Run("GrantPromoCredit prunes expired and keeps live or no-expiry even when redeemed", func(t *testing.T) {
		w := newPromoWorld(t, 0)
		w.grant("live-redeemed", 150, later(3*time.Hour))
		w.grant("no-exp-redeemed", 250, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 400, IdempotencyKey: "p-drain"}); err != nil {
			t.Fatal(err)
		}
		w.grant("exp-unspent", 300, later(time.Hour))
		w.grant("exp-boundary", 200, later(2*time.Hour))
		w.grant("exp-redeemed", 50, later(30*time.Minute))
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 50, IdempotencyKey: "p-exp-50"}); err != nil {
			t.Fatal(err)
		}
		w.grant("live-unspent", 400, later(4*time.Hour))

		// Advance clock to exactly 2h: exp-redeemed (30m), exp-unspent (1h), and exp-boundary (2h == now) are all expired.
		// live-redeemed (3h, remaining=0), no-exp-redeemed (nil, remaining=0), and live-unspent (4h, remaining=400) must stay.
		w.params.Started = *later(2 * time.Hour)
		gotAmt, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
			Product:  "sneat",
			Currency: "EUR", Amount: 700, IdempotencyKey: "fresh",
			Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if gotAmt != 1100 { // live-unspent (400) + fresh (700)
			t.Fatalf("PromoAmount = %d, want 1100", gotAmt)
		}
		wantIDs := []string{"live-redeemed", "no-exp-redeemed", "live-unspent", "fresh"}
		if got := promoIDs(w.item().Promos); !reflect.DeepEqual(got, wantIDs) {
			t.Fatalf("Promos = %v, want %v", got, wantIDs)
		}
	})

	t.Run("PayFromWallet prunes expired credits even on balance-only pay", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("exp1", 300, later(time.Hour))
		w.grant("exp2", 200, later(2*time.Hour))
		w.params.Started = *later(2 * time.Hour) // both expired; all promos dropped
		res, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 400, IdempotencyKey: "p-bal-only"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 0 || res.Paid != 400 || res.Balance != 600 || res.PromoAmount != 0 {
			t.Fatalf("res = %+v", res)
		}
		if got := w.item(); got.PromoAmount != 0 || len(got.Promos) != 0 {
			t.Fatalf("all expired credits must be pruned: %+v", got)
		}
	})

	t.Run("CancelWalletPurchase prunes unrelated expired credits", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("keep", 500, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p1"}); err != nil {
			t.Fatal(err)
		}
		w.grant("stale", 300, later(time.Hour))
		w.params.Started = *later(time.Hour) // "stale" expires at boundary
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 500 || res.Paid != 200 || res.ForfeitedPromo != 0 || res.PromoAmount != 500 {
			t.Fatalf("res = %+v", res)
		}
		if got := promoIDs(w.item().Promos); !reflect.DeepEqual(got, []string{"keep"}) {
			t.Fatalf("Promos = %v, want [keep]", got)
		}
	})
}

func TestGrantPromoCredit_CapFreesUpAfterExpiry(t *testing.T) {
	w := newPromoWorld(t, 0)
	// Fill all 50 slots: 48 permanent + 2 expiring at +1h.
	for i := range dbo4wallet.MaxPromoCreditsPerCurrency - 2 {
		w.grant("perm-"+strconv.Itoa(i), 10, nil)
	}
	w.grant("exp-a", 100, later(time.Hour))
	w.grant("exp-b", 200, later(time.Hour))

	// Before expiry, 51st grant is refused.
	if _, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:  "sneat",
		Currency: "EUR", Amount: 50, IdempotencyKey: "over-cap",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	}); !errors.Is(err, ErrPromoCreditsFull) {
		t.Fatalf("before expiry: err=%v, want ErrPromoCreditsFull", err)
	}

	// At expiry (ExpiresAt <= now), both expiring slots are pruned on the next grant.
	w.params.Started = *later(time.Hour)
	amt, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:  "sneat",
		Currency: "EUR", Amount: 50, IdempotencyKey: "freed-1",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	})
	if err != nil {
		t.Fatalf("freed-1: %v", err)
	}
	wantPerm := (dbo4wallet.MaxPromoCreditsPerCurrency - 2) * 10
	if amt != wantPerm+50 || len(w.item().Promos) != dbo4wallet.MaxPromoCreditsPerCurrency-1 {
		t.Fatalf("after freed-1: amt=%d len=%d", amt, len(w.item().Promos))
	}
	// Second freed slot succeeds, bringing count back to MaxPromoCreditsPerCurrency.
	w.grant("freed-2", 60, nil)
	if len(w.item().Promos) != dbo4wallet.MaxPromoCreditsPerCurrency || w.item().PromoAmount != wantPerm+110 {
		t.Fatalf("after freed-2: %+v", w.item())
	}
	// 51st live credit is refused again.
	if _, err := GrantPromoCredit(w.ctx, GrantPromoCreditRequest{
		Product:  "sneat",
		Currency: "EUR", Amount: 1, IdempotencyKey: "full-again",
		Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
	}); !errors.Is(err, ErrPromoCreditsFull) {
		t.Fatalf("full again: err=%v, want ErrPromoCreditsFull", err)
	}
}

func TestCancelWalletPurchase_ForfeitExpiredAndPrunedCredits(t *testing.T) {
	t.Run("alive credit is restored", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		exp := later(2 * time.Hour)
		w.grant("alive", 300, exp)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p1"}); err != nil {
			t.Fatal(err)
		}
		w.params.Started = *later(time.Hour) // still before expiry
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 300 || res.Paid != 400 || res.ForfeitedPromo != 0 || res.Balance != 1000 || res.PromoAmount != 300 {
			t.Fatalf("res = %+v", res)
		}
		if got := w.item(); len(got.Promos) != 1 || got.Promos[0].Remaining != 300 || got.Promos[0].Redeemed != 0 || !got.Promos[0].ExpiresAt.Equal(*exp) {
			t.Fatalf("wallet = %+v", got)
		}
	})

	t.Run("expired credit is pruned and forfeited while live credit and paid balance restore", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("soon", 300, later(time.Hour))
		w.grant("never", 500, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 1200, IdempotencyKey: "p1"}); err != nil {
			t.Fatal(err)
		}
		rec := &recordingTx{}
		w.wrap = func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction { rec.ReadwriteTransaction = tx; return rec }
		readLogs := captureWalletLogs(t)
		w.params.Started = *later(2 * time.Hour) // "soon" expired, still in Promos until cancel prunes it
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 500 || res.ForfeitedPromo != 300 || len(res.MissingPromoCredits) != 0 || len(res.MissingPromoUses) != 0 || res.Paid != 400 || res.Balance != 1000 || res.PromoAmount != 500 {
			t.Fatalf("res = %+v", res)
		}
		if wantPruned := []PrunedPromoCredit{{CreditID: "soon", Remaining: 0}}; !reflect.DeepEqual(res.PrunedPromoCredits, wantPruned) {
			t.Fatalf("PrunedPromoCredits = %+v, want %+v", res.PrunedPromoCredits, wantPruned)
		}
		if wantUses := []dbo4wallet.PromoUse{{CreditID: "never", Amount: 500}}; !reflect.DeepEqual(res.PromoUses, wantUses) {
			t.Fatalf("PromoUses = %+v, want %+v", res.PromoUses, wantUses)
		}
		got := w.item()
		if got.Balance != 1000 || got.PromoAmount != 500 || !reflect.DeepEqual(promoIDs(got.Promos), []string{"never"}) {
			t.Fatalf("wallet = %+v", got)
		}
		if len(rec.txns) != 1 || rec.txns[0].Amount != 400 || rec.txns[0].PromoAmount != 500 || len(rec.txns[0].PromoUses) != 1 {
			t.Fatalf("cancel txn = %+v", rec.txns)
		}
		entries := readLogs()
		var sawPruneInfo, sawWarnOrErr bool
		for _, e := range entries {
			if e.severity == logus.SeverityInfo && contains(e.message, "u1") && contains(e.message, "soon") && contains(e.message, "remaining=0") {
				sawPruneInfo = true
			}
			if e.severity == logus.SeverityWarning || e.severity == logus.SeverityError {
				sawWarnOrErr = true
			}
		}
		if !sawPruneInfo || sawWarnOrErr {
			t.Fatalf("expected info prune log and no warning/error log, got %+v", entries)
		}
	})

	t.Run("already pruned credit is forfeited while paid balance restores", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("soon", 300, later(time.Hour))
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p1"}); err != nil {
			t.Fatal(err)
		}
		// Advance past expiry and run an intervening grant to prune "soon" before cancel.
		readPruneLogs := captureWalletLogs(t)
		w.params.Started = *later(2 * time.Hour)
		w.grant("later-gift", 100, nil)
		if got := promoIDs(w.item().Promos); !reflect.DeepEqual(got, []string{"later-gift"}) {
			t.Fatalf("expected soon to be pruned before cancel: %v", got)
		}
		var sawGrantPruneInfo bool
		for _, e := range readPruneLogs() {
			if e.severity == logus.SeverityInfo && contains(e.message, "u1") && contains(e.message, "soon") && contains(e.message, "remaining=0") {
				sawGrantPruneInfo = true
			}
		}
		if !sawGrantPruneInfo {
			t.Fatalf("expected info log when grant pruned soon, got %+v", readPruneLogs())
		}
		readCancelLogs := captureWalletLogs(t)
		rec := &recordingTx{}
		w.wrap = func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction { rec.ReadwriteTransaction = tx; return rec }
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 0 || res.ForfeitedPromo != 300 || !reflect.DeepEqual(res.MissingPromoCredits, []string{"soon"}) ||
			!reflect.DeepEqual(res.MissingPromoUses, []dbo4wallet.PromoUse{{CreditID: "soon", Amount: 300}}) ||
			res.Paid != 400 || len(res.PromoUses) != 0 || res.Balance != 1000 || res.PromoAmount != 100 {
			t.Fatalf("res = %+v", res)
		}
		if len(rec.txns) != 1 || rec.txns[0].Amount != 400 || rec.txns[0].PromoAmount != 0 || len(rec.txns[0].PromoUses) != 0 {
			t.Fatalf("cancel txn = %+v", rec.txns)
		}
		var sawMissingWarn, sawError bool
		for _, e := range readCancelLogs() {
			if e.severity == logus.SeverityWarning &&
				contains(e.message, "promo credit expired-and-pruned or damaged") &&
				contains(e.message, "u1") && contains(e.message, "p1") && contains(e.message, "soon") && contains(e.message, "300") {
				sawMissingWarn = true
			}
			if e.severity == logus.SeverityError {
				sawError = true
			}
		}
		if !sawMissingWarn || sawError {
			t.Fatalf("expected warning log (and no error log) for missing promo credit, got %+v", readCancelLogs())
		}
	})

	t.Run("promo-only purchase fully forfeited skips zero-amount ledger txn and marks cancelled", func(t *testing.T) {
		w := newPromoWorld(t, 0)
		w.grant("soon", 300, later(time.Hour))
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 300, IdempotencyKey: "p-promo-only"}); err != nil {
			t.Fatal(err)
		}
		rec := &recordingTx{}
		w.wrap = func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction { rec.ReadwriteTransaction = tx; return rec }
		w.params.Started = *later(2 * time.Hour)
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-promo-only"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Promo != 0 || res.Paid != 0 || res.ForfeitedPromo != 300 || res.Balance != 0 || res.PromoAmount != 0 {
			t.Fatalf("res = %+v", res)
		}
		if got := w.item(); got.PromoAmount != 0 || len(got.Promos) != 0 {
			t.Fatalf("wallet = %+v", got)
		}
		if len(rec.txns) != 0 {
			t.Fatalf("expected no zero-amount ledger transaction, got %+v", rec.txns)
		}
		if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-promo-only"}); !errors.Is(err, ErrAlreadyProcessed) {
			t.Fatalf("replay cancel: err=%v, want ErrAlreadyProcessed", err)
		}
	})
}

func TestCancelWalletPurchase_MissingAndInconsistentPromoCredits(t *testing.T) {
	t.Run("missing no-expiry credit with no grant record returns ErrPromoCreditMissing and commits nothing", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const userID = "u-missing-no-grant"
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		if _, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Amount: 1000, PaymentProviderChargeID: "topup-1", PaymentMode: PaymentModeTest,
		}); err != nil || bal != 1000 {
			t.Fatalf("topup: bal=%d err=%v", bal, err)
		}
		if _, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Amount: 300, IdempotencyKey: "no-exp-ghost",
			Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
		}); err != nil {
			t.Fatalf("grant: %v", err)
		}
		if _, err := PayFromWallet(ctx, WalletPurchaseRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Price: 700, IdempotencyKey: "p-no-grant", Operation: "show-fee",
		}); err != nil {
			t.Fatalf("pay: %v", err)
		}
		// Remove the no-expiry credit from the user's wallet AND delete its grant idempotency record.
		damaged := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
		damaged.Promos = nil
		if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			u := dbo4userus.NewUserEntry(userID)
			if err := tx.Update(c, u.Record.Key(), []update.Update{update.ByFieldPath([]string{"wallet", "sneat:EUR"}, damaged)}); err != nil {
				return err
			}
			return tx.Delete(c, newWalletIdempotencyKey(userID, "no-exp-ghost"))
		}); err != nil {
			t.Fatalf("damage setup: %v", err)
		}

		beforeTxns, err := ListUserTransactions(ctx, 0)
		if err != nil {
			t.Fatalf("list txns before: %v", err)
		}
		readLogs := captureWalletLogs(t)
		_, err = CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-no-grant"})
		if !errors.Is(err, ErrPromoCreditMissing) {
			t.Fatalf("cancel err=%v, want ErrPromoCreditMissing", err)
		}
		if got := readCommittedWallet(t, db, userID, dbo4wallet.EUR); !reflect.DeepEqual(got, damaged) {
			t.Fatalf("failed cancel committed wallet change: got=%+v want=%+v", got, damaged)
		}
		p := new(dbo4wallet.WalletPurchaseDbo)
		if err := db.Get(t.Context(), dalrecord.NewRecordWithData(newWalletIdempotencyKey(userID, "p-no-grant"), p)); err != nil {
			t.Fatalf("read purchase: %v", err)
		}
		if p.CancelledAt != nil {
			t.Fatalf("failed cancel must not mark purchase cancelled: %+v", p)
		}
		afterTxns, err := ListUserTransactions(ctx, 0)
		if err != nil {
			t.Fatalf("list txns after: %v", err)
		}
		if len(afterTxns) != len(beforeTxns) {
			t.Fatalf("failed cancel wrote %d new ledger txns", len(afterTxns)-len(beforeTxns))
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("failed cancel should not emit forfeit/prune logs, got %+v", entries)
		}
	})

	t.Run("missing credit pointing to non-grant idempotency record returns ErrPromoCreditMissing", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		if _, err := SpendFromUserWallet(w.ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 50, IdempotencyKey: "not-a-grant", Operation: "stake"}); err != nil {
			t.Fatalf("spend: %v", err)
		}
		// Insert a purchase referencing "not-a-grant" (which is a debit move record, not a promo grant).
		p := &dbo4wallet.WalletPurchaseDbo{
			CreatedAt:     w.params.Started,
			Kind:          dbo4wallet.WalletPurchaseKind,
			Currency:      "EUR",
			Product:       "sneat",
			Amount:        500,
			PaidAmount:    200,
			PromoAmount:   300,
			PromoUses:     []dbo4wallet.PromoUse{{CreditID: "not-a-grant", Amount: 300}},
			TransactionID: "txn-nongrant",
		}
		if err := w.db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, dalrecord.NewRecordWithData(newWalletIdempotencyKey("u1", "p-nongrant"), p))
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-nongrant"}); !errors.Is(err, ErrPromoCreditMissing) {
			t.Fatalf("err=%v, want ErrPromoCreditMissing", err)
		}
		if got := w.item(); got.Balance != 950 {
			t.Fatalf("failed cancel mutated wallet: %+v", got)
		}
		if got := w.purchaseRecord("p-nongrant"); got.CancelledAt != nil {
			t.Fatalf("failed cancel marked purchase cancelled: %+v", got)
		}
	})

	t.Run("missing credit with existing grant record is forfeited, logs warning, and restores paid part", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("no-exp-granted", 300, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p-granted-missing"}); err != nil {
			t.Fatal(err)
		}
		// Credit goes missing from Promos while its grant idempotency record still exists.
		item := w.item()
		item.Promos = nil
		w.params.User.Data.Wallet["sneat:EUR"] = item

		readLogs := captureWalletLogs(t)
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-granted-missing"})
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if res.Promo != 0 || res.ForfeitedPromo != 300 || res.Paid != 400 || res.Balance != 1000 || res.PromoAmount != 0 {
			t.Fatalf("res = %+v", res)
		}
		if !reflect.DeepEqual(res.MissingPromoCredits, []string{"no-exp-granted"}) {
			t.Fatalf("MissingPromoCredits = %v, want [no-exp-granted]", res.MissingPromoCredits)
		}
		if !reflect.DeepEqual(res.MissingPromoUses, []dbo4wallet.PromoUse{{CreditID: "no-exp-granted", Amount: 300}}) {
			t.Fatalf("MissingPromoUses = %+v, want [{no-exp-granted 300}]", res.MissingPromoUses)
		}
		if got := w.item(); got.Balance != 1000 || got.PromoAmount != 0 || len(got.Promos) != 0 {
			t.Fatalf("wallet = %+v", got)
		}
		var sawWarn, sawError bool
		for _, e := range readLogs() {
			if e.severity == logus.SeverityWarning &&
				contains(e.message, "promo credit expired-and-pruned or damaged") &&
				contains(e.message, "u1") &&
				contains(e.message, "p-granted-missing") &&
				contains(e.message, "no-exp-granted") &&
				contains(e.message, "300") {
				sawWarn = true
			}
			if e.severity == logus.SeverityError {
				sawError = true
			}
		}
		if !sawWarn || sawError {
			t.Fatalf("expected WARNING log (and no ERROR) with userID, purchaseKey, creditID, amount; got %+v", readLogs())
		}
	})

	t.Run("missing unexpired credit with existing grant record is handled the same way", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("unexp-missing", 300, later(24*time.Hour))
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p-unexp-missing"}); err != nil {
			t.Fatal(err)
		}
		// Remove the unexpired credit before its expiry while its grant record remains.
		item := w.item()
		item.Promos = nil
		w.params.User.Data.Wallet["sneat:EUR"] = item

		readLogs := captureWalletLogs(t)
		res, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-unexp-missing"})
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if res.Promo != 0 || res.ForfeitedPromo != 300 || res.Paid != 400 || res.Balance != 1000 || res.PromoAmount != 0 {
			t.Fatalf("res = %+v", res)
		}
		if !reflect.DeepEqual(res.MissingPromoCredits, []string{"unexp-missing"}) {
			t.Fatalf("MissingPromoCredits = %v, want [unexp-missing]", res.MissingPromoCredits)
		}
		if !reflect.DeepEqual(res.MissingPromoUses, []dbo4wallet.PromoUse{{CreditID: "unexp-missing", Amount: 300}}) {
			t.Fatalf("MissingPromoUses = %+v, want [{unexp-missing 300}]", res.MissingPromoUses)
		}
		if got := w.item(); got.Balance != 1000 || got.PromoAmount != 0 || len(got.Promos) != 0 {
			t.Fatalf("wallet = %+v", got)
		}
		var sawWarn, sawError bool
		for _, e := range readLogs() {
			if e.severity == logus.SeverityWarning &&
				contains(e.message, "promo credit expired-and-pruned or damaged") &&
				contains(e.message, "u1") &&
				contains(e.message, "p-unexp-missing") &&
				contains(e.message, "unexp-missing") &&
				contains(e.message, "300") {
				sawWarn = true
			}
			if e.severity == logus.SeverityError {
				sawError = true
			}
		}
		if !sawWarn || sawError {
			t.Fatalf("expected WARNING log (and no ERROR) with userID, purchaseKey, creditID, amount; got %+v", readLogs())
		}
	})

	t.Run("under-redeemed credit returns ErrPromoCreditInconsistent and commits nothing", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("under-redeemed", 300, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 700, IdempotencyKey: "p-under"}); err != nil {
			t.Fatal(err)
		}
		item := w.item()
		item.Promos[0].Redeemed = 100 // less than purchase's 300
		item.Promos[0].Remaining = 200
		item.PromoAmount = 200
		w.params.User.Data.Wallet["sneat:EUR"] = item

		_, err := CancelWalletPurchase(w.ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-under"})
		if !errors.Is(err, ErrPromoCreditInconsistent) || errors.Is(err, ErrPromoCreditMissing) {
			t.Fatalf("err=%v, want ErrPromoCreditInconsistent (not ErrPromoCreditMissing)", err)
		}
		if got := w.item(); got.Balance != 600 || got.PromoAmount != 200 || got.Promos[0].Redeemed != 100 {
			t.Fatalf("failed cancel mutated wallet: %+v", got)
		}
		if got := w.purchaseRecord("p-under"); got.CancelledAt != nil {
			t.Fatalf("failed cancel marked purchase cancelled: %+v", got)
		}
	})
}

func TestPromoTx_NoLogsBeforeCommitAndCommitFailureEmitsNoLogs(t *testing.T) {
	t.Run("Tx variants return pruned and missing lists without logging", func(t *testing.T) {
		w := newPromoWorld(t, 1000)
		w.grant("exp-for-grant", 100, later(time.Hour))
		w.grant("exp-for-pay", 150, later(2*time.Hour))
		w.grant("exp-for-cancel-prune", 200, later(3*time.Hour))
		w.grant("already-missing", 250, nil)
		if _, err := PayFromWallet(w.ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 600, IdempotencyKey: "p-tx-cancel"}); err != nil {
			t.Fatal(err)
		}
		// Remove "already-missing" from Promos while keeping its grant record; exp-for-grant/pay/cancel-prune remain in Promos.
		// Wait: PayFromWallet above spent exp-for-grant (100), exp-for-pay (150), exp-for-cancel-prune (200), already-missing (150).
		item := w.item()
		filtered := make([]dbo4wallet.PromoCredit, 0, len(item.Promos))
		for _, c := range item.Promos {
			if c.ID == "already-missing" {
				item.PromoAmount -= c.Remaining
				continue
			}
			filtered = append(filtered, c)
		}
		item.Promos = filtered
		w.params.User.Data.Wallet["sneat:EUR"] = item

		// 1. GrantPromoCreditTx prunes exp-for-grant at +1h without logging.
		w.params.Started = *later(time.Hour)
		readLogs := captureWalletLogs(t)
		var grantRes GrantPromoCreditResult
		if err := w.db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			grantRes, err = GrantPromoCreditTx(facade.NewContextWithUser(c, w.ctx.User()), tx, w.params, GrantPromoCreditRequest{
				Product:  "sneat",
				Currency: "EUR", Amount: 50, IdempotencyKey: "g-tx-new",
				Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
			})
			return err
		}); err != nil {
			t.Fatalf("GrantPromoCreditTx: %v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("GrantPromoCreditTx must not log, got %+v", entries)
		}
		if want := []PrunedPromoCredit{{CreditID: "exp-for-grant", Remaining: 0}}; !reflect.DeepEqual(grantRes.PrunedPromoCredits, want) {
			t.Fatalf("GrantPromoCreditTx PrunedPromoCredits = %+v, want %+v", grantRes.PrunedPromoCredits, want)
		}

		// 2. PayFromWalletTx prunes exp-for-pay at +2h without logging.
		w.params.Started = *later(2 * time.Hour)
		readLogs = captureWalletLogs(t)
		var payRes WalletPurchaseResult
		if err := w.db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			payRes, err = PayFromWalletTx(facade.NewContextWithUser(c, w.ctx.User()), tx, w.params, WalletPurchaseRequest{
				Product:  "sneat",
				Currency: "EUR", Price: 100, IdempotencyKey: "p-tx-pay",
			})
			return err
		}); err != nil {
			t.Fatalf("PayFromWalletTx: %v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("PayFromWalletTx must not log, got %+v", entries)
		}
		if want := []PrunedPromoCredit{{CreditID: "exp-for-pay", Remaining: 0}}; !reflect.DeepEqual(payRes.PrunedPromoCredits, want) {
			t.Fatalf("PayFromWalletTx PrunedPromoCredits = %+v, want %+v", payRes.PrunedPromoCredits, want)
		}

		// 3. CancelWalletPurchaseTx prunes exp-for-cancel-prune and finds already-missing at +3h without logging.
		w.params.Started = *later(3 * time.Hour)
		readLogs = captureWalletLogs(t)
		var cancelRes WalletPurchaseResult
		if err := w.db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			cancelRes, err = CancelWalletPurchaseTx(facade.NewContextWithUser(c, w.ctx.User()), tx, w.params, CancelWalletPurchaseRequest{
				PurchaseKey: "p-tx-cancel",
			})
			return err
		}); err != nil {
			t.Fatalf("CancelWalletPurchaseTx: %v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("CancelWalletPurchaseTx must not log, got %+v", entries)
		}
		if want := []PrunedPromoCredit{{CreditID: "exp-for-cancel-prune", Remaining: 0}}; !reflect.DeepEqual(cancelRes.PrunedPromoCredits, want) {
			t.Fatalf("CancelWalletPurchaseTx PrunedPromoCredits = %+v, want %+v", cancelRes.PrunedPromoCredits, want)
		}
		if want := []dbo4wallet.PromoUse{
			{CreditID: "exp-for-grant", Amount: 100},
			{CreditID: "exp-for-pay", Amount: 150},
			{CreditID: "already-missing", Amount: 150},
		}; !reflect.DeepEqual(cancelRes.MissingPromoUses, want) {
			t.Fatalf("CancelWalletPurchaseTx MissingPromoUses = %+v, want %+v", cancelRes.MissingPromoUses, want)
		}
	})

	t.Run("public wrappers emit no logs when RunUserWorker fails on commit", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const userID = "u-commit-nolog"
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		if _, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Amount: 1000, PaymentProviderChargeID: "topup-nolog", PaymentMode: PaymentModeTest,
		}); err != nil || bal != 1000 {
			t.Fatalf("topup: bal=%d err=%v", bal, err)
		}
		// Seed a purchase that spent an existing granted credit, then make that credit absent
		// and place an already-expired credit in Promos so every wrapper has work to log.
		if _, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Amount: 200, IdempotencyKey: "g-missing-commit",
			Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := PayFromWallet(ctx, WalletPurchaseRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Price: 500, IdempotencyKey: "p-commit-cancel",
		}); err != nil {
			t.Fatal(err)
		}
		past := time.Now().UTC().Add(-time.Hour)
		expiredAt := past.Add(time.Minute)
		seeded := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
		seeded.Promos = []dbo4wallet.PromoCredit{{
			ID:        "g-already-expired",
			Amount:    100,
			Remaining: 100,
			Currency:  dbo4wallet.EUR,
			Source:    dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
			GrantedAt: dbo4wallet.CanonicalTime(past),
			ExpiresAt: dbo4wallet.CanonicalTimePtr(&expiredAt),
		}}
		seeded.PromoAmount = 100
		if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			u := dbo4userus.NewUserEntry(userID)
			return tx.Update(c, u.Record.Key(), []update.Update{update.ByFieldPath([]string{"wallet", "sneat:EUR"}, seeded)})
		}); err != nil {
			t.Fatal(err)
		}

		faultCtx := invoiceContext(walletFaultDB{db, "commit"}, userID)

		readLogs := captureWalletLogs(t)
		if _, err := GrantPromoCredit(faultCtx, GrantPromoCreditRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Amount: 50, IdempotencyKey: "g-commit-fail",
			Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
		}); !errors.Is(err, errWalletFault) {
			t.Fatalf("GrantPromoCredit commit fault: err=%v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("GrantPromoCredit logged before commit: %+v", entries)
		}

		readLogs = captureWalletLogs(t)
		if _, err := PayFromWallet(faultCtx, WalletPurchaseRequest{
			Product:  "sneat",
			Currency: dbo4wallet.EUR, Price: 100, IdempotencyKey: "p-commit-fail",
		}); !errors.Is(err, errWalletFault) {
			t.Fatalf("PayFromWallet commit fault: err=%v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("PayFromWallet logged before commit: %+v", entries)
		}

		readLogs = captureWalletLogs(t)
		if _, err := CancelWalletPurchase(faultCtx, CancelWalletPurchaseRequest{
			PurchaseKey: "p-commit-cancel",
		}); !errors.Is(err, errWalletFault) {
			t.Fatalf("CancelWalletPurchase commit fault: err=%v", err)
		}
		if entries := readLogs(); len(entries) != 0 {
			t.Fatalf("CancelWalletPurchase logged before commit: %+v", entries)
		}

		// Without the commit fault, CancelWalletPurchase commits and logs both INFO (pruned) and WARNING (missing).
		readLogs = captureWalletLogs(t)
		res, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "p-commit-cancel"})
		if err != nil {
			t.Fatalf("CancelWalletPurchase after commit fault: %v", err)
		}
		if res.ForfeitedPromo != 200 || res.Paid != 300 || !reflect.DeepEqual(res.MissingPromoCredits, []string{"g-missing-commit"}) {
			t.Fatalf("res = %+v", res)
		}
		var sawPruneInfo, sawMissingWarn bool
		for _, e := range readLogs() {
			if e.severity == logus.SeverityInfo && contains(e.message, "g-already-expired") {
				sawPruneInfo = true
			}
			if e.severity == logus.SeverityWarning &&
				contains(e.message, "promo credit expired-and-pruned or damaged") &&
				contains(e.message, "g-missing-commit") && contains(e.message, "200") {
				sawMissingWarn = true
			}
		}
		if !sawPruneInfo || !sawMissingWarn {
			t.Fatalf("expected post-commit prune INFO and missing WARNING, got %+v", readLogs())
		}
	})
}
