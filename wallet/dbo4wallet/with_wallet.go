package dbo4wallet

import (
	"errors"
	"fmt"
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
)

// ErrGameCurrencyNotAllowed is returned when a real-money operation (top-up,
// withdrawal, direct payment, or a payment-rail settlement) is attempted on a
// game currency. Game currencies move ONLY via internal CreditUserWallet
// (grants, winnings) and SpendFromUserWallet (stakes, losses); they are never
// bought, cashed out, or converted.
var ErrGameCurrencyNotAllowed = errors.New("operation not allowed for a game currency")

// IsGameCurrency reports whether currency is an internal game currency (free,
// non-purchasable, non-cashable) rather than a real-money currency (EUR,
// Telegram Stars). Every caller that moves real money MUST reject game
// currencies.
func IsGameCurrency(currency string) bool {
	switch currency {
	case GameCoinCurrency, TestXTRCurrency:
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
	// PromoAmount is the sum of Promos[].Remaining: promo money the user can
	// still spend. It is NEVER part of Balance, so VAT, withdrawal and
	// refund-to-card logic, which read only Balance/CashIn/CashOut, cannot touch
	// it (owner, 2026-11-16: "2 separate numbers"). Validate enforces the sum.
	PromoAmount int `json:"promoAmount,omitempty" firestore:"promoAmount,omitempty"`
	// Promos is the bounded list of promo credits in this currency
	// (MaxPromoCreditsPerCurrency). Purchases use them first, soonest expiry
	// first; they are never withdrawable and never refunded to a card.
	Promos []PromoCredit `json:"promos,omitempty" firestore:"promos,omitempty"`

	// Balance is the PAID balance: top-ups and internal credits, never promo money.
	Balance int `json:"balance" firestore:"balance"`
	// CashIn is the monotonic gross total of REAL payment-provider top-ups for this
	// currency. It is credited ONLY by TopupUserWallet (external money paid in) —
	// never by internal credits (stake refunds, winnings, bonuses) — and is never
	// decremented. It is the ceiling for withdrawals: cumulative withdrawn (CashOut)
	// may never exceed CashIn (withdrawal float-integrity / AML, per user+currency).
	// Kept separate from Balance, which also reflects internal spend/credit.
	CashIn int `json:"cashIn,omitempty" firestore:"cashIn,omitempty"`
	// CashOut is the monotonic gross total withdrawn to an external destination for
	// this currency. Incremented ONLY by WithdrawFromUserWallet, never decremented.
	// The withdrawal invariant is CashOut ≤ CashIn (enforced fail-closed at withdraw).
	CashOut         int             `json:"cashOut,omitempty" firestore:"cashOut,omitempty"`
	LastTransaction LastTransaction `json:"lastTransaction" firestore:"lastTransaction"`
}

// WithdrawableCents is the amount still withdrawable for this currency: paid-in
// cash not yet withdrawn (CashIn − CashOut), floored at zero. The actual withdraw
// is further capped by the spendable Balance.
func (v WalletItem) WithdrawableCents() int {
	if w := v.CashIn - v.CashOut; w > 0 {
		return w
	}
	return 0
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
	return v.LastTransaction.Validate()
}

func (w WithWallet) GetBalance(currency string) int {
	return w.Wallet[currency].Balance
}

func (w WithWallet) Validate() error {
	for currency, value := range w.Wallet {
		if err := validateCurrencyCode(currency); err != nil {
			return validation.NewErrBadRecordFieldValue("wallet", err.Error())
		}
		if err := value.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("wallet."+currency, err.Error())
		}
		if len(value.Promos) > 0 && value.Promos[0].Currency != currency {
			return validation.NewErrBadRecordFieldValue("wallet."+currency+".promos", "currency differs from the wallet key: "+value.Promos[0].Currency)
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
