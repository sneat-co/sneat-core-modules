package facade4wallet

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

var ErrWalletTopupEvidence = errors.New("complete native topup execution evidence required")

// LookupOnly is an explicit read/recovery capability: a missing charge cannot
// become money in, even if a participant asks to apply it.
type WalletTopupRequest struct {
	Topup      TopupUserWalletRequest
	LookupOnly bool
}
type WalletTopupMove struct {
	TransactionID string
	Data          dbo4wallet.WalletTransactionDbo
}
type WalletTopupFacts struct {
	Request            WalletTopupRequest
	Existing, Proposed *WalletTopupMove
}
type WalletTopupOutcome struct {
	Move     *WalletTopupMove
	Replayed bool
}
type WalletTopupPlan struct {
	Apply  bool
	Commit func(context.Context, dal.WriteSession, WalletTopupOutcome) error
}

// Prepare finishes all owning participant reads before any native write.
// Commit receives writes only. These are trusted process-local capabilities.
type WalletTopupParticipant interface {
	Prepare(context.Context, dal.ReadSession, WalletTopupFacts) (WalletTopupPlan, error)
}

// ExecuteWalletTopup owns one fresh user transaction and final user update.
// The existing canonical receipt is always offered before mutable admission;
// participant evidence and native credit/marker are committed or rolled back
// together. Ordinary TopupUserWallet remains the separate legacy API.
func ExecuteWalletTopup(ctx facade.ContextWithUser, req WalletTopupRequest, participant WalletTopupParticipant) (WalletTopupOutcome, error) {
	if nilWalletTransactionReaderValue(ctx) || nilWalletTransactionReaderValue(participant) {
		return WalletTopupOutcome{}, ErrWalletTopupEvidence
	}
	user := ctx.User()
	if nilWalletTransactionReaderValue(user) || !providerWalletIdentity(user.GetUserID()) || req.Topup.Amount <= 0 {
		return WalletTopupOutcome{}, ErrWalletTopupEvidence
	}
	if err := req.Topup.Validate(); err != nil {
		return WalletTopupOutcome{}, err
	}
	charge := req.Topup.PaymentProviderChargeID
	if charge == "" {
		charge = req.Topup.MessengerChargeID
	}
	if !providerWalletIdentity(charge) {
		return WalletTopupOutcome{}, ErrWalletTopupEvidence
	}
	var result WalletTopupOutcome
	err := dal4userus.RunUserWorker(ctx, true, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		result = WalletTopupOutcome{} // a retry never retains the previous attempt's effect
		exists, err := tx.Exists(c, newTopupChargeKey(params.User.ID, charge))
		if err != nil {
			return err
		}
		var existing *WalletTopupMove
		var staged *walletTopupStage
		if exists {
			entry, e := GetUserTopupByChargeInSession(c, providerWalletReadSession{tx}, charge)
			if e != nil {
				return e
			}
			d := entry.Data
			r := req.Topup
			if d.Result == nil || d.Currency != r.Currency || d.Amount != r.Amount || d.PaymentMode != r.PaymentMode || d.ProviderPaymentChargeID != r.PaymentProviderChargeID || d.MessengerChargeID != r.MessengerChargeID || d.AppPlatform != r.BotPlatform || d.AppID != r.BotCode || d.MessengerUserID != r.MessengerUserID || d.InvoicePayload != r.InvoicePayload {
				return ErrWalletTopupEvidence
			}
			existing = &WalletTopupMove{TransactionID: entry.ID, Data: *entry.Data}
		} else if !req.LookupOnly {
			staged, err = stageTopupUserWallet(c, tx, params, req.Topup)
			if err != nil {
				return err
			}
			staged.entry.Data.CreatedAt = staged.entry.Data.CreatedAt.UTC().Truncate(time.Microsecond)
		}
		facts := WalletTopupFacts{Request: req, Existing: cloneWalletTopupMove(existing)}
		if staged != nil {
			facts.Proposed = cloneWalletTopupMove(&WalletTopupMove{TransactionID: staged.entry.ID, Data: *staged.entry.Data})
		}
		plan, err := participant.Prepare(c, providerWalletReadSession{tx}, facts)
		if err != nil {
			return err
		}
		if plan.Commit == nil || (existing != nil && !plan.Apply) || (existing == nil && req.LookupOnly && plan.Apply) || nilWalletTransactionReaderValue(c.User()) || c.User().GetUserID() != params.User.ID {
			return ErrWalletTopupEvidence
		}
		if existing != nil {
			result = WalletTopupOutcome{Move: cloneWalletTopupMove(existing), Replayed: true}
		} else if plan.Apply {
			if err = staged.apply(c, tx, params); err != nil {
				return err
			}
			result.Move = cloneWalletTopupMove(&WalletTopupMove{TransactionID: staged.entry.ID, Data: *staged.entry.Data})
		}
		return plan.Commit(c, providerWalletWriteSession{tx}, cloneWalletTopupOutcome(result))
	})
	if err != nil {
		return WalletTopupOutcome{}, err
	}
	return cloneWalletTopupOutcome(result), nil
}
func cloneWalletTopupMove(m *WalletTopupMove) *WalletTopupMove {
	if m == nil {
		return nil
	}
	copy := *m
	if m.Data.Result != nil {
		receipt := *m.Data.Result
		copy.Data.Result = &receipt
	}
	if m.Data.RefundedAt != nil {
		at := *m.Data.RefundedAt
		copy.Data.RefundedAt = &at
	}
	return &copy
}
func cloneWalletTopupOutcome(o WalletTopupOutcome) WalletTopupOutcome {
	o.Move = cloneWalletTopupMove(o.Move)
	return o
}
