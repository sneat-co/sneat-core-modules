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
	Balance int `json:"balance" firestore:"balance"`
	// CashIn is the monotonic gross total of REAL payment-provider top-ups for this
	// currency. It is credited ONLY by TopupUserWallet (external money paid in) —
	// never by internal credits (stake refunds, winnings, bonuses) — and is never
	// decremented. It is the ceiling for withdrawals: cumulative withdrawn (CashOut)
	// may never exceed CashIn (withdrawal float-integrity / AML, per user+currency).
	// Kept separate from Balance, which also reflects internal spend/credit.
	CashIn int `json:"cashIn,omitempty" firestore:"cashIn,omitempty"`
	// CashOut is the monotonic gross total withdrawn to an external destination for
	// this currency. Incremented ONLY by WithdrawFromUserWallet and RecordProviderOutflow,
	// never decremented. The withdrawal invariant is CashOut ≤ CashIn (enforced fail-closed
	// at requested withdraw; mandatory provider outflows are an exception and deduct in full,
	// raising CashOut beyond CashIn when receivables occur).
	CashOut int `json:"cashOut,omitempty" firestore:"cashOut,omitempty"`
	// Held is the sum of open holds against this item (scoped currencies only).
	Held int `json:"held,omitempty" firestore:"held,omitempty"`
	// OverdraftLimit is the validation bound: max(MaxOverdraft, -Balance) for registered
	// scopes; max(0, -Balance) on a plain key after a provider outflow takes it below zero.
	OverdraftLimit int `json:"overdraftLimit,omitempty" firestore:"overdraftLimit,omitempty"`
	// Seq is the monotonic number of moves applied to this item.
	Seq             int             `json:"seq,omitempty" firestore:"seq,omitempty"`
	LastTransaction LastTransaction `json:"lastTransaction" firestore:"lastTransaction"`
}

// Available is the spendable amount for this currency/scope: Balance − Held.
// Prevents integer underflow if Balance is negative and Held is large.
func (v WalletItem) Available() int {
	if v.Held <= 0 {
		return v.Balance
	}
	const minInt = -1 << (64 - 1)
	if v.Balance < minInt+v.Held {
		return minInt
	}
	return v.Balance - v.Held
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
	if v.Held < 0 {
		return validation.NewErrBadRequestFieldValue("held", "must be positive or zero")
	}
	if v.OverdraftLimit < 0 {
		return validation.NewErrBadRequestFieldValue("overdraftLimit", "must be positive or zero")
	}
	if v.Balance < -v.OverdraftLimit {
		if v.OverdraftLimit == 0 {
			return validation.NewErrBadRequestFieldValue("balance", "must be positive or zero")
		}
		return validation.NewErrBadRequestFieldValue("balance", fmt.Sprintf("exceeds overdraft limit %d", v.OverdraftLimit))
	}
	if v.CashIn < 0 {
		return validation.NewErrBadRequestFieldValue("cashIn", "must be positive or zero")
	}
	if v.CashOut < 0 {
		return validation.NewErrBadRequestFieldValue("cashOut", "must be positive or zero")
	}
	if v.Seq < 0 {
		return validation.NewErrBadRequestFieldValue("seq", "must be positive or zero")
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
		if IsGameCurrency(currency) {
			if value.Balance < 0 {
				return validation.NewErrBadRecordFieldValue("wallet."+currency, "balance must be positive or zero for game currency")
			}
			if value.OverdraftLimit != 0 {
				return validation.NewErrBadRecordFieldValue("wallet."+currency, "overdraft limit not allowed for game currency")
			}
			if value.Held != 0 {
				return validation.NewErrBadRecordFieldValue("wallet."+currency, "held not allowed for game currency")
			}
		}
		if err := value.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("wallet."+currency, err.Error())
		}
	}
	return nil
}

func validateCurrencyCode(currency string) error {
	if IsGameCurrency(currency) {
		return nil // game currencies are intentionally non-ISO (see IsGameCurrency)
	}
	if IsScopedCurrency(currency) {
		return nil // syntactic scoped currencies are accepted (see IsScopedCurrency)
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
