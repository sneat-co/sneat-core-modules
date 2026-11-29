// Package gamecoins is the shared, free, non-cashable game-currency ("coins")
// service for the Sneat games (GreedGame, Bidding Tic-Tac-Toe, …).
//
// Coins are a game currency on the shared Sneat wallet
// (dbo4wallet.GameCoinCurrency). The wallet facade hard-walls that currency from
// every real-money seam — coins can never be bought, cashed out, or converted —
// so this service only ever GRANTS coins (free, on game entry), STAKES them
// (a buy-in or a bid), and AWARDS them (a win). All moves are idempotent by an
// IdempotencyKey via the wallet's durable key index, so a replay never
// double-moves value.
//
// It lives beside the wallet (in sneat-core-modules), not in the sneat-go host,
// because it is a thin service over the wallet facade with no host dependency.
package gamecoins

import (
	"context"
	"errors"
	"time"

	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// Currency is the wallet currency code coins are ledgered under.
const Currency = dbo4wallet.GameCoinCurrency

// Product is the wallet product coins live in: one games:COIN pile for all games.
const Product = dbo4wallet.ProductGames

// Free grant amounts. Coins are non-purchasable, so these are the only way in.
const (
	// StarterGrant is granted once, the first time a user enters a game.
	StarterGrant = 500
	// DailyGrant is granted once per UTC day, on game entry.
	DailyGrant = 100
)

// now is the clock (overridable in tests).
var now = time.Now

// AllowanceClaim reports which additive grants were applied by one call to
// ClaimDailyAllowance. A false field means that durable wallet idempotency
// already recorded that grant; it is not an error and no coins moved twice.
type AllowanceClaim struct {
	StarterGranted bool
	DailyGranted   bool
}

// GrantedCoins returns the total number of coins newly credited by this claim.
func (v AllowanceClaim) GrantedCoins() int {
	var amount int
	if v.StarterGranted {
		amount += StarterGrant
	}
	if v.DailyGranted {
		amount += DailyGrant
	}
	return amount
}

// creditFn / spendFn are seams over the wallet facade (overridable in tests).
var (
	creditFn = func(ctx context.Context, userID string, req facade4wallet.WalletMoveRequest) error {
		_, err := facade4wallet.CreditUserWallet(facade.NewContextWithUserID(ctx, userID), req)
		return err
	}
	spendFn = func(ctx context.Context, userID string, req facade4wallet.WalletMoveRequest) error {
		_, err := facade4wallet.SpendFromUserWallet(facade.NewContextWithUserID(ctx, userID), req)
		return err
	}
)

// EnsureDailyAllowance grants a player their free coins on entering a game: a
// one-time StarterGrant plus a DailyGrant once per UTC day. Both are idempotent
// (keyed per user / per user+day), so it is safe — and intended — to call on
// every game entry; a player who already has today's allowance gets nothing more.
func EnsureDailyAllowance(ctx context.Context, userID string) error {
	_, err := ClaimDailyAllowance(ctx, userID)
	return err
}

// ClaimDailyAllowance applies the same additive grants as
// EnsureDailyAllowance, but also reports whether this call newly credited the
// one-time starter grant and today's UTC daily grant. The outcome lets a games
// card distinguish a fresh loyalty reward from a same-day reopen without a
// separate, racy "has claimed?" read.
//
// Both credits use the wallet's durable idempotency-key index. Calling this
// concurrently, retrying after a timeout, or reopening the card later that day
// cannot credit either grant twice.
func ClaimDailyAllowance(ctx context.Context, userID string) (claim AllowanceClaim, err error) {
	return claimDailyAllowanceAt(ctx, userID, now())
}

func claimDailyAllowanceAt(ctx context.Context, userID string, at time.Time) (claim AllowanceClaim, err error) {
	if claim.StarterGranted, err = doCreditWithOutcome(
		ctx,
		userID,
		StarterGrant,
		starterKey(userID),
		"coin_starter_grant",
	); err != nil {
		return claim, err
	}
	claim.DailyGranted, err = doCreditWithOutcome(
		ctx,
		userID,
		DailyGrant,
		dailyKey(userID, dayAt(at)),
		"coin_daily_grant",
	)
	return claim, err
}

// Stake debits amount coins from a player (a buy-in or a bid), idempotent by
// idemKey. It returns facade4wallet.ErrInsufficientFunds when the player has too
// few coins.
func Stake(ctx context.Context, userID string, amount int, idemKey string) error {
	return idemOK(spendFn(ctx, userID, moveReq(amount, idemKey, "coin_stake")))
}

// Award credits amount coins to a player (a win / payout), idempotent by idemKey.
func Award(ctx context.Context, userID string, amount int, idemKey string) error {
	return doCredit(ctx, userID, amount, idemKey, "coin_award")
}

// Balance returns a player's current coin balance.
func Balance(ctx context.Context, userID string) (int, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return 0, err
	}
	user, err := dal4userus.GetUserByID(ctx, db, userID)
	if err != nil {
		return 0, err
	}
	return user.Data.GetProductBalance(Product, Currency), nil
}

func doCredit(ctx context.Context, userID string, amount int, idemKey, op string) error {
	_, err := doCreditWithOutcome(ctx, userID, amount, idemKey, op)
	return err
}

func doCreditWithOutcome(ctx context.Context, userID string, amount int, idemKey, op string) (granted bool, err error) {
	err = creditFn(ctx, userID, moveReq(amount, idemKey, op))
	if errors.Is(err, facade4wallet.ErrAlreadyProcessed) {
		return false, nil
	}
	return err == nil, err
}

func moveReq(amount int, idemKey, op string) facade4wallet.WalletMoveRequest {
	return facade4wallet.WalletMoveRequest{
		Product:        Product,
		Currency:       Currency,
		Amount:         amount,
		IdempotencyKey: idemKey,
		Operation:      op,
	}
}

// idemOK maps the wallet's idempotent-replay error to success (the value already
// moved); every other error passes through.
func idemOK(err error) error {
	if errors.Is(err, facade4wallet.ErrAlreadyProcessed) {
		return nil
	}
	return err
}

func starterKey(userID string) string    { return "coin:starter:" + userID }
func dailyKey(userID, day string) string { return "coin:daily:" + userID + ":" + day }
func today() string                      { return dayAt(now()) }
func dayAt(at time.Time) string          { return at.UTC().Format("2006-01-02") }
