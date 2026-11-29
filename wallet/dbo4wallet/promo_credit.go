package dbo4wallet

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/strongo/validation"
)

// Promo credits (owner, 2026-11-16, "promo vouchers"): gifted money a user can
// spend on any Sneat product but never withdraw or get back to a card. They sit
// in the SAME wallet item as the paid balance, as a bounded list, and their sum
// of Remaining is kept as WalletItem.PromoAmount — a number separate from
// Balance, so VAT, withdrawal and refund-to-card logic, which read only the paid
// figures (Balance, CashIn, CashOut), can never touch promo money by accident.

// MaxPromoCreditsPerCurrency bounds the list embedded in the user record
// (1 MB document budget: one credit is about 200 bytes). Expired credits are
// pruned on wallet promo writes, freeing slots once their expiry has passed;
// fully redeemed credits with no expiry still hold a slot (so a future
// purchase cancel can still restore them).
const MaxPromoCreditsPerCurrency = 50

// MaxPromoCreditIDLength bounds a credit ID (it is the grant's idempotency key).
const MaxPromoCreditIDLength = 128

// MaxPromoSourceIDLength bounds the ID of the invite, promotion or operator.
const MaxPromoSourceIDLength = 128

// PromoSourceKind says where a promo credit came from.
type PromoSourceKind string

const (
	PromoSourceInvite    PromoSourceKind = "invite"    // an Invitus invite carrying a gift
	PromoSourcePromotion PromoSourceKind = "promotion" // a product promotion
	PromoSourceOperator  PromoSourceKind = "operator"  // granted by hand by an operator
)

// PromoSource names the invite, promotion or operator that granted a credit.
type PromoSource struct {
	Kind PromoSourceKind `json:"kind" firestore:"kind"`
	ID   string          `json:"id" firestore:"id"`
}

func (v PromoSource) Validate() error {
	switch v.Kind {
	case PromoSourceInvite, PromoSourcePromotion, PromoSourceOperator:
	case "":
		return validation.NewErrRecordIsMissingRequiredField("kind")
	default:
		return validation.NewErrBadRecordFieldValue("kind", "unknown value: "+string(v.Kind))
	}
	if err := validateBoundedID(v.ID, MaxPromoSourceIDLength); err != nil {
		return validation.NewErrBadRecordFieldValue("id", err.Error())
	}
	return nil
}

// PromoCredit is one gifted amount. Amount = Redeemed + Remaining always holds;
// keeping both lets a list be sorted by either (owner, 2026-11-16).
type PromoCredit struct {
	ID        string      `json:"id" firestore:"id"`
	Amount    int         `json:"amount" firestore:"amount"`
	Redeemed  int         `json:"redeemed" firestore:"redeemed"`
	Remaining int         `json:"remaining" firestore:"remaining"`
	Currency  string      `json:"currency" firestore:"currency"`
	Source    PromoSource `json:"source" firestore:"source"`
	GrantedAt time.Time   `json:"grantedAt" firestore:"grantedAt"`
	ExpiresAt *time.Time  `json:"expiresAt,omitempty" firestore:"expiresAt,omitempty"`
}

func (v PromoCredit) Validate() error {
	if err := validateBoundedID(v.ID, MaxPromoCreditIDLength); err != nil {
		return validation.NewErrBadRecordFieldValue("id", err.Error())
	}
	if v.Amount <= 0 {
		return validation.NewErrBadRecordFieldValue("amount", "must be positive")
	}
	if v.Redeemed < 0 {
		return validation.NewErrBadRecordFieldValue("redeemed", "must be positive or zero")
	}
	if v.Remaining < 0 {
		return validation.NewErrBadRecordFieldValue("remaining", "must be positive or zero")
	}
	if v.Redeemed > v.Amount || v.Amount-v.Redeemed != v.Remaining {
		return validation.NewErrBadRecordFieldValue("amount",
			fmt.Sprintf("must equal redeemed + remaining: %d != %d + %d", v.Amount, v.Redeemed, v.Remaining))
	}
	if err := validatePromoCurrency(v.Currency); err != nil {
		return validation.NewErrBadRecordFieldValue("currency", err.Error())
	}
	if err := v.Source.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("source", err.Error())
	}
	if v.GrantedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("grantedAt")
	}
	if v.ExpiresAt != nil && !v.ExpiresAt.After(v.GrantedAt) {
		return validation.NewErrBadRecordFieldValue("expiresAt", "must be after grantedAt")
	}
	return nil
}

// IsSpendableAt reports whether the credit can pay for a purchase at now: it has
// money left and has not expired.
func (v PromoCredit) IsSpendableAt(now time.Time) bool {
	return v.Remaining > 0 && (v.ExpiresAt == nil || now.Before(*v.ExpiresAt))
}

// validatePromoCurrency allows only real-money currencies: a game currency is
// free already, so a promo credit in it is meaningless.
func validatePromoCurrency(currency string) error {
	if IsGameCurrency(currency) {
		return fmt.Errorf("%w: %s", ErrGameCurrencyNotAllowed, currency)
	}
	return validateCurrencyCode(currency)
}

// validatePromoCredits checks a wallet item's list and its PromoAmount total.
func validatePromoCredits(promoAmount int, credits []PromoCredit) error {
	if promoAmount < 0 {
		return validation.NewErrBadRecordFieldValue("promoAmount", "must be positive or zero")
	}
	if len(credits) > MaxPromoCreditsPerCurrency {
		return validation.NewErrBadRecordFieldValue("promos",
			fmt.Sprintf("at most %d promo credits per currency, got %d", MaxPromoCreditsPerCurrency, len(credits)))
	}
	sum := 0
	for i, c := range credits {
		if err := c.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("promos[%d]", i), err.Error())
		}
		if c.Currency != credits[0].Currency {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("promos[%d].currency", i), "differs from promos[0]")
		}
		for _, prev := range credits[:i] {
			if prev.ID == c.ID {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("promos[%d].id", i), "duplicate: "+c.ID)
			}
		}
		if sum > math.MaxInt-c.Remaining {
			return validation.NewErrBadRecordFieldValue("promoAmount", "sum of promos[].remaining overflows")
		}
		sum += c.Remaining
	}
	if sum != promoAmount {
		return validation.NewErrBadRecordFieldValue("promoAmount",
			fmt.Sprintf("must equal the sum of promos[].remaining: %d != %d", promoAmount, sum))
	}
	return nil
}

// PromoSortField is a field a promo credit list can be sorted by for display or
// reports (owner, 2026-11-16: "sort by either redeemed or remaining").
type PromoSortField string

const (
	PromoSortByRedeemed  PromoSortField = "redeemed"
	PromoSortByRemaining PromoSortField = "remaining"
)

// SortedPromoCredits returns a sorted copy of credits by the field, ascending
// or descending. Ties keep grant order (oldest first), then ID. It does not
// change the stored order.
func SortedPromoCredits(credits []PromoCredit, by PromoSortField, descending bool) ([]PromoCredit, error) {
	var value func(PromoCredit) int
	switch by {
	case PromoSortByRedeemed:
		value = func(c PromoCredit) int { return c.Redeemed }
	case PromoSortByRemaining:
		value = func(c PromoCredit) int { return c.Remaining }
	default:
		return nil, validation.NewErrBadRequestFieldValue("sortBy", "unknown value: "+string(by))
	}
	sorted := slices.Clone(credits)
	slices.SortStableFunc(sorted, func(a, b PromoCredit) int {
		c := cmp.Compare(value(a), value(b))
		if descending {
			c = -c
		}
		if c != 0 {
			return c
		}
		return compareGrantOrder(a, b)
	})
	return sorted, nil
}

// PromoSpendOrder returns the indexes of the credits spendable at now, in the
// order a purchase uses them: soonest expiry first, credits without expiry
// last; ties by grant time, then ID.
func PromoSpendOrder(credits []PromoCredit, now time.Time) []int {
	order := make([]int, 0, len(credits))
	for i, c := range credits {
		if c.IsSpendableAt(now) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int {
		a, b := credits[i], credits[j]
		if c := cmp.Compare(neverExpires(a), neverExpires(b)); c != 0 {
			return c // a credit with an expiry goes before one without
		}
		if a.ExpiresAt != nil { // both have one
			if c := a.ExpiresAt.Compare(*b.ExpiresAt); c != 0 {
				return c
			}
		}
		return compareGrantOrder(a, b)
	})
	return order
}

// neverExpires is 1 for a credit without an expiry, else 0 (a sort key).
func neverExpires(c PromoCredit) int {
	if c.ExpiresAt == nil {
		return 1
	}
	return 0
}

func compareGrantOrder(a, b PromoCredit) int {
	if c := a.GrantedAt.Compare(b.GrantedAt); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// PromoUse records how much of one promo credit a purchase used, so a cancel
// can put it back onto the same credit, and accounting can see the discount.
type PromoUse struct {
	CreditID string `json:"creditID" firestore:"creditID"`
	Amount   int    `json:"amount" firestore:"amount"`
}

func (v PromoUse) Validate() error {
	if err := validateBoundedID(v.CreditID, MaxPromoCreditIDLength); err != nil {
		return validation.NewErrBadRecordFieldValue("creditID", err.Error())
	}
	if v.Amount <= 0 {
		return validation.NewErrBadRecordFieldValue("amount", "must be positive")
	}
	return nil
}

// ValidatePromoUses checks a list of uses and returns their total.
func ValidatePromoUses(uses []PromoUse) (total int, err error) {
	if len(uses) > MaxPromoCreditsPerCurrency {
		return 0, validation.NewErrBadRecordFieldValue("promoUses",
			fmt.Sprintf("at most %d uses, got %d", MaxPromoCreditsPerCurrency, len(uses)))
	}
	for i, u := range uses {
		if err = u.Validate(); err != nil {
			return 0, validation.NewErrBadRecordFieldValue(fmt.Sprintf("promoUses[%d]", i), err.Error())
		}
		if total > math.MaxInt-u.Amount {
			return 0, validation.NewErrBadRecordFieldValue("promoUses", "total overflows")
		}
		total += u.Amount
	}
	return total, nil
}

// WalletPurchaseKind marks a purchase record in the wallet idempotency index.
const WalletPurchaseKind = "purchase"

// WalletPurchaseDbo is the durable record of one wallet purchase, stored under
// the purchase's idempotency key (users/{userID}/ext/wallet/walletIdempotencyKeys/{key}).
// It dedups the purchase and is what a cancel reads to put each part back: the
// promo part onto the same credits, the paid part onto the balance.
type WalletPurchaseDbo struct {
	CreatedAt time.Time `json:"createdAt" firestore:"createdAt"`
	Kind      string    `json:"kind" firestore:"kind"` // WalletPurchaseKind
	Operation string    `json:"operation,omitempty" firestore:"operation,omitempty"`
	Currency  string    `json:"currency" firestore:"currency"`
	// Product names the product wallet the purchase was paid from; required
	// for new purchases (an old record may have none). A cancel restores into the same wallet.
	Product       string     `json:"product,omitempty" firestore:"product,omitempty"`
	Amount        int        `json:"amount" firestore:"amount"` // the price: PaidAmount + PromoAmount
	PaidAmount    int        `json:"paidAmount" firestore:"paidAmount"`
	PromoAmount   int        `json:"promoAmount" firestore:"promoAmount"`
	PromoUses     []PromoUse `json:"promoUses,omitempty" firestore:"promoUses,omitempty"`
	TransactionID string     `json:"transactionID" firestore:"transactionID"`
	CancelledAt   *time.Time `json:"cancelledAt,omitempty" firestore:"cancelledAt,omitempty"`
}

func (v *WalletPurchaseDbo) Validate() error {
	if v.CreatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("createdAt")
	}
	if v.Kind != WalletPurchaseKind {
		return validation.NewErrBadRecordFieldValue("kind", "expected "+WalletPurchaseKind+", got "+v.Kind)
	}
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if err := validateOptionalProduct(v.Product); err != nil {
		return err
	}
	if v.Amount <= 0 {
		return validation.NewErrBadRecordFieldValue("amount", "must be positive")
	}
	if v.PaidAmount < 0 || v.PromoAmount < 0 {
		return validation.NewErrBadRecordFieldValue("paidAmount|promoAmount", "must be positive or zero")
	}
	if v.PaidAmount > v.Amount || v.Amount-v.PaidAmount != v.PromoAmount {
		return validation.NewErrBadRecordFieldValue("amount", "must equal paidAmount + promoAmount")
	}
	total, err := ValidatePromoUses(v.PromoUses)
	if err != nil {
		return err
	}
	if total != v.PromoAmount {
		return validation.NewErrBadRecordFieldValue("promoUses", "total must equal promoAmount")
	}
	if v.TransactionID == "" {
		return validation.NewErrRecordIsMissingRequiredField("transactionID")
	}
	if v.CancelledAt != nil {
		if v.CancelledAt.IsZero() {
			return validation.NewErrBadRecordFieldValue("cancelledAt", "must not be zero")
		}
		if v.CancelledAt.Before(v.CreatedAt) {
			return validation.NewErrBadRecordFieldValue("cancelledAt", "is before createdAt")
		}
	}
	return nil
}
