package facade4wallet

import (
	"errors"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ErrCombinedReturnConflict means a credit or withdrawal already exists. Only the
// matching Paymentus operation and purchase receipt can authorize recovery.
var ErrCombinedReturnConflict = errors.New("combined return conflicts with an existing credit or withdrawal")

// CreditAndReserveServiceWithdrawalTx credits a purchase return and holds that
// exact amount for the authorized card withdrawal. Paymentus verifies the payer,
// source and quote and commits the operation in this same transaction.
// An existing standalone credit or hold cannot be adopted as a new combined
// instruction. A replay must recover the original operation before calling this.
func CreditAndReserveServiceWithdrawalTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, credit WalletMoveRequest, withdrawalID string) error {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return errors.New("combined return requires a payer and a transaction")
	}
	walletKey, err := credit.resolve()
	if err != nil {
		return err
	}
	if credit.Currency != dbo4wallet.EUR || credit.Operation != "purchase-return" || !serviceWithdrawalID.MatchString(withdrawalID) || strings.HasPrefix(credit.IdempotencyKey, "wd_") {
		return errors.New("invalid combined purchase return or withdrawal identity")
	}
	return dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		phases, err := readServiceWithdrawalPhases(ctx, tx, p.User.ID, withdrawalID, credit.Product, credit.Currency, credit.Amount)
		if err != nil {
			return err
		}
		if len(phases) != 0 {
			return ErrCombinedReturnConflict
		}
		// Both entries share an instant. Firestore orders equal timestamps by
		// document ID, so the reserve follows its credit in journal order.
		journalID := dal4wallet.NewTransactionID(p.Started)
		credited, err := writeWalletMove(ctx, tx, p, credit, walletKey, moveCredit, journalID+"-0")
		if errors.Is(err, ErrAlreadyProcessed) || errors.Is(err, ErrIdempotencyConflict) {
			return ErrCombinedReturnConflict
		}
		if err != nil {
			return err
		}
		return writeServiceWithdrawal(ctx, tx, p, withdrawalID, credit.Product, credit.Currency, walletKey, credit.Amount, ReserveServiceWithdrawal, phases, credited, journalID+"-1")
	})
}
