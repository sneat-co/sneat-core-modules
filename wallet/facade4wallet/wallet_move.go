package facade4wallet

import (
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// ErrInsufficientFunds is returned by SpendFromUserWallet when the wallet balance
// for the currency is below the requested amount.
var ErrInsufficientFunds = errors.New("insufficient wallet balance")

// IdempotencyKeysCollection is the durable per-user dedup index for internal
// wallet moves (spend/credit). The move's IdempotencyKey is the record ID, and
// the record is INSERTED (not Set) in the SAME transaction as the balance change.
// Two guarantees follow, both load-bearing for a money ledger:
//   - Replay: a repeated move finds the key present and no-ops (ErrAlreadyProcessed).
//   - Concurrency: two racing moves with the same key both attempt Insert; exactly
//     one commits and the other's transaction fails — money never moves twice.
const IdempotencyKeysCollection = "walletIdempotencyKeys"

// WalletMoveRequest is an idempotent internal wallet move — a spend or a credit
// against the user's spendable balance for one currency. Amount is a positive
// magnitude in the currency's minor units; the direction is the function called.
type WalletMoveRequest struct {
	Currency       string
	Amount         int
	IdempotencyKey string // durable dedup; a replay is a no-op (ErrAlreadyProcessed)
	Operation      string // audit label recorded on the wallet transaction
}

func (r WalletMoveRequest) validate() error {
	if r.Currency == "" {
		return validation.NewErrRequestIsMissingRequiredField("currency")
	}
	if r.Amount <= 0 {
		return validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	if r.IdempotencyKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	return nil
}

// walletMoveIdempotencyDbo is the dedup marker stored under IdempotencyKeysCollection.
type walletMoveIdempotencyDbo struct {
	with.CreatedAtField
	Kind      string `json:"kind" firestore:"kind"` // "debit" | "credit"
	Operation string `json:"operation,omitempty" firestore:"operation,omitempty"`
	Currency  string `json:"currency" firestore:"currency"`
	Amount    int    `json:"amount" firestore:"amount"`
}

func (v *walletMoveIdempotencyDbo) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if v.Amount == 0 {
		return validation.NewErrRecordIsMissingRequiredField("amount")
	}
	return v.CreatedAtField.Validate()
}

func newWalletIdempotencyKey(userID, idemKey string) *dal.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return dal.NewKeyWithParentAndID(userWalletKey, IdempotencyKeysCollection, idemKey)
}

// SpendFromUserWallet debits req.Amount of req.Currency from the user's wallet,
// idempotently by req.IdempotencyKey. It returns ErrInsufficientFunds when the
// balance is below the amount, or ErrAlreadyProcessed when the key was already
// applied (the money already moved). On success it returns the new balance.
func SpendFromUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	return applyWalletMove(ctx, req, true)
}

// CreditUserWallet credits req.Amount of req.Currency to the user's wallet,
// idempotently by req.IdempotencyKey (e.g. a stake refund). It returns
// ErrAlreadyProcessed on a replay, else the new balance.
func CreditUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	return applyWalletMove(ctx, req, false)
}

func applyWalletMove(ctx facade.ContextWithUser, req WalletMoveRequest, isDebit bool) (balance int, err error) {
	if err = req.validate(); err != nil {
		return 0, err
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, err = walletMoveTxWorker(ctx, tx, params, req, isDebit)
		return err
	})
	return balance, err
}

func walletMoveTxWorker(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req WalletMoveRequest,
	isDebit bool,
) (balance int, err error) {
	userID := params.User.ID
	idemKey := newWalletIdempotencyKey(userID, req.IdempotencyKey)

	var exists bool
	if exists, err = tx.Exists(ctx, idemKey); err != nil {
		return 0, fmt.Errorf("failed to check wallet idempotency key: %w", err)
	}
	if exists {
		return 0, fmt.Errorf("%w: idempotencyKey=%s", ErrAlreadyProcessed, req.IdempotencyKey)
	}

	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	walletItem := params.User.Data.Wallet[req.Currency]

	txnType := dbo4wallet.TransactionTypeCredit
	txnAmount := req.Amount
	kind := "credit"
	if isDebit {
		if walletItem.Balance < req.Amount {
			return 0, fmt.Errorf("%w: have %d, need %d %s", ErrInsufficientFunds, walletItem.Balance, req.Amount, req.Currency)
		}
		walletItem.Balance -= req.Amount
		txnType = dbo4wallet.TransactionTypeDebit
		txnAmount = -req.Amount
		kind = "debit"
	} else {
		walletItem.Balance += req.Amount
	}

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      txnType,
		Operation: req.Operation,
		Currency:  req.Currency,
		Amount:    txnAmount,
		Balance:   walletItem.Balance,
	}
	txnDbo.CreatedAt = params.Started // explicit clock, not derived from the key ID
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
	}

	idemDbo := &walletMoveIdempotencyDbo{Kind: kind, Operation: req.Operation, Currency: req.Currency, Amount: req.Amount}
	idemDbo.CreatedAt = params.Started
	if err = tx.Insert(ctx, dal.NewRecordWithData(idemKey, idemDbo)); err != nil {
		return 0, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}
	return walletItem.Balance, nil
}
