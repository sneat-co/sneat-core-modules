package facade4wallet

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// GetUserTransaction loads one of the user's wallet transactions by id. It backs
// a refund flow: resolve a payment the user selected to its currency, amount and
// provider charge id (ProviderPaymentChargeID = the rail RefundRef).
func GetUserTransaction(ctx facade.ContextWithUser, txID string) (dal4wallet.TransactionEntry, error) {
	entry := dal4wallet.NewTransactionEntry(ctx.User().GetUserID(), txID, new(dbo4wallet.WalletTransactionDbo))
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return entry, err
	}
	err = db.Get(ctx, entry.Record)
	return entry, err
}

// MarkTransactionRefunded flags a transaction as refunded (for display + a
// double-refund guard). It is a no-op-safe idempotent write: setting the flag
// again is harmless. Money movement is NOT done here — that is
// WithdrawFromUserWallet + the rail refund.
func MarkTransactionRefunded(ctx facade.ContextWithUser, txID string, at time.Time) error {
	userID := ctx.User().GetUserID()
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := dal4wallet.NewTransactionEntry(userID, txID, new(dbo4wallet.WalletTransactionDbo))
		if err := tx.Get(ctx, entry.Record); err != nil {
			return err
		}
		entry.Data.IsRefunded = true
		entry.Data.RefundedAt = &at
		return tx.Set(ctx, entry.Record)
	})
}
