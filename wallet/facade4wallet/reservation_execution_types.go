package facade4wallet

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

var ErrWalletReservationConflict = errors.New("native wallet reservation conflict")

type WalletReservationsRequest struct {
	Mode, CustomerID, Currency, Scope, RequestID string
}

// Commands are closed absolute targets, never additive retries or prices.
type WalletReservationCommand struct {
	HoldKey, Action            string
	TargetAmount, ChargeAmount int
}

type WalletReservationHold struct {
	HoldKey string
	Amount  int
	State   dbo4wallet.HoldState
}

type WalletReservationMove struct {
	HoldKey, Operation string
	Amount, Overdrawn  int
	Result             dbo4wallet.WalletItem
}

type WalletReservationsPlan struct {
	Wallet dbo4wallet.WalletItem
	Holds  []WalletReservationHold
	Moves  []WalletReservationMove
}

type WalletReservationsFacts struct {
	Wallet dbo4wallet.WalletItem
	Scope  dbo4wallet.ScopeSpec
	Holds  []WalletReservationHold
}

type WalletReservationsOutcome struct {
	Request  WalletReservationsRequest
	At       time.Time
	Plan     WalletReservationsPlan
	Replayed bool
}

// Prepare runs on every native attempt, including replay, with fresh authority.
// Plan translates the owning financial planner's result; native execution checks
// its closed amounts, exact holds, conservation and sequence independently.
// All reads finish before Commit, which receives writes only.
type WalletReservationsIntent struct {
	Commands []WalletReservationCommand
	Plan     func(WalletReservationsFacts) (WalletReservationsPlan, error)
	Commit   func(context.Context, dal.WriteSession, WalletReservationsOutcome) error
}

type WalletReservationsParticipant interface {
	PrepareWalletReservations(context.Context, dal.ReadTransaction, WalletReservationsRequest, time.Time) (WalletReservationsIntent, error)
}

type reservationReadTransaction struct{ dal.ReadTransaction }
