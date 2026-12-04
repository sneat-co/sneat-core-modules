package dbo4wallet

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/strongo/validation"
)

const EUR = "EUR"
const USD = "USD"
const TelegramStarsCurrency = "XTR"

const (
	// GameCoinCurrency ("coins") is a free, non-purchasable, non-cashable in-game
	// currency. It is deliberately NOT a 3-letter ISO code so it can never be
	// mistaken for real money (EUR / Telegram Stars), and it is hard-excluded from
	// every real-money seam — see IsGameCurrency and the guards in facade4wallet.
	GameCoinCurrency = "COIN"

	// TestXTRCurrency is an isolated, free commitment-test currency. It is not
	// Telegram Stars despite its display-compatible unit: TEST_XTR can move only
	// through internal wallet credits and spends, never through a payment rail,
	// top-up, withdrawal, or direct-payment settlement. Real Telegram Stars remain
	// TelegramStarsCurrency (XTR) and are deliberately not classified as game money.
	TestXTRCurrency = "TEST_XTR"

	// BonusCurrency is a product's non-cash bonus credit (founder, 2026-12-04:
	// 1dollar.spot keeps paid credits in onedollarspot:USD and bonus credits in
	// onedollarspot:BONUS). Any product may register it in its scope. Like COIN
	// and TEST_XTR it moves only through internal wallet credits and spends: it
	// is never bought, topped up, withdrawn, paid out, earned or settled through
	// a payment rail. COIN stays reserved for the games product.
	BonusCurrency = "BONUS"
)

// ErrGameCurrencyNotAllowed is returned when a real-money operation (top-up,
// withdrawal, direct payment, or a payment-rail settlement) is attempted on a
// game currency. Game currencies move ONLY via internal CreditUserWallet
// (grants, winnings) and SpendFromUserWallet (stakes, losses); they are never
// bought, cashed out, or converted.
var ErrGameCurrencyNotAllowed = errors.New("operation not allowed for a game currency")

// IsGameCurrency reports whether currency is an internal non-cash currency
// (game coins, test stars, product bonus credits: free, non-purchasable,
// non-cashable) rather than a real-money currency (EUR,
// Telegram Stars). Every caller that moves real money MUST reject game
// currencies.
func IsGameCurrency(currency string) bool {
	switch currency {
	case GameCoinCurrency, TestXTRCurrency, BonusCurrency:
		return true
	default:
		return false
	}
}

type WithWallet struct {
	Wallet map[string]WalletItem `json:"wallet,omitempty" firestore:"wallet,omitempty"`
}

type LastTransaction struct {
	MessengerChargeID       string `json:"messengerChargeID,omitempty" firestore:"messengerChargeID,omitempty"`
	ProviderPaymentChargeID string `json:"providerPaymentChargeID,omitempty" firestore:"providerPaymentChargeID,omitempty"`
}

func (v LastTransaction) Validate() error {
	if v.MessengerChargeID != "" && strings.TrimSpace(v.MessengerChargeID) != v.MessengerChargeID {
		return validation.NewErrBadRecordFieldValue("messengerChargeID", "has leading or trailing spaces")
	}
	if v.ProviderPaymentChargeID != "" && strings.TrimSpace(v.ProviderPaymentChargeID) != v.ProviderPaymentChargeID {
		return validation.NewErrBadRecordFieldValue("providerPaymentChargeID", "has leading or trailing spaces")
	}
	return nil
}

type WalletItem struct {
	// PromoAmount is the sum of Promos[].Remaining. Expired credits are pruned
	// on promo writes (between writes, spendable promo is filtered by
	// PromoCredit.IsSpendableAt / SplitPurchase). It is NEVER part of Balance,
	// so VAT, withdrawal and refund-to-card logic, which read only
	// Balance/CashIn/CashOut, cannot touch it (owner, 2026-11-16: "2 separate
	// numbers"). Validate enforces the sum.
	PromoAmount int `json:"promoAmount,omitempty" firestore:"promoAmount,omitempty"`
	// Promos is the bounded list of promo credits in this currency
	// (MaxPromoCreditsPerCurrency). Purchases use them first, soonest expiry
	// first; they are never withdrawable and never refunded to a card.
	Promos []PromoCredit `json:"promos,omitempty" firestore:"promos,omitempty"`

	// Balance is the PAID balance: top-ups and internal credits, never promo money.
	Balance int `json:"balance" firestore:"balance"`
	// Gross provider inflows include top-ups and matched external reversals.
	CashIn int `json:"cashIn,omitempty" firestore:"cashIn,omitempty"`
	// Gross provider outflows include top-up withdrawals and service-payment refunds.
	CashOut int `json:"cashOut,omitempty" firestore:"cashOut,omitempty"`
	// ServiceNetOutMinor tracks service-backed outflows net of their matched reversals.
	ServiceNetOutMinor int `json:"serviceNetOutMinor,omitempty" firestore:"serviceNetOutMinor,omitempty"`
	// Held is the sum of this currency's earnings still in their hold. It is not
	// part of Balance: held money is neither spendable nor withdrawable
	// (owner, 2026-11-16: a held amount per currency plus one record per earning).
	Held int `json:"held,omitempty" firestore:"held,omitempty"`
	// EarnedIn is the monotonic total of released earnings for this currency.
	// Like CashIn it is never decremented; together they are the withdrawal
	// ceiling (owner, 2026-11-16, "Top-ups + released"). Internal credits
	// (bonuses, winnings, promotions) raise neither.
	EarnedIn        int             `json:"earnedIn,omitempty" firestore:"earnedIn,omitempty"`
	LastTransaction LastTransaction `json:"lastTransaction" firestore:"lastTransaction"`
}

// WithdrawableCents returns the remaining top-up withdrawal capacity, before
// the balance cap: CashIn + EarnedIn − (CashOut − ServiceNetOutMinor), floored
// at zero (owner, 2026-11-27: top-ups plus released earnings, less top-up
// outflows). It fails closed to zero on any invalid or overflowing total.
func (v WalletItem) WithdrawableCents() int {
	if v.CashIn < 0 || v.EarnedIn < 0 || v.ServiceNetOutMinor < 0 || v.ServiceNetOutMinor > v.CashOut {
		return 0
	}
	if v.CashIn > math.MaxInt-v.EarnedIn {
		return 0
	}
	return max(0, v.CashIn+v.EarnedIn-(v.CashOut-v.ServiceNetOutMinor))
}

func (v *WalletItem) Validate() error {
	if err := validatePromoCredits(v.PromoAmount, v.Promos); err != nil {
		return err
	}

	if v.Balance < 0 {
		return validation.NewErrBadRequestFieldValue("balance", "must be positive or zero")
	}
	if v.CashIn < 0 {
		return validation.NewErrBadRequestFieldValue("cashIn", "must be positive or zero")
	}
	if v.CashOut < 0 {
		return validation.NewErrBadRequestFieldValue("cashOut", "must be positive or zero")
	}
	if v.ServiceNetOutMinor < 0 || v.ServiceNetOutMinor > v.CashOut {
		return validation.NewErrBadRequestFieldValue("serviceNetOutMinor", "must be between zero and gross cash out")
	}
	if v.Held < 0 {
		return validation.NewErrBadRequestFieldValue("held", "must be positive or zero")
	}
	if v.EarnedIn < 0 {
		return validation.NewErrBadRequestFieldValue("earnedIn", "must be positive or zero")
	}
	return v.LastTransaction.Validate()
}

func (w WithWallet) Validate() error {
	for key, value := range w.Wallet {
		product, currency, ok := ParseScopedCurrency(key)
		if !ok {
			return validation.NewErrBadRecordFieldValue("wallet", "wallet key must be {product}:{CUR}: "+key)
		}
		if _, err := registeredScope(product, currency); err != nil {
			return validation.NewErrBadRecordFieldValue("wallet", err.Error())
		}
		// registeredScope guarantees a currency that RegisterScope validated.
		if err := value.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("wallet."+key, err.Error())
		}
		if len(value.Promos) > 0 && value.Promos[0].Currency != currency {
			return validation.NewErrBadRecordFieldValue("wallet."+key+".promos", "currency differs from the wallet key: "+value.Promos[0].Currency)
		}
	}
	return nil
}

func validateCurrencyCode(currency string) error {
	if IsGameCurrency(currency) {
		return nil // game currencies are intentionally non-ISO (see IsGameCurrency)
	}
	switch len(currency) {
	case 3:
		break // OK
	case 0:
		return errors.New("empty currency code")
	default:
		return fmt.Errorf("invalid currency '%s': expected to be 3 characters long", currency)
	}
	if strings.ToUpper(currency) != currency {
		return fmt.Errorf("invalid currency '%s': expected to be 3 characters long in UPPER case", currency)
	}
	switch currency {
	case TelegramStarsCurrency, EUR, USD: // Supported currencies
	default:
		return fmt.Errorf("unsuppported currency: %s", currency)
	}
	return nil
}
