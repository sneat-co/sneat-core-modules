package dbo4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// networkAttempts counts any HTTP request or DNS lookup made by the tests; the
// wallet model is pure computation, so TestMain fails the run on any attempt.
var networkAttempts atomic.Int32

var errNetworkGuard = errors.New("network access is not allowed in dbo4wallet tests")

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

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func at(d time.Duration) *time.Time { v := t0.Add(d); return &v }

func credit(id string, amount, redeemed int, expiresAt *time.Time) PromoCredit {
	return PromoCredit{
		ID: id, Amount: amount, Redeemed: redeemed, Remaining: amount - redeemed, Currency: EUR,
		Source:    PromoSource{Kind: PromoSourceInvite, ID: "inv1"},
		GrantedAt: t0, ExpiresAt: expiresAt,
	}
}

func TestPromoSource_Validate(t *testing.T) {
	long := strings.Repeat("x", MaxPromoSourceIDLength+1)
	for _, tc := range []struct {
		name string
		v    PromoSource
		ok   bool
	}{
		{"invite", PromoSource{PromoSourceInvite, "i"}, true},
		{"promotion", PromoSource{PromoSourcePromotion, "p"}, true},
		{"operator", PromoSource{PromoSourceOperator, "o"}, true},
		{"no-kind", PromoSource{"", "i"}, false},
		{"bad-kind", PromoSource{"bonus", "i"}, false},
		{"no-id", PromoSource{PromoSourceInvite, ""}, false},
		{"spaces", PromoSource{PromoSourceInvite, " i"}, false},
		{"too-long", PromoSource{PromoSourceInvite, long}, false},
	} {
		if err := tc.v.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", tc.name, err)
		}
	}
}

func TestPromoCredit_Validate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*PromoCredit)
		ok     bool
	}{
		{"valid", func(*PromoCredit) {}, true},
		{"valid-with-expiry", func(c *PromoCredit) { c.ExpiresAt = at(time.Hour) }, true},
		{"no-id", func(c *PromoCredit) { c.ID = "" }, false},
		{"zero-amount", func(c *PromoCredit) { c.Amount, c.Remaining = 0, 0 }, false},
		{"negative-redeemed", func(c *PromoCredit) { c.Redeemed, c.Remaining = -1, 1901 }, false},
		{"negative-remaining", func(c *PromoCredit) { c.Redeemed, c.Remaining = 1901, -1 }, false},
		{"sum-mismatch", func(c *PromoCredit) { c.Remaining = 1 }, false},
		{"game-currency", func(c *PromoCredit) { c.Currency = GameCoinCurrency }, false},
		{"bad-currency", func(c *PromoCredit) { c.Currency = "GBP" }, false},
		{"bad-source", func(c *PromoCredit) { c.Source.Kind = "" }, false},
		{"no-granted-at", func(c *PromoCredit) { c.GrantedAt = time.Time{} }, false},
		{"expires-at-grant", func(c *PromoCredit) { c.ExpiresAt = at(0) }, false},
	} {
		c := credit("c1", 1900, 0, nil)
		tc.mutate(&c)
		if err := c.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", tc.name, err)
		}
	}
}

func TestPromoCredit_IsSpendableAt(t *testing.T) {
	if !credit("a", 100, 0, nil).IsSpendableAt(t0) {
		t.Error("no expiry, money left: spendable")
	}
	if credit("a", 100, 100, nil).IsSpendableAt(t0) {
		t.Error("fully redeemed: not spendable")
	}
	if !credit("a", 100, 0, at(time.Hour)).IsSpendableAt(t0) {
		t.Error("before expiry: spendable")
	}
	if credit("a", 100, 0, at(time.Hour)).IsSpendableAt(t0.Add(time.Hour)) {
		t.Error("at expiry: not spendable")
	}
}

func TestValidatePromoCredits(t *testing.T) {
	ok := []PromoCredit{credit("a", 100, 40, nil), credit("b", 50, 0, nil)}
	if err := validatePromoCredits(110, ok); err != nil {
		t.Fatalf("valid list: %v", err)
	}
	if err := validatePromoCredits(0, nil); err != nil {
		t.Fatalf("empty list: %v", err)
	}
	usd := credit("b", 50, 0, nil)
	usd.Currency = USD
	tooMany := make([]PromoCredit, MaxPromoCreditsPerCurrency+1)
	for i := range tooMany {
		tooMany[i] = credit(fmt.Sprint(i), 1, 0, nil)
	}
	for _, tc := range []struct {
		name    string
		amount  int
		credits []PromoCredit
	}{
		{"negative-total", -1, nil},
		{"too-many", len(tooMany), tooMany},
		{"invalid-credit", 0, []PromoCredit{credit("", 1, 0, nil)}},
		{"mixed-currency", 150, []PromoCredit{credit("a", 100, 0, nil), usd}},
		{"duplicate-id", 200, []PromoCredit{credit("a", 100, 0, nil), credit("a", 100, 0, nil)}},
		{"sum-overflow", math.MaxInt, []PromoCredit{credit("a", math.MaxInt, 0, nil), credit("b", 1, 0, nil)}},
		{"total-mismatch", 100, ok},
	} {
		if err := validatePromoCredits(tc.amount, tc.credits); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
}

func TestWalletItem_Validate_PromoAmountIsSeparateFromBalance(t *testing.T) {
	item := WalletItem{Balance: 500, PromoAmount: 1900, Promos: []PromoCredit{credit("a", 1900, 0, nil)}}
	if err := item.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	item.PromoAmount = 2400 // as if the paid balance were folded in
	if err := item.Validate(); err == nil {
		t.Fatal("PromoAmount must equal the sum of remaining, never include Balance")
	}
	if got := (WalletItem{Balance: 500, CashIn: 500, PromoAmount: 1900, Promos: []PromoCredit{credit("a", 1900, 0, nil)}}).WithdrawableCents(); got != 500 {
		t.Fatalf("promo money must not be withdrawable: got %d", got)
	}
}

func TestWithWallet_Validate_PromoCurrencyMatchesKey(t *testing.T) {
	withCore(t)
	w := WithWallet{Wallet: map[string]WalletItem{"sneat:EUR": {PromoAmount: 100, Promos: []PromoCredit{credit("a", 100, 0, nil)}}}}
	if err := w.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	w.Wallet = map[string]WalletItem{"sneat:USD": {PromoAmount: 100, Promos: []PromoCredit{credit("a", 100, 0, nil)}}}
	if err := w.Validate(); err == nil {
		t.Fatal("an EUR credit under the USD key must be refused")
	}
}

func ids(credits []PromoCredit) string {
	s := make([]string, len(credits))
	for i, c := range credits {
		s[i] = c.ID
	}
	return strings.Join(s, ",")
}

func TestSortedPromoCredits(t *testing.T) {
	a := credit("a", 100, 70, nil) // redeemed 70, remaining 30
	b := credit("b", 100, 10, nil) // redeemed 10, remaining 90
	c := credit("c", 100, 70, nil) // ties with a; same grant time, ID decides
	c.GrantedAt = t0.Add(-time.Hour)
	list := []PromoCredit{a, b, c}
	for _, tc := range []struct {
		by   PromoSortField
		desc bool
		want string
	}{
		{PromoSortByRedeemed, false, "b,c,a"},
		{PromoSortByRedeemed, true, "c,a,b"},
		{PromoSortByRemaining, false, "c,a,b"},
		{PromoSortByRemaining, true, "b,c,a"},
	} {
		got, err := SortedPromoCredits(list, tc.by, tc.desc)
		if err != nil || ids(got) != tc.want {
			t.Errorf("%s desc=%v: got %s err=%v, want %s", tc.by, tc.desc, ids(got), err, tc.want)
		}
	}
	if ids(list) != "a,b,c" {
		t.Fatal("the stored order must not change")
	}
	if _, err := SortedPromoCredits(list, "amount", false); err == nil {
		t.Fatal("unknown sort field must be refused")
	}
	d := credit("d", 100, 70, nil) // same value and grant time as a: ID decides
	if got, _ := SortedPromoCredits([]PromoCredit{d, a}, PromoSortByRedeemed, false); ids(got) != "a,d" {
		t.Fatalf("ID tie-break: got %s", ids(got))
	}
}

func TestPromoSpendOrder_SoonestExpiryFirst(t *testing.T) {
	list := []PromoCredit{
		credit("never", 100, 0, nil),
		credit("late", 100, 0, at(48*time.Hour)),
		credit("soon", 100, 0, at(time.Hour)),
		credit("expired", 100, 0, at(-time.Hour)),
		credit("empty", 100, 100, at(time.Minute)),
		credit("soon-b", 100, 0, at(time.Hour)),
		credit("never-b", 100, 0, nil),
	}
	got := PromoSpendOrder(list, t0)
	names := make([]string, len(got))
	for i, idx := range got {
		names[i] = list[idx].ID
	}
	if want := "soon,soon-b,late,never,never-b"; strings.Join(names, ",") != want {
		t.Fatalf("got %v, want %s", names, want)
	}
}

func TestPromoUse_Validate(t *testing.T) {
	if err := (PromoUse{CreditID: "a", Amount: 1}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (PromoUse{CreditID: "", Amount: 1}).Validate(); err == nil {
		t.Fatal("missing credit ID")
	}
	if err := (PromoUse{CreditID: "a", Amount: 0}).Validate(); err == nil {
		t.Fatal("zero amount")
	}
	if total, err := ValidatePromoUses([]PromoUse{{"a", 3}, {"b", 4}}); err != nil || total != 7 {
		t.Fatalf("total=%d err=%v", total, err)
	}
	if _, err := ValidatePromoUses([]PromoUse{{"a", 0}}); err == nil {
		t.Fatal("invalid use")
	}
	if _, err := ValidatePromoUses(make([]PromoUse, MaxPromoCreditsPerCurrency+1)); err == nil {
		t.Fatal("too many uses")
	}
	if _, err := ValidatePromoUses([]PromoUse{{"a", math.MaxInt}, {"b", 1}}); err == nil {
		t.Fatal("overflowing uses")
	}
}

func TestWalletPurchaseDbo_Validate(t *testing.T) {
	valid := func() WalletPurchaseDbo {
		return WalletPurchaseDbo{CreatedAt: t0, Kind: WalletPurchaseKind, Currency: EUR, Amount: 2900,
			PaidAmount: 1000, PromoAmount: 1900, PromoUses: []PromoUse{{"a", 1900}}, TransactionID: "t1"}
	}
	zero := time.Time{}
	for _, tc := range []struct {
		name   string
		mutate func(*WalletPurchaseDbo)
		ok     bool
	}{
		{"valid", func(*WalletPurchaseDbo) {}, true},
		{"valid-cancelled-same-instant", func(v *WalletPurchaseDbo) { v.CancelledAt = at(0) }, true},
		{"valid-cancelled-later", func(v *WalletPurchaseDbo) { v.CancelledAt = at(time.Minute) }, true},
		{"no-created", func(v *WalletPurchaseDbo) { v.CreatedAt = time.Time{} }, false},
		{"bad-kind", func(v *WalletPurchaseDbo) { v.Kind = "debit" }, false},
		{"no-currency", func(v *WalletPurchaseDbo) { v.Currency = "" }, false},
		{"zero-amount", func(v *WalletPurchaseDbo) { v.Amount = 0 }, false},
		{"negative-paid", func(v *WalletPurchaseDbo) { v.PaidAmount = -1 }, false},
		{"parts-mismatch", func(v *WalletPurchaseDbo) { v.PaidAmount = 999 }, false},
		{"paid-exceeds-amount", func(v *WalletPurchaseDbo) { v.Amount, v.PaidAmount, v.PromoAmount, v.PromoUses = 100, 1000, 0, nil }, false},
		{"bad-use", func(v *WalletPurchaseDbo) { v.PromoUses = []PromoUse{{"", 1900}} }, false},
		{"uses-mismatch", func(v *WalletPurchaseDbo) { v.PromoUses = []PromoUse{{"a", 1}} }, false},
		{"no-txn", func(v *WalletPurchaseDbo) { v.TransactionID = "" }, false},
		{"cancelled-zero", func(v *WalletPurchaseDbo) { v.CancelledAt = &zero }, false},
		{"cancelled-before-created", func(v *WalletPurchaseDbo) { v.CancelledAt = at(-time.Second) }, false},
	} {
		v := valid()
		tc.mutate(&v)
		if err := v.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", tc.name, err)
		}
	}
}

func TestWalletTransactionDbo_Validate_PromoPart(t *testing.T) {
	base := func() WalletTransactionDbo {
		v := WalletTransactionDbo{Type: TransactionTypeDebit, Currency: EUR, Amount: 0, PromoAmount: -1900, PromoUses: []PromoUse{{"a", 1900}}}
		v.CreatedAt = t0
		return v
	}
	for _, tc := range []struct {
		name   string
		mutate func(*WalletTransactionDbo)
		ok     bool
	}{
		{"promo-only-purchase", func(*WalletTransactionDbo) {}, true},
		{"promo-grant", func(v *WalletTransactionDbo) { v.Type, v.PromoAmount = TransactionTypeCredit, 1900 }, true},
		{"both-zero", func(v *WalletTransactionDbo) { v.PromoAmount, v.PromoUses = 0, nil }, false},
		{"bad-use", func(v *WalletTransactionDbo) { v.PromoUses = []PromoUse{{"", 1900}} }, false},
		{"uses-mismatch", func(v *WalletTransactionDbo) { v.PromoUses = []PromoUse{{"a", 5}} }, false},
		{"credit-negative-promo", func(v *WalletTransactionDbo) { v.Type = TransactionTypeCredit }, false},
		{"debit-positive-promo", func(v *WalletTransactionDbo) { v.PromoAmount = 1900 }, false},
	} {
		v := base()
		tc.mutate(&v)
		if err := v.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v", tc.name, err)
		}
	}
}
