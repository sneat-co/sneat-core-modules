package facade4wallet

import (
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ServiceWithdrawalPart is one part of a split withdrawal.
type ServiceWithdrawalPart struct {
	OperationID string // "wd_" + 64 hex, as for ApplyProductServiceWithdrawalTx
	AmountMinor int64  // > 0
}

// UserWalletLegResult is what one extra leg of ApplyProductServiceWithdrawalsTx
// moved: its amount (for a forfeit, the balance it took, possibly 0), or on a
// replay the amount its receipt recorded.
type UserWalletLegResult struct {
	AmountMinor int64
	Replayed    bool
}

// ApplyProductServiceWithdrawalsTx applies one movement to every part in one
// user worker. Per part, the behaviour, the wallet receipts
// (walletIdempotencyKeys/{operationID}.{movement}) and the journal rows are
// exactly those of ApplyProductServiceWithdrawalTx. Parts apply in order, so a
// reserve checks Balance against the sum of the non-replayed parts. A part
// already in its phase is a replay and moves nothing. Empty parts, or a
// duplicate OperationID, is an error.
//
// extra are the payer's own wallet legs (credit, spend or forfeit, as for
// MoveUserWalletsTx) applied in the same worker after the parts, against the
// wallet as the parts left it: e.g. forfeiting onedollarspot:BONUS with the
// USD reservation, so nothing that lands in between can change what is
// forfeited. Each leg is idempotent by its own key and returns one result, in
// order. All reads (the user document, every part's phase receipts, every
// leg's receipt) happen before any write, and the user document is written
// once. Either everything applies or nothing does.
//
// When every part is a replay, the withdrawal already happened, so a leg
// without a receipt must not move money now: a new forfeit is recorded at 0
// (it forfeits nothing, and replays as 0 from then on), and a new credit or
// spend is ErrIdempotencyConflict.
func ApplyProductServiceWithdrawalsTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction,
	product, currency string, parts []ServiceWithdrawalPart, movement ServiceWithdrawalMovement, extra ...UserWalletLeg) ([]UserWalletLegResult, error) {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return nil, errors.New("service withdrawal requires a payer and a transaction")
	}
	if len(parts) == 0 {
		return nil, errors.New("service withdrawal batch needs at least one part")
	}
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		if seen[part.OperationID] {
			return nil, fmt.Errorf("duplicate service withdrawal part %s", part.OperationID)
		}
		seen[part.OperationID] = true
	}
	walletKey, err := validateServiceWithdrawal(product, currency, movement, parts)
	if err != nil {
		return nil, err
	}
	legs, err := planWalletLegs(ctx.User().GetUserID(), extra)
	if err != nil {
		return nil, err
	}
	err = dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		// Reads: every part's phase receipts, then every leg's receipt.
		type pending struct {
			part    ServiceWithdrawalPart
			phases  map[ServiceWithdrawalMovement]bool
			balance int
		}
		var todo []pending
		for _, part := range parts {
			phases, err := readServiceWithdrawalPhases(ctx, tx, p.User.ID, part.OperationID, product, currency, int(part.AmountMinor))
			if err != nil {
				return err
			}
			replay, err := serviceWithdrawalReplay(phases, movement)
			if err != nil {
				return err
			}
			if !replay {
				todo = append(todo, pending{part: part, phases: phases})
			}
		}
		if err := readWalletLegReceipts(ctx, tx, p.User.ID, legs); err != nil {
			return err
		}
		if len(todo) == 0 {
			// Every part replays: this withdrawal already happened. A leg it
			// did not have then must not move money now. A forfeit is
			// recorded at 0; a credit or spend is refused.
			for i := range legs {
				switch {
				case legs[i].replay:
				case legs[i].forfeit:
					legs[i].nothing = true
				default:
					return fmt.Errorf("%w: leg %s is new but every withdrawal part is a replay", ErrIdempotencyConflict, legs[i].req.IdempotencyKey)
				}
			}
		}
		// In memory: the parts in order against one wallet item, then the legs.
		staged := make(map[string]dbo4wallet.WalletItem, 1+len(legs))
		var order []string
		if len(todo) > 0 {
			w, exists := p.User.Data.Wallet[walletKey]
			if !exists {
				return ErrInsufficientFunds
			}
			for i := range todo {
				if err := applyServiceWithdrawalMovement(&w, int(todo[i].part.AmountMinor), movement, todo[i].phases); err != nil {
					return err
				}
				todo[i].balance = w.Balance
			}
			staged[walletKey] = w
			order = append(order, walletKey)
		}
		order, err := stepWalletLegs(p.User.Data.Wallet, legs, staged, order)
		if err != nil {
			return err
		}
		// Writes: per-part rows and receipts, per-leg rows and receipts, then
		// each touched wallet key once.
		journalID := dal4wallet.NewTransactionID(p.Started)
		for i, t := range todo {
			if err := insertServiceWithdrawal(ctx, tx, p, t.part.OperationID, product, currency, int(t.part.AmountMinor), movement, t.balance, fmt.Sprintf("%s-%04d", journalID, i)); err != nil {
				return err
			}
		}
		if err := insertWalletLegs(ctx, tx, p, legs, journalID, len(todo)); err != nil {
			return err
		}
		for _, key := range order {
			stageWalletBalance(p, key, staged[key])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	results := make([]UserWalletLegResult, len(legs))
	for i, leg := range legs {
		results[i] = UserWalletLegResult{AmountMinor: int64(leg.req.Amount), Replayed: leg.replay}
	}
	return results, nil
}
