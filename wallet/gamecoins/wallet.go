package gamecoins

import "context"

// Wallet is the coin-ledger port of the Sneat games, backed by this package.
//
// Each game backend declares its own structurally identical CoinWallet
// interface (EnsureDailyAllowance, Balance, Stake, Award) so it depends on no
// host package. Wallet satisfies all of them, so a game's bot adapter can pass
// gamecoins.Wallet{} wherever that interface is expected instead of each host
// writing the same four-method adapter.
type Wallet struct{}

// EnsureDailyAllowance grants userID their free coins. See EnsureDailyAllowance.
func (Wallet) EnsureDailyAllowance(ctx context.Context, userID string) error {
	return EnsureDailyAllowance(ctx, userID)
}

// Balance returns userID's coin balance. See Balance.
func (Wallet) Balance(ctx context.Context, userID string) (int, error) {
	return Balance(ctx, userID)
}

// Stake debits amount coins from userID, idempotent by idemKey. See Stake.
func (Wallet) Stake(ctx context.Context, userID string, amount int, idemKey string) error {
	return Stake(ctx, userID, amount, idemKey)
}

// Award credits amount coins to userID, idempotent by idemKey. See Award.
func (Wallet) Award(ctx context.Context, userID string, amount int, idemKey string) error {
	return Award(ctx, userID, amount, idemKey)
}
