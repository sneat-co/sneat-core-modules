// Copyright 2026 Sneat.app

package aicloud

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"
)

// ErrPaidBasisUnresolved means a payment is not yet a proven source of paid AI.
var ErrPaidBasisUnresolved = errors.New("aicloud: paid basis is unresolved")

// ErrInvalidPaidReceipt means provider facts contradict each other. The caller
// must not turn an invalid receipt into a positive allowance.
var ErrInvalidPaidReceipt = errors.New("aicloud: invalid paid receipt")

// ConfirmedPayment is a provider-neutral, already reconciled view of one
// payment. Only a trusted adapter may construct it from provider-confirmed
// facts. A webhook's text, subscription status or catalogue price is not such
// a view. Lines include every product on the payment so cash cannot be counted
// twice when a payment covers more than DataTug.
type ConfirmedPayment struct {
	Mode, Provider, InvoiceID, PaymentID, SubscriptionID, AccountID string
	Currency                                                        string
	ReceivedCents                                                   int64
	CashConfirmed, RefundsKnown, DisputeResolved                    bool
	Lines                                                           []PaidServiceLine
	Refunds                                                         []ConfirmedRefund
}

// PaidServiceLine carries actual gross cash, inclusive of its retained tax.
// The interval is half-open and has exact UTC-second boundaries.
type PaidServiceLine struct {
	ID, ProductFamily           string
	StartUTC, EndUTC            time.Time
	CashCents, RetainedTaxCents int64
	RetainedTaxKnown            bool
}

// ConfirmedRefund attributes all refunded gross cash to the same payment's
// lines. Unattributed refunds leave the whole payment unresolved.
type ConfirmedRefund struct {
	ID               string
	GrossCents       int64
	LineGrossCents   map[string]int64
	AttributionKnown bool
}

const microEURPerCent int64 = 10_000
const maxPaidAllocationMonths = 240 // structural input bound, far beyond an annual invoice

// AllocatePaidMonths validates one confirmed payment, then apportions only the
// target family's retained, tax-exclusive cash to UTC months by exact overlap.
// Each slice rounds down; no rounding remainder or future slice is front-loaded.
func AllocatePaidMonths(payment ConfirmedPayment, productFamily string) (map[string]int64, error) {
	if !payment.CashConfirmed || !payment.RefundsKnown || !payment.DisputeResolved {
		return nil, ErrPaidBasisUnresolved
	}
	if payment.Mode == "" || payment.Provider == "" || payment.InvoiceID == "" || payment.PaymentID == "" ||
		payment.SubscriptionID == "" || payment.AccountID == "" || productFamily == "" || payment.Currency != "EUR" ||
		payment.ReceivedCents < 0 || len(payment.Lines) == 0 {
		return nil, ErrInvalidPaidReceipt
	}
	lines := make(map[string]PaidServiceLine, len(payment.Lines))
	var attributed int64
	for _, line := range payment.Lines {
		if line.ID == "" || line.ProductFamily == "" || !line.RetainedTaxKnown ||
			line.CashCents < 0 || line.RetainedTaxCents < 0 || !validPaidInterval(line.StartUTC, line.EndUTC) {
			return nil, ErrInvalidPaidReceipt
		}
		if _, exists := lines[line.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate line", ErrInvalidPaidReceipt)
		}
		if line.CashCents > payment.ReceivedCents-attributed {
			return nil, fmt.Errorf("%w: line cash exceeds payment", ErrInvalidPaidReceipt)
		}
		attributed += line.CashCents
		lines[line.ID] = line
	}
	// An unallocated positive balance could belong to the target family. Refuse
	// instead of treating a partially parsed mixed invoice as complete.
	if attributed != payment.ReceivedCents {
		return nil, fmt.Errorf("%w: unallocated payment cash", ErrInvalidPaidReceipt)
	}
	refunded := make(map[string]int64, len(lines))
	seenRefunds := make(map[string]bool, len(payment.Refunds))
	var refundTotal int64
	for _, refund := range payment.Refunds {
		if !refund.AttributionKnown {
			return nil, ErrPaidBasisUnresolved
		}
		if refund.ID == "" || seenRefunds[refund.ID] || refund.GrossCents < 0 || len(refund.LineGrossCents) == 0 ||
			refund.GrossCents > payment.ReceivedCents-refundTotal {
			return nil, ErrInvalidPaidReceipt
		}
		seenRefunds[refund.ID] = true
		var parts int64
		for lineID, cents := range refund.LineGrossCents {
			line, ok := lines[lineID]
			if !ok || cents < 0 || cents > refund.GrossCents-parts || cents > line.CashCents-refunded[lineID] {
				return nil, fmt.Errorf("%w: refund allocation", ErrInvalidPaidReceipt)
			}
			parts += cents
			refunded[lineID] += cents
		}
		if parts != refund.GrossCents {
			return nil, ErrPaidBasisUnresolved
		}
		refundTotal += refund.GrossCents
	}
	monthly := map[string]int64{}
	for _, line := range payment.Lines {
		retainedGross := line.CashCents - refunded[line.ID]
		if line.RetainedTaxCents > retainedGross {
			return nil, fmt.Errorf("%w: retained tax exceeds cash", ErrInvalidPaidReceipt)
		}
		if line.ProductFamily != productFamily {
			continue
		}
		netMicro := new(big.Int).Mul(big.NewInt(retainedGross-line.RetainedTaxCents), big.NewInt(microEURPerCent))
		if !netMicro.IsInt64() {
			return nil, fmt.Errorf("%w: cash overflow", ErrInvalidPaidReceipt)
		}
		if err := splitPaidLine(monthly, line.StartUTC, line.EndUTC, netMicro.Int64()); err != nil {
			return nil, err
		}
	}
	return monthly, nil
}

func validPaidInterval(start, end time.Time) bool {
	return !start.IsZero() && !end.IsZero() && start.Location() == time.UTC && end.Location() == time.UTC &&
		start.Nanosecond() == 0 && end.Nanosecond() == 0 && end.After(start) &&
		end.Sub(start) > 0 && end.Sub(start) <= maxPaidAllocationMonths*31*24*time.Hour
}

func splitPaidLine(monthly map[string]int64, start, end time.Time, netMicro int64) error {
	duration := end.Unix() - start.Unix()
	for at, months := start, 0; at.Before(end); months++ {
		if months >= maxPaidAllocationMonths {
			return fmt.Errorf("%w: service interval too long", ErrInvalidPaidReceipt)
		}
		next := time.Date(at.Year(), at.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		if next.After(end) {
			next = end
		}
		overlap := next.Unix() - at.Unix()
		part := new(big.Int).Mul(big.NewInt(netMicro), big.NewInt(overlap))
		part.Div(part, big.NewInt(duration))
		if !part.IsInt64() {
			return fmt.Errorf("%w: month overflow", ErrInvalidPaidReceipt)
		}
		period := fmt.Sprintf("%04d-%02d", at.Year(), at.Month())
		value := part.Int64()
		if value > math.MaxInt64-monthly[period] {
			return fmt.Errorf("%w: month total overflow", ErrInvalidPaidReceipt)
		}
		monthly[period] += value
		at = next
	}
	return nil
}
