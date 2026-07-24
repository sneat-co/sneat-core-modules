package facade4wallet

import (
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// A game currency (coins) must be rejected by every real-money seam: it can't be
// bought (top-up), cashed out (withdraw), or recorded as a direct payment. Only
// internal Credit/Spend accept it (covered by the move tests / gameplay).

func TestTopupUserWalletRequest_RejectsGameCurrency(t *testing.T) {
	req := TopupUserWalletRequest{Currency: dbo4wallet.GameCoinCurrency, Amount: 100, PaymentProviderChargeID: "ch_1"}
	if err := req.Validate(); err == nil {
		t.Fatal("TopupUserWalletRequest.Validate() accepted a game currency (coin must be non-purchasable)")
	}
}

func TestDirectPaymentRequest_RejectsGameCurrency(t *testing.T) {
	req := DirectPaymentRequest{Operation: "donation", Currency: dbo4wallet.GameCoinCurrency, Amount: 100, AppPlatform: "telegram", AppID: "SneatBot"}
	if err := req.Validate(); err == nil {
		t.Fatal("DirectPaymentRequest.Validate() accepted a game currency")
	}
}

func TestWithdrawFromUserWallet_RejectsGameCurrency(t *testing.T) {
	// The guard returns before touching the context, so a nil ctx is fine here.
	_, err := WithdrawFromUserWallet(nil, WalletMoveRequest{Currency: dbo4wallet.GameCoinCurrency, Amount: 1, IdempotencyKey: "k"})
	if !errors.Is(err, dbo4wallet.ErrGameCurrencyNotAllowed) {
		t.Fatalf("WithdrawFromUserWallet(coin) err = %v, want ErrGameCurrencyNotAllowed", err)
	}
}

// Real currencies still pass request validation (the guard is game-currency-only).
func TestTopupUserWalletRequest_AllowsRealCurrency(t *testing.T) {
	req := TopupUserWalletRequest{Currency: dbo4wallet.TelegramStarsCurrency, Amount: 100, PaymentProviderChargeID: "ch_1"}
	if err := req.Validate(); err != nil {
		t.Fatalf("TopupUserWalletRequest.Validate() rejected a real currency: %v", err)
	}
}
