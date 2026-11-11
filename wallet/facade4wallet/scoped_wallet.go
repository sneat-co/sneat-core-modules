package facade4wallet

import (
	"errors"
	"fmt"
	"math"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// ScopedWalletItem is the read snapshot of a product-scoped wallet item (§4.10).
type ScopedWalletItem struct {
	Balance        int `json:"balance"`
	Held           int `json:"held"`
	Available      int `json:"available"`
	Seq            int `json:"seq"`
	CashIn         int `json:"cashIn"`
	CashOut        int `json:"cashOut"`
	OverdraftLimit int `json:"overdraftLimit"`
	Withdrawable   int `json:"withdrawable"`
}

// GetScopedWalletItem reads only the requested product scope (Balance, Held,
// Available, Seq, CashIn, CashOut, OverdraftLimit, Withdrawable).
// Non-scoped currency keys are rejected.
func GetScopedWalletItem(ctx facade.ContextWithUser, currency string) (item ScopedWalletItem, err error) {
	if !dbo4wallet.IsScopedCurrency(currency) {
		return item, fmt.Errorf("%w: %s is not a scoped currency", dbo4wallet.ErrScopedCurrencyNotAllowed, currency)
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return item, err
	}
	userID := ctx.User().GetUserID()
	user := dbo4userus.NewUserEntry(userID)
	if err = db.Get(ctx, user.Record); err != nil {
		if record.IsNotFound(err) {
			return item, nil
		}
		return item, err
	}
	if user.Data.Wallet == nil {
		return item, nil
	}
	w := user.Data.Wallet[currency]
	item = ScopedWalletItem{
		Balance:        w.Balance,
		Held:           w.Held,
		Available:      w.Available(),
		Seq:            w.Seq,
		CashIn:         w.CashIn,
		CashOut:        w.CashOut,
		OverdraftLimit: w.OverdraftLimit,
		Withdrawable:   w.WithdrawableCents(),
	}
	return item, nil
}

// GetUserWalletMove loads a wallet transaction row by caller idempotency key (§4.10).
// If the key is not in the idempotency index, it also checks for a direct transaction ID.
func GetUserWalletMove(ctx facade.ContextWithUser, idempotencyKey string) (dal4wallet.TransactionEntry, error) {
	if idempotencyKey == "" {
		return dal4wallet.TransactionEntry{}, validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	userID := ctx.User().GetUserID()
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return dal4wallet.TransactionEntry{}, err
	}

	// 1. Try reading the idempotency marker
	idemKey := newWalletIdempotencyKey(userID, idempotencyKey)
	idemRecord := record.NewRecordWithData(idemKey, new(walletMoveIdempotencyDbo))
	if err = db.Get(ctx, idemRecord); err == nil {
		data := idemRecord.Data().(*walletMoveIdempotencyDbo)
		if data.TransactionID != "" {
			entry := dal4wallet.NewTransactionEntry(userID, data.TransactionID, new(dbo4wallet.WalletTransactionDbo))
			if err = db.Get(ctx, entry.Record); err == nil {
				return entry, nil
			} else if !record.IsNotFound(err) {
				return dal4wallet.TransactionEntry{}, fmt.Errorf("failed to get transaction %s: %w", data.TransactionID, err)
			}
		}
	} else if !record.IsNotFound(err) {
		return dal4wallet.TransactionEntry{}, fmt.Errorf("failed to get idempotency marker %s: %w", idempotencyKey, err)
	}

	// 2. Also try reading as a direct transaction ID
	directEntry := dal4wallet.NewTransactionEntry(userID, idempotencyKey, new(dbo4wallet.WalletTransactionDbo))
	if err = db.Get(ctx, directEntry.Record); err == nil {
		return directEntry, nil
	} else if !record.IsNotFound(err) {
		return dal4wallet.TransactionEntry{}, fmt.Errorf("failed to get transaction %s: %w", idempotencyKey, err)
	}

	return dal4wallet.TransactionEntry{}, errors.New("wallet move not found")
}

// checkNextSeq verifies that the current sequence has not reached math.MaxInt,
// returning the next sequence number or an ErrWalletStale wrapped error.
func checkNextSeq(currentSeq int) (int, error) {
	if currentSeq >= math.MaxInt {
		return 0, fmt.Errorf("%w: wallet sequence exhausted", dbo4wallet.ErrWalletStale)
	}
	return currentSeq + 1, nil
}

// applyWalletItemBounds updates the item's OverdraftLimit according to currency/scope
// rules and assigns nextSeq. This helper is infallible; exhaustion must be verified
// beforehand via checkNextSeq.
// Registered scope: OverdraftLimit = max(MaxOverdraft, -Balance).
// Plain non-game key: OverdraftLimit = max(0, -Balance).
// Game currency: OverdraftLimit = 0.
// Every move raises Seq by 1.
func applyWalletItemBounds(item *dbo4wallet.WalletItem, currency string, maxOverdraft int, nextSeq int) {
	if dbo4wallet.IsGameCurrency(currency) {
		item.OverdraftLimit = 0
	} else if dbo4wallet.IsScopedCurrency(currency) {
		limit := maxOverdraft
		if -item.Balance > limit {
			limit = -item.Balance
		}
		item.OverdraftLimit = limit
	} else {
		if item.Balance < 0 {
			item.OverdraftLimit = -item.Balance
		} else {
			item.OverdraftLimit = 0
		}
	}
	item.Seq = nextSeq
}

// updateWalletItemBounds maintains OverdraftLimit and Seq across every move (§4.2, §4.10).
// Registered scope: OverdraftLimit = max(MaxOverdraft, -Balance).
// Plain non-game key: OverdraftLimit = max(0, -Balance).
// Game currency: OverdraftLimit = 0.
// Every move raises Seq by 1.
func updateWalletItemBounds(item *dbo4wallet.WalletItem, currency string, maxOverdraft int) error {
	nextSeq, err := checkNextSeq(item.Seq)
	if err != nil {
		return err
	}
	applyWalletItemBounds(item, currency, maxOverdraft, nextSeq)
	return nil
}
