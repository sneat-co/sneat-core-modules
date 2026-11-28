package dbo4wallet

import (
	"math"
	"strings"
	"testing"
	"time"
)

var (
	testEarnedAt   = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	testRecordedAt = testEarnedAt.Add(time.Hour)
	testReleaseAt  = testEarnedAt.Add(30 * 24 * time.Hour)
)

func validServiceEarning() *EarningDbo {
	return &EarningDbo{
		Kind:       EarningKindService,
		Product:    "committedme",
		ProductRef: "session-1",
		Currency:   EUR,
		Amount:     8000,
		EarnedAt:   testEarnedAt,
		ReleaseAt:  testReleaseAt,
		RecordedAt: testRecordedAt,
		Status:     EarningStatusHeld,
	}
}

func validReferralEarning() *EarningDbo {
	v := validServiceEarning()
	v.Kind = EarningKindReferralCommission
	v.Product = "askstage"
	v.ProductRef = "attr-9/pay-41"
	v.BaseAfterVat = 10000 // €123.00 paid, €23.00 VAT taken out
	v.RateBP = 1000        // 10%
	v.Amount = 1000        // €10.00
	return v
}

func TestCommissionAmount_HalfUp(t *testing.T) {
	const largeBase = 2305843009213693953
	cases := []struct{ base, rate, want int }{
		{10000, 1000, 1000},
		{9310, 1000, 931},
		{5, 1000, 1},  // 0.5 rounds up
		{4, 1000, 0},  // 0.4 rounds down
		{15, 1000, 2}, // 1.5 rounds up
		{10000, MaxRateBasisPoints, 10000},
		{largeBase, MaxRateBasisPoints, largeBase},
		{math.MaxInt, MaxRateBasisPoints, math.MaxInt},
		{math.MaxInt, 5000, (math.MaxInt/MaxRateBasisPoints)*5000 + ((math.MaxInt%MaxRateBasisPoints)*5000+MaxRateBasisPoints/2)/MaxRateBasisPoints},
	}
	for _, c := range cases {
		if got := CommissionAmount(c.base, c.rate); got != c.want {
			t.Errorf("CommissionAmount(%d, %d) = %d, want %d", c.base, c.rate, got, c.want)
		}
	}
	// Validate uses the same overflow-safe commission calculation.
	large := validReferralEarning()
	large.BaseAfterVat = largeBase
	large.RateBP = MaxRateBasisPoints
	large.Amount = largeBase
	if err := large.Validate(); err != nil {
		t.Fatalf("large referral commission must validate: %v", err)
	}
}

func TestCanonicalTime(t *testing.T) {
	if !CanonicalTime(time.Time{}).IsZero() {
		t.Fatal("zero time must remain zero")
	}
	if CanonicalTimePtr(nil) != nil {
		t.Fatal("nil pointer must remain nil")
	}
	cet := time.FixedZone("CET", 3600)
	in := time.Date(2026, 11, 16, 11, 0, 0, 123456789, cet)
	got := CanonicalTime(in)
	want := time.Date(2026, 11, 16, 10, 0, 0, 123456000, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC || got.Nanosecond() != 123456000 {
		t.Fatalf("CanonicalTime = %v (%v), want %v (UTC)", got, got.Location(), want)
	}
	orig := in
	ptr := CanonicalTimePtr(&orig)
	if ptr == nil || !ptr.Equal(want) || ptr.Location() != time.UTC || orig.Nanosecond() != 123456789 {
		t.Fatalf("CanonicalTimePtr = %v, orig = %v", ptr, orig)
	}
}

func TestEarningDbo_Validate(t *testing.T) {
	released := testReleaseAt.Add(time.Minute)
	early := testReleaseAt.Add(-time.Minute)
	cases := []struct {
		name    string
		make    func() *EarningDbo
		wantErr string // empty = valid
	}{
		{"service valid", validServiceEarning, ""},
		{"referral valid", validReferralEarning, ""},
		{"released valid", func() *EarningDbo {
			v := validServiceEarning()
			v.Status = EarningStatusReleased
			v.ReleasedAt = &released
			return v
		}, ""},
		{"release equals earned (zero hold)", func() *EarningDbo { v := validServiceEarning(); v.ReleaseAt = v.EarnedAt; return v }, ""},
		{"no kind", func() *EarningDbo { v := validServiceEarning(); v.Kind = ""; return v }, "kind"},
		{"unknown kind", func() *EarningDbo { v := validServiceEarning(); v.Kind = "bonus"; return v }, "kind"},
		{"no product", func() *EarningDbo { v := validServiceEarning(); v.Product = ""; return v }, "product"},
		{"product spaces", func() *EarningDbo { v := validServiceEarning(); v.Product = " cm"; return v }, "product"},
		{"product max length", func() *EarningDbo {
			v := validServiceEarning()
			v.Product = strings.Repeat("p", MaxEarningProductLength)
			return v
		}, ""},
		{"product too long", func() *EarningDbo {
			v := validServiceEarning()
			v.Product = strings.Repeat("p", MaxEarningProductLength+1)
			return v
		}, "product"},
		{"no productRef", func() *EarningDbo { v := validServiceEarning(); v.ProductRef = ""; return v }, "productRef"},
		{"productRef spaces", func() *EarningDbo { v := validServiceEarning(); v.ProductRef = "x "; return v }, "productRef"},
		{"productRef max length", func() *EarningDbo {
			v := validServiceEarning()
			v.ProductRef = strings.Repeat("r", MaxEarningProductRefLength)
			return v
		}, ""},
		{"productRef too long", func() *EarningDbo {
			v := validServiceEarning()
			v.ProductRef = strings.Repeat("r", MaxEarningProductRefLength+1)
			return v
		}, "productRef"},
		{"no currency", func() *EarningDbo { v := validServiceEarning(); v.Currency = ""; return v }, "currency"},
		{"bad currency", func() *EarningDbo { v := validServiceEarning(); v.Currency = "GBP"; return v }, "currency"},
		{"game currency", func() *EarningDbo { v := validServiceEarning(); v.Currency = GameCoinCurrency; return v }, "currency"},
		{"zero amount", func() *EarningDbo { v := validServiceEarning(); v.Amount = 0; return v }, "amount"},
		{"negative amount", func() *EarningDbo { v := validServiceEarning(); v.Amount = -1; return v }, "amount"},
		{"service with base", func() *EarningDbo { v := validServiceEarning(); v.BaseAfterVat = 1; return v }, "baseAfterVat"},
		{"service with rate", func() *EarningDbo { v := validServiceEarning(); v.RateBP = 1; return v }, "rateBP"},
		{"referral no base", func() *EarningDbo { v := validReferralEarning(); v.BaseAfterVat = 0; return v }, "baseAfterVat"},
		{"referral zero rate", func() *EarningDbo { v := validReferralEarning(); v.RateBP = 0; return v }, "rateBP"},
		{"referral rate above 100%", func() *EarningDbo { v := validReferralEarning(); v.RateBP = MaxRateBasisPoints + 1; return v }, "rateBP"},
		{"referral on VAT-inclusive amount", func() *EarningDbo { v := validReferralEarning(); v.Amount = 1230; return v }, "amount"},
		{"no earnedAt", func() *EarningDbo { v := validServiceEarning(); v.EarnedAt = time.Time{}; return v }, "earnedAt"},
		{"no recordedAt", func() *EarningDbo { v := validServiceEarning(); v.RecordedAt = time.Time{}; return v }, "recordedAt"},
		{"earned within clock skew", func() *EarningDbo { v := validServiceEarning(); v.EarnedAt = v.RecordedAt.Add(time.Minute); return v }, ""},
		{"earned at clock skew boundary", func() *EarningDbo {
			v := validServiceEarning()
			v.EarnedAt = v.RecordedAt.Add(MaxEarningClockSkew)
			return v
		}, ""},
		{"earned beyond clock skew", func() *EarningDbo {
			v := validServiceEarning()
			v.EarnedAt = v.RecordedAt.Add(MaxEarningClockSkew + time.Nanosecond)
			return v
		}, "earnedAt"},
		{"release before earned", func() *EarningDbo { v := validServiceEarning(); v.ReleaseAt = v.EarnedAt.Add(-time.Second); return v }, "releaseAt"},
		{"held with releasedAt", func() *EarningDbo { v := validServiceEarning(); v.ReleasedAt = &released; return v }, "releasedAt"},
		{"released without releasedAt", func() *EarningDbo { v := validServiceEarning(); v.Status = EarningStatusReleased; return v }, "releasedAt"},
		{"released before releaseAt", func() *EarningDbo {
			v := validServiceEarning()
			v.Status = EarningStatusReleased
			v.ReleasedAt = &early
			return v
		}, "releasedAt"},
		{"no status", func() *EarningDbo { v := validServiceEarning(); v.Status = ""; return v }, "status"},
		{"unknown status", func() *EarningDbo { v := validServiceEarning(); v.Status = "paid"; return v }, "status"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.make().Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error about %q, got %v", c.wantErr, err)
			}
		})
	}
}

func TestEarningDbo_SameFact(t *testing.T) {
	a := validReferralEarning()
	b := validReferralEarning()
	b.RecordedAt = b.RecordedAt.Add(time.Hour) // recording time is not part of the fact
	b.Status = EarningStatusReleased
	if !a.SameFact(b) {
		t.Fatal("equal facts must match")
	}
	// Sub-microsecond nanoseconds and non-UTC zones match at Firestore precision.
	ns := validReferralEarning()
	ns.EarnedAt = ns.EarnedAt.In(time.FixedZone("CET", 3600)).Add(789 * time.Nanosecond)
	ns.ReleaseAt = ns.ReleaseAt.In(time.FixedZone("CET", 3600)).Add(456 * time.Nanosecond)
	if !a.SameFact(ns) {
		t.Fatal("facts differing only below microsecond precision or timezone must match")
	}
	diffMicro := validReferralEarning()
	diffMicro.EarnedAt = diffMicro.EarnedAt.Add(time.Microsecond)
	if a.SameFact(diffMicro) {
		t.Fatal("facts differing by 1 microsecond must not match")
	}
	mutations := []func(*EarningDbo){
		func(v *EarningDbo) { v.Kind = EarningKindService },
		func(v *EarningDbo) { v.Product = "other" },
		func(v *EarningDbo) { v.ProductRef = "other" },
		func(v *EarningDbo) { v.Currency = USD },
		func(v *EarningDbo) { v.Amount++ },
		func(v *EarningDbo) { v.BaseAfterVat++ },
		func(v *EarningDbo) { v.RateBP++ },
		func(v *EarningDbo) { v.EarnedAt = v.EarnedAt.Add(time.Second) },
		func(v *EarningDbo) { v.ReleaseAt = v.ReleaseAt.Add(time.Second) },
	}
	for i, m := range mutations {
		c := validReferralEarning()
		m(c)
		if a.SameFact(c) {
			t.Errorf("mutation %d must not match", i)
		}
	}
}

func TestWalletItem_HeldAndEarnedIn(t *testing.T) {
	if err := (&WalletItem{Held: -1}).Validate(); err == nil || !strings.Contains(err.Error(), "held") {
		t.Fatalf("negative held: %v", err)
	}
	if err := (&WalletItem{EarnedIn: -1}).Validate(); err == nil || !strings.Contains(err.Error(), "earnedIn") {
		t.Fatalf("negative earnedIn: %v", err)
	}
	if err := (&WalletItem{Balance: 1, Held: 1, EarnedIn: 1}).Validate(); err != nil {
		t.Fatalf("valid item: %v", err)
	}
	// Owner 2026-11-16 ("Top-ups + released"): withdrawable = CashIn + EarnedIn − CashOut.
	item := WalletItem{CashIn: 600, EarnedIn: 1000, CashOut: 200}
	if got := item.WithdrawableCents(); got != 1400 {
		t.Fatalf("WithdrawableCents = %d, want 1400", got)
	}
	if got := (WalletItem{CashIn: 100, CashOut: 300}).WithdrawableCents(); got != 0 {
		t.Fatalf("floored WithdrawableCents = %d, want 0", got)
	}
}
