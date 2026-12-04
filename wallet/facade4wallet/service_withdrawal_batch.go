package facade4wallet

import (
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ServiceWithdrawalPart is one part of a split withdrawal.
type ServiceWithdrawalPart struct {
	OperationID string // "wd_" + 64 hex, as for ApplyProductServiceWithdrawalTx
	AmountMinor int64  // > 0
}

// ApplyProductServiceWithdrawalsTx applies one movement to every part in one
// user worker. Per part, the behaviour, the wallet receipts
// (walletIdempotencyKeys/{operationID}.{movement}) and the journal rows are
// exactly those of ApplyProductServiceWithdrawalTx. All reads (the user
// document, every part's phase receipts) happen before any write, and the user
// document is written once. Either every part applies or none does: one part
// refused refuses all. A part already in its phase is a replay and moves
// nothing; if every part is a replay, it returns nil. Parts apply in order, so
// a reserve checks Balance against the sum of the non-replayed parts. Empty
// parts, or a duplicate OperationID, is an error.
func ApplyProductServiceWithdrawalsTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction,
	product, currency string, parts []ServiceWithdrawalPart, movement ServiceWithdrawalMovement) error {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return errors.New("service withdrawal requires a payer and a transaction")
	}
	if len(parts) == 0 {
		return errors.New("service withdrawal batch needs at least one part")
	}
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		if seen[part.OperationID] {
			return fmt.Errorf("duplicate service withdrawal part %s", part.OperationID)
		}
		seen[part.OperationID] = true
	}
	walletKey, err := validateServiceWithdrawal(product, currency, movement, parts)
	if err != nil {
		return err
	}
	return dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		// Reads: every part's phase receipts.
		type pending struct {
			part    ServiceWithdrawalPart
			balance int
		}
		var todo []pending
		allPhases := make([]map[ServiceWithdrawalMovement]bool, 0, len(parts))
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
				todo = append(todo, pending{part: part})
				allPhases = append(allPhases, phases)
			}
		}
		if len(todo) == 0 {
			return nil
		}
		// In memory: every part in order against one wallet item.
		w, exists := p.User.Data.Wallet[walletKey]
		if !exists {
			return ErrInsufficientFunds
		}
		for i := range todo {
			if err := applyServiceWithdrawalMovement(&w, int(todo[i].part.AmountMinor), movement, allPhases[i]); err != nil {
				return err
			}
			todo[i].balance = w.Balance
		}
		// Writes: per-part journal rows and receipts, then the wallet once.
		journalID := dal4wallet.NewTransactionID(p.Started)
		for i, t := range todo {
			if err := insertServiceWithdrawal(ctx, tx, p, t.part.OperationID, product, currency, int(t.part.AmountMinor), movement, t.balance, fmt.Sprintf("%s-%04d", journalID, i)); err != nil {
				return err
			}
		}
		stageWalletBalance(p, walletKey, w)
		return nil
	})
}
