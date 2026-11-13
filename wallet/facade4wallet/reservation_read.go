package facade4wallet

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// WalletReservationEvidence is detached owning-store data at the caller's
// transaction snapshot. Outcome is the immutable original execution result;
// Wallet and Hold are current. This is not an authorization grant or a promise
// that the hold remains valid after the transaction. Native holds have no TTL.
type WalletReservationEvidence struct {
	Request             WalletReservationsRequest
	AccountContinuityID string
	Command             WalletReservationCommand
	Outcome             WalletReservationsOutcome
	Hold                dbo4wallet.WalletHoldDbo
	Wallet              dbo4wallet.WalletItem
}

// ReadWalletReservationEvidence reads only through tx and resolves all native
// keys itself. Callers supply the original immutable request and a hold identity,
// never record keys. Product/current principal authorization is the caller's
// responsibility in this same transaction. TEST still requires isolated storage.
//
// Only an open hold whose current amount equals this request's reserve/increase
// command is returned. After a resize, use that resize request, not an earlier
// reserve receipt. Released/consumed, legacy-unbound and foreign-incarnation or
// opposite-mode holds fail closed. Current aggregate Held bounds the exact hold;
// later funding/refund movements need not equal the historical wallet outcome.
func ReadWalletReservationEvidence(ctx context.Context, tx dal.ReadTransaction, req WalletReservationsRequest, holdKey string) (WalletReservationEvidence, error) {
	if tx == nil || (req.Mode != "test" && req.Mode != "live") || !providerWalletIdentity(req.CustomerID) || !providerWalletIdentity(req.RequestID) || !providerWalletIdentity(holdKey) || !dbo4wallet.IsScopedCurrency(req.Currency) || dbo4wallet.ScopeProduct(req.Currency) != req.Scope {
		return WalletReservationEvidence{}, ErrWalletReservationConflict
	}
	if _, err := dbo4wallet.ValidateScopeMove(req.Currency, dbo4wallet.OpCmHold); err != nil {
		return WalletReservationEvidence{}, err
	}
	user := dbo4userus.NewUserEntry(req.CustomerID)
	if err := tx.Get(ctx, user.Record); err != nil {
		return WalletReservationEvidence{}, err
	}
	if err := user.Data.Validate(); err != nil {
		return WalletReservationEvidence{}, err
	}
	if err := dbo4userus.ValidateAccountContinuityID(user.Data.AccountContinuityID); err != nil {
		return WalletReservationEvidence{}, err
	}
	original := new(walletReservationsReceipt)
	if err := tx.Get(ctx, record.NewRecordWithData(reservationReceiptKey(req), original)); err != nil {
		return WalletReservationEvidence{}, err
	}
	if original.AccountContinuityID != user.Data.AccountContinuityID || original.Outcome.Request != req || original.Outcome.At.IsZero() || original.Outcome.Replayed || len(original.Commands) != len(original.Outcome.Plan.Holds) {
		return WalletReservationEvidence{}, ErrWalletReservationConflict
	}
	if err := original.Outcome.Plan.Wallet.Validate(); err != nil {
		return WalletReservationEvidence{}, err
	}
	var command WalletReservationCommand
	seen := make(map[string]bool, len(original.Commands))
	for _, c := range original.Commands {
		if !providerWalletIdentity(c.HoldKey) || seen[c.HoldKey] {
			return WalletReservationEvidence{}, ErrWalletReservationConflict
		}
		seen[c.HoldKey] = true
		if c.HoldKey == holdKey {
			command = c
		}
	}
	if command.HoldKey == "" || (command.Action != "reserve" && command.Action != "increase") || command.TargetAmount <= 0 || command.ChargeAmount != 0 {
		return WalletReservationEvidence{}, ErrWalletReservationConflict
	}
	var planned WalletReservationHold
	commandKeys := seen
	seen = make(map[string]bool, len(original.Outcome.Plan.Holds))
	for _, h := range original.Outcome.Plan.Holds {
		if !providerWalletIdentity(h.HoldKey) || seen[h.HoldKey] || !commandKeys[h.HoldKey] {
			return WalletReservationEvidence{}, ErrWalletReservationConflict
		}
		seen[h.HoldKey] = true
		if h.HoldKey == holdKey {
			planned = h
		}
	}
	if planned.Amount != command.TargetAmount || planned.State != dbo4wallet.HoldStateHeld || original.Outcome.Plan.Wallet.Held < planned.Amount {
		return WalletReservationEvidence{}, ErrWalletReservationConflict
	}
	hold := dal4wallet.NewHoldEntry(req.CustomerID, holdKey, new(dbo4wallet.WalletHoldDbo))
	if err := tx.Get(ctx, hold.Record); err != nil {
		return WalletReservationEvidence{}, err
	}
	if err := hold.Data.Validate(); err != nil {
		return WalletReservationEvidence{}, err
	}
	wallet := user.Data.Wallet[req.Currency]
	if hold.Data.AccountContinuityID != user.Data.AccountContinuityID || hold.Data.PaymentMode != req.Mode || hold.Data.Scope != req.Scope || hold.Data.Currency != req.Currency || hold.Data.State != dbo4wallet.HoldStateHeld || hold.Data.Amount != command.TargetAmount || wallet.Held < hold.Data.Amount || wallet.Seq < original.Outcome.Plan.Wallet.Seq {
		return WalletReservationEvidence{}, ErrWalletReservationConflict
	}
	currentHold := *hold.Data
	if currentHold.UpdatedAt != nil {
		at := *currentHold.UpdatedAt
		currentHold.UpdatedAt = &at
	}
	return WalletReservationEvidence{Request: req, AccountContinuityID: user.Data.AccountContinuityID, Command: command, Outcome: cloneReservationsOutcome(original.Outcome), Hold: currentHold, Wallet: wallet}, nil
}
