package facade4wallet

import (
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// Internal currencies must be rejected by every real-money seam: they can't be
// bought (top-up), cashed out (withdraw), or recorded as a direct payment. Only
// internal Credit/Spend accept them (covered by the move tests / gameplay).

func TestTopupUserWalletRequest_RejectsInternalCurrencies(t *testing.T) {
	for _, currency := range []string{dbo4wallet.GameCoinCurrency, dbo4wallet.TestXTRCurrency} {
		req := TopupUserWalletRequest{Product: "sneat", Currency: currency, Amount: 100, PaymentProviderChargeID: "ch_1"}
		if err := req.Validate(); err == nil {
			t.Fatalf("TopupUserWalletRequest.Validate() accepted %s (must be non-purchasable)", currency)
		}
	}
}

func TestDirectPaymentRequest_RejectsInternalCurrencies(t *testing.T) {
	for _, currency := range []string{dbo4wallet.GameCoinCurrency, dbo4wallet.TestXTRCurrency} {
		req := DirectPaymentRequest{Operation: "donation", Currency: currency, Amount: 100, AppPlatform: "telegram", AppID: "SneatBot"}
		if err := req.Validate(); err == nil {
			t.Fatalf("DirectPaymentRequest.Validate() accepted %s", currency)
		}
	}
}

func TestWithdrawFromUserWallet_RejectsInternalCurrencies(t *testing.T) {
	// The guard returns before touching the context, so a nil ctx is fine here.
	for _, currency := range []string{dbo4wallet.GameCoinCurrency, dbo4wallet.TestXTRCurrency} {
		_, err := WithdrawFromUserWallet(nil, WalletMoveRequest{Product: "sneat", Currency: currency, Amount: 1, IdempotencyKey: "k"})
		if !errors.Is(err, dbo4wallet.ErrGameCurrencyNotAllowed) {
			t.Fatalf("WithdrawFromUserWallet(%s) err = %v, want ErrGameCurrencyNotAllowed", currency, err)
		}
	}
}

// Telegram Stars remain a real payment currency: TEST_XTR must never reclassify
// the existing XTR balance or its successful-payment reconciliation path.
func TestTelegramStarsXTR_RemainsRealMoneyCurrency(t *testing.T) {
	if dbo4wallet.IsGameCurrency(dbo4wallet.TelegramStarsCurrency) {
		t.Fatal("XTR was classified as game currency")
	}
	req := TopupUserWalletRequest{Product: "sneat", Currency: dbo4wallet.TelegramStarsCurrency, Amount: 100, PaymentProviderChargeID: "ch_1"}
	if err := req.Validate(); err != nil {
		t.Fatalf("TopupUserWalletRequest.Validate() rejected real XTR: %v", err)
	}
}
