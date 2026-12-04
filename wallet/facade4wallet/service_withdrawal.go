package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ServiceWithdrawalMovement is an effect of a Paymentus-authorized original-payment withdrawal.
type ServiceWithdrawalMovement string

const (
	ReserveServiceWithdrawal ServiceWithdrawalMovement = "reserve"
	BookServiceWithdrawal    ServiceWithdrawalMovement = "book"
	ReleaseServiceWithdrawal ServiceWithdrawalMovement = "release"
	ReverseServiceWithdrawal ServiceWithdrawalMovement = "reverse"
)

var serviceWithdrawalID = regexp.MustCompile("^wd_[0-9a-f]{64}$")

// ApplyProductServiceWithdrawalTx joins Paymentus's source and operation transaction.
// The caller verifies the source and provider evidence before requesting an effect.
// A replay succeeds only while that phase is still current. A completed or
// released hold cannot authorize another dispatch.
// It acts on the wallet of product, which is mandatory. The receipts bind the
// product, so a replay with another product is refused.
func ApplyProductServiceWithdrawalTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, product, operationID, currency string, amountMinor int64, movement ServiceWithdrawalMovement) error {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return errors.New("service withdrawal requires a payer and a transaction")
	}
	walletKey, err := validateServiceWithdrawal(product, currency, movement, []ServiceWithdrawalPart{{OperationID: operationID, AmountMinor: amountMinor}})
	if err != nil {
		return err
	}
	return dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		amount := int(amountMinor)
		phases, err := readServiceWithdrawalPhases(ctx, tx, p.User.ID, operationID, product, currency, amount)
		if err != nil {
			return err
		}
		if replay, err := serviceWithdrawalReplay(phases, movement); replay || err != nil {
			return err
		}
		w, exists := p.User.Data.Wallet[walletKey]
		if !exists {
			return ErrInsufficientFunds
		}
		return writeServiceWithdrawal(ctx, tx, p, operationID, product, currency, walletKey, amount, movement, phases, w, dal4wallet.NewTransactionID(p.Started))
	})
}

// validateServiceWithdrawal checks the movement, currency and every part, and
// returns the wallet key.
func validateServiceWithdrawal(product, currency string, movement ServiceWithdrawalMovement, parts []ServiceWithdrawalPart) (string, error) {
	for _, part := range parts {
		if !serviceWithdrawalID.MatchString(part.OperationID) || part.AmountMinor <= 0 || part.AmountMinor > math.MaxInt || (currency != dbo4wallet.EUR && currency != dbo4wallet.USD) {
			return "", errors.New("invalid service withdrawal identity, currency or amount")
		}
	}
	switch movement {
	case ReserveServiceWithdrawal, BookServiceWithdrawal, ReleaseServiceWithdrawal, ReverseServiceWithdrawal:
	default:
		return "", errors.New("unknown service withdrawal movement")
	}
	return dbo4wallet.WalletKey(product, currency)
}

// serviceWithdrawalReplay reports whether movement is already the current
// phase (a replay that moves nothing), or an error when it has been superseded.
func serviceWithdrawalReplay(phases map[ServiceWithdrawalMovement]bool, movement ServiceWithdrawalMovement) (bool, error) {
	if !phases[movement] {
		return false, nil
	}
	switch movement {
	case ReserveServiceWithdrawal:
		if phases[ReleaseServiceWithdrawal] || phases[BookServiceWithdrawal] {
			return false, errors.New("service withdrawal reserve has already ended")
		}
	case BookServiceWithdrawal:
		if phases[ReverseServiceWithdrawal] {
			return false, errors.New("service withdrawal booking has already been reversed")
		}
	}
	return true, nil
}

func readServiceWithdrawalPhases(ctx context.Context, tx dal.ReadwriteTransaction, userID, operationID, product, currency string, amount int) (map[ServiceWithdrawalMovement]bool, error) {
	phases := make(map[ServiceWithdrawalMovement]bool)
	for _, phase := range []ServiceWithdrawalMovement{ReserveServiceWithdrawal, BookServiceWithdrawal, ReleaseServiceWithdrawal, ReverseServiceWithdrawal} {
		marker := new(walletMoveIdempotencyDbo)
		key := newWalletIdempotencyKey(userID, operationID+"."+string(phase))
		err := tx.Get(ctx, record.NewRecordWithData(key, marker))
		if record.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read service withdrawal receipt: %w", err)
		}
		if marker.Kind != "service-withdrawal-"+string(phase) || marker.Operation != operationID || marker.Currency != currency || marker.Product != product || marker.Amount != amount {
			return nil, errors.New("service withdrawal receipt binding differs")
		}
		phases[phase] = true
	}
	return phases, nil
}

func writeServiceWithdrawal(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams,
	operationID, product, currency, walletKey string, amount int, movement ServiceWithdrawalMovement, phases map[ServiceWithdrawalMovement]bool, w dbo4wallet.WalletItem, journalID string) error {
	if err := applyServiceWithdrawalMovement(&w, amount, movement, phases); err != nil {
		return err
	}
	if err := insertServiceWithdrawal(ctx, tx, p, operationID, product, currency, amount, movement, w.Balance, journalID); err != nil {
		return err
	}
	stageWalletBalance(p, walletKey, w)
	return nil
}

// insertServiceWithdrawal inserts the journal row (except for a booking) and
// the phase receipt of one movement. It reads nothing.
func insertServiceWithdrawal(ctx context.Context, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams,
	operationID, product, currency string, amount int, movement ServiceWithdrawalMovement, balance int, journalID string) error {
	kind := "service-withdrawal-" + string(movement)
	if movement != BookServiceWithdrawal {
		// Booking records cash outflow against the earlier debit. Only actual
		// changes in spendable balance belong in the debit/credit journal.
		entry := &dbo4wallet.WalletTransactionDbo{
			Operation: kind + "." + operationID,
			Currency:  currency,
			Product:   product,
			Balance:   balance,
			Amount:    amount,
			Type:      dbo4wallet.TransactionTypeCredit,
		}
		if movement == ReserveServiceWithdrawal {
			entry.Amount = -amount
			entry.Type = dbo4wallet.TransactionTypeDebit
		}
		entry.CreatedAt = p.Started
		if err := tx.Insert(ctx, dal4wallet.NewTransactionEntry(p.User.ID, journalID, entry).Record); err != nil {
			return err
		}
	}
	marker := &walletMoveIdempotencyDbo{Kind: kind, Operation: operationID, Currency: currency, Product: product, Amount: amount}
	marker.CreatedAt = p.Started
	return tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey(p.User.ID, operationID+"."+string(movement)), marker))
}

func applyServiceWithdrawalMovement(w *dbo4wallet.WalletItem, amount int, movement ServiceWithdrawalMovement, phases map[ServiceWithdrawalMovement]bool) error {
	if movement != ReserveServiceWithdrawal && !phases[ReserveServiceWithdrawal] {
		return errors.New("service withdrawal has no matching reserve")
	}
	switch movement {
	case ReserveServiceWithdrawal:
		if w.Balance < amount {
			return ErrInsufficientFunds
		}
		w.Balance -= amount
	case BookServiceWithdrawal:
		if phases[ReleaseServiceWithdrawal] || w.CashOut > math.MaxInt-amount {
			return errors.New("cannot book service withdrawal")
		}
		w.CashOut += amount
		w.ServiceNetOutMinor += amount
	case ReleaseServiceWithdrawal:
		if phases[BookServiceWithdrawal] || w.Balance > math.MaxInt-amount {
			return errors.New("cannot release service withdrawal")
		}
		w.Balance += amount
	case ReverseServiceWithdrawal:
		if !phases[BookServiceWithdrawal] || w.ServiceNetOutMinor < amount || w.CashIn > math.MaxInt-amount || w.Balance > math.MaxInt-amount {
			return errors.New("cannot reverse service withdrawal")
		}
		w.ServiceNetOutMinor -= amount
		w.CashIn += amount
		w.Balance += amount
	}
	return nil
}
