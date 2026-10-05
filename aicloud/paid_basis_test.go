package aicloud

import (
	"errors"
	"testing"
	"time"
)

func paidTime(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func paidFixture() ConfirmedPayment {
	return ConfirmedPayment{
		Mode: "test", Provider: "provider", InvoiceID: "invoice", PaymentID: "payment", SubscriptionID: "sub", AccountID: "payer", Currency: "EUR",
		ReceivedCents: 10000, CashConfirmed: true, RefundsKnown: true, DisputeResolved: true,
		Lines: []PaidServiceLine{{ID: "datatug", ProductFamily: "datatug", StartUTC: paidTime(2026, time.January, 1), EndUTC: paidTime(2027, time.January, 1), CashCents: 10000, RetainedTaxCents: 2000, RetainedTaxKnown: true}},
	}
}

func TestAllocatePaidMonthsAnnualAndPartial(t *testing.T) {
	got, err := AllocatePaidMonths(paidFixture(), "datatug")
	if err != nil || got["2026-01"] != 6_794_520 || len(got) != 12 {
		t.Fatalf("annual allocation: %v, %v", got, err)
	}
	p := paidFixture()
	p.ReceivedCents = 1500
	p.Lines[0] = PaidServiceLine{ID: "datatug", ProductFamily: "datatug", StartUTC: paidTime(2026, time.October, 25), EndUTC: paidTime(2026, time.November, 6), CashCents: 1500, RetainedTaxCents: 300, RetainedTaxKnown: true}
	got, err = AllocatePaidMonths(p, "datatug")
	if err != nil || got["2026-10"] != 7_000_000 || got["2026-11"] != 5_000_000 {
		t.Fatalf("partial allocation: %v, %v", got, err)
	}
}

func TestAllocatePaidMonthsRefundAndMixedInvoice(t *testing.T) {
	p := paidFixture()
	p.ReceivedCents = 12000
	p.Lines = append(p.Lines, PaidServiceLine{ID: "other", ProductFamily: "other", StartUTC: paidTime(2026, time.January, 1), EndUTC: paidTime(2027, time.January, 1), CashCents: 2000, RetainedTaxKnown: true})
	p.Refunds = []ConfirmedRefund{{ID: "refund", GrossCents: 5000, LineGrossCents: map[string]int64{"datatug": 5000}, AttributionKnown: true}}
	p.Lines[0].RetainedTaxCents = 1000 // known tax retained after the partial refund
	got, err := AllocatePaidMonths(p, "datatug")
	if err != nil || got["2026-01"] != 3_397_260 {
		t.Fatalf("refunded mixed invoice: %v, %v", got, err)
	}
	p.Refunds[0].AttributionKnown = false
	if _, err = AllocatePaidMonths(p, "datatug"); !errors.Is(err, ErrPaidBasisUnresolved) {
		t.Fatalf("unattributed refund = %v", err)
	}
}

func TestAllocatePaidMonthsFailsClosedOnIncompleteFacts(t *testing.T) {
	for name, mutate := range map[string]func(*ConfirmedPayment){
		"no confirmation":  func(p *ConfirmedPayment) { p.CashConfirmed = false },
		"unknown refunds":  func(p *ConfirmedPayment) { p.RefundsKnown = false },
		"dispute":          func(p *ConfirmedPayment) { p.DisputeResolved = false },
		"unallocated cash": func(p *ConfirmedPayment) { p.ReceivedCents++ },
		"duplicate line":   func(p *ConfirmedPayment) { p.Lines = append(p.Lines, p.Lines[0]) },
		"wrong currency":   func(p *ConfirmedPayment) { p.Currency = "USD" },
		"unknown tax":      func(p *ConfirmedPayment) { p.Lines[0].RetainedTaxKnown = false },
		"invalid period":   func(p *ConfirmedPayment) { p.Lines[0].EndUTC = p.Lines[0].StartUTC },
		"zero cash": func(p *ConfirmedPayment) {
			p.ReceivedCents = 0
			p.Lines[0].CashCents = 0
			p.Lines[0].RetainedTaxCents = 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := paidFixture()
			mutate(&p)
			got, err := AllocatePaidMonths(p, "datatug")
			if name == "zero cash" {
				if err != nil || got["2026-01"] != 0 {
					t.Fatalf("zero cash: %v, %v", got, err)
				}
			} else if err == nil || len(got) != 0 {
				t.Fatalf("expected no positive basis, got %v, %v", got, err)
			}
		})
	}
}
