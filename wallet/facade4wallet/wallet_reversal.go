package facade4wallet

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// WalletReversalsCollection tracks cumulative reversal totals per original transaction.
const WalletReversalsCollection = "walletReversals"

type walletReversalSummaryDbo struct {
	with.CreatedAtField
	OriginalKey   string     `json:"originalKey" firestore:"originalKey"`
	TotalReversed int        `json:"totalReversed" firestore:"totalReversed"`
	UpdatedAt     *time.Time `json:"updatedAt,omitempty" firestore:"updatedAt,omitempty"`
}

func newWalletReversalKey(userID, origKey string) *record.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return record.NewKeyWithParentAndID(userWalletKey, WalletReversalsCollection, origKey)
}

// ReverseUserWalletMoveRequest undoes a cm-charge or a cm-credit (§4.10).
type ReverseUserWalletMoveRequest struct {
	Currency       string
	OriginalKey    string
	IdempotencyKey string
	Ref            string
	Amount         int
	ExpectedSeq    *int
}

func (r ReverseUserWalletMoveRequest) validate() error {
	if !dbo4wallet.IsScopedCurrency(r.Currency) {
		return fmt.Errorf("%w: reversal currency must be scoped, got %q", dbo4wallet.ErrScopedCurrencyNotAllowed, r.Currency)
	}
	if r.OriginalKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("originalKey")
	}
	if r.IdempotencyKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	if r.Amount <= 0 {
		return validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	return nil
}

// ReverseUserWalletMove reverses a previous charge (B += Amount) or credit (B -= Amount) (§4.4, §4.10).
// Caps cumulative reversals at the original row's amount (ErrInsufficientAvailable).
func ReverseUserWalletMove(ctx facade.ContextWithUser, req ReverseUserWalletMoveRequest) (balance, held, available int, err error) {
	if err = req.validate(); err != nil {
		return 0, 0, 0, err
	}
	spec, err := dbo4wallet.ValidateScopeMove(req.Currency, dbo4wallet.OpCmReversal)
	if err != nil {
		return 0, 0, 0, err
	}

	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, held, available, err = reverseUserWalletMoveTx(ctx, tx, params, req, spec)
		return err
	})
	return balance, held, available, err
}

func reverseUserWalletMoveTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req ReverseUserWalletMoveRequest,
	spec dbo4wallet.ScopeSpec,
) (balance, held, available int, err error) {
	userID := params.User.ID

	// 1. Idempotency lookup
	idemKey := newWalletIdempotencyKey(userID, req.IdempotencyKey)
	var exists bool
	if exists, err = tx.Exists(ctx, idemKey); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to check wallet idempotency key: %w", err)
	}
	if exists {
		return 0, 0, 0, fmt.Errorf("%w: idempotencyKey=%s", ErrAlreadyProcessed, req.IdempotencyKey)
	}

	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	walletItem := params.User.Data.Wallet[req.Currency]

	// 2. ExpectedSeq check after idempotency lookup (M3: required for new CM mutation)
	if req.ExpectedSeq == nil || *req.ExpectedSeq != walletItem.Seq {
		return 0, 0, 0, fmt.Errorf("%w: expected seq missing or mismatch", dbo4wallet.ErrWalletStale)
	}
	nextSeq, err := checkNextSeq(walletItem.Seq)
	if err != nil {
		return 0, 0, 0, err
	}

	// 3. Find original transaction row
	origTxID := req.OriginalKey
	origEntry := dal4wallet.NewTransactionEntry(userID, origTxID, new(dbo4wallet.WalletTransactionDbo))
	if err = tx.Get(ctx, origEntry.Record); err != nil {
		if !record.IsNotFound(err) {
			return 0, 0, 0, fmt.Errorf("failed to get original transaction: %w", err)
		}
		// If not found by txID, try looking up via idempotency marker
		origIdemKey := newWalletIdempotencyKey(userID, req.OriginalKey)
		origIdemRecord := record.NewRecordWithData(origIdemKey, new(walletMoveIdempotencyDbo))
		if e := tx.Get(ctx, origIdemRecord); e == nil {
			origIdemDbo := origIdemRecord.Data().(*walletMoveIdempotencyDbo)
			if origIdemDbo.TransactionID != "" {
				origTxID = origIdemDbo.TransactionID
				origEntry = dal4wallet.NewTransactionEntry(userID, origTxID, new(dbo4wallet.WalletTransactionDbo))
				err = tx.Get(ctx, origEntry.Record)
			}
		} else if !record.IsNotFound(e) {
			return 0, 0, 0, fmt.Errorf("failed to get original idempotency record: %w", e)
		}
	}
	if err != nil {
		return 0, 0, 0, fmt.Errorf("original transaction not found: %w", err)
	}
	origDbo := origEntry.Data
	if origDbo.Currency != req.Currency {
		return 0, 0, 0, fmt.Errorf("%w: original currency %s does not match %s", dbo4wallet.ErrScopeRefused, origDbo.Currency, req.Currency)
	}

	// Determine original magnitude
	origAmount := origDbo.Amount
	if origAmount < 0 {
		origAmount = -origAmount
	}

	// Cumulative reversal cap check (M4: safe checked arithmetic)
	revSummaryKey := newWalletReversalKey(userID, origTxID)
	revSummaryRecord := record.NewRecordWithData(revSummaryKey, new(walletReversalSummaryDbo))
	totalReversed := 0
	revExists := false
	if err = tx.Get(ctx, revSummaryRecord); err == nil {
		revExists = true
		totalReversed = revSummaryRecord.Data().(*walletReversalSummaryDbo).TotalReversed
	} else if !record.IsNotFound(err) {
		return 0, 0, 0, fmt.Errorf("failed to read reversal summary: %w", err)
	}

	if req.Amount > origAmount-totalReversed {
		return 0, 0, 0, fmt.Errorf("%w: cumulative reversals %d + %d exceed original amount %d",
			dbo4wallet.ErrInsufficientAvailable, totalReversed, req.Amount, origAmount)
	}

	if req.Amount > math.MaxInt-totalReversed {
		return 0, 0, 0, fmt.Errorf("total reversed would overflow: %d + %d", totalReversed, req.Amount)
	}

	bBefore := walletItem.Balance
	recovered := 0
	var txnType dbo4wallet.TransactionType
	var txnAmount int

	switch origDbo.Operation {
	case dbo4wallet.OpCmCharge:
		// Reversing a charge: B += req.Amount, debt first (M4: checked addition)
		if walletItem.Balance > math.MaxInt-req.Amount {
			return 0, 0, 0, errors.New("balance overflow on charge reversal")
		}
		walletItem.Balance += req.Amount
		if bBefore < 0 {
			rec := -bBefore
			if req.Amount < rec {
				rec = req.Amount
			}
			recovered = rec
		}
		txnType = dbo4wallet.TransactionTypeCredit
		txnAmount = req.Amount

	case dbo4wallet.OpCmCredit:
		// Reversing a credit: z' <= max(0, B - H) (M4: checked subtraction)
		avail := walletItem.Available()
		maxReversible := 0
		if avail > 0 {
			maxReversible = avail
		}
		if req.Amount > maxReversible {
			return 0, 0, 0, fmt.Errorf("%w: credit reversal %d exceeds available %d",
				dbo4wallet.ErrInsufficientAvailable, req.Amount, maxReversible)
		}
		// Invariant: req.Amount > 0 and Balance >= avail >= req.Amount > 0, so Balance - req.Amount >= 0 (no underflow possible).
		walletItem.Balance -= req.Amount
		txnType = dbo4wallet.TransactionTypeDebit
		txnAmount = -req.Amount

	default:
		return 0, 0, 0, fmt.Errorf("%w: cannot reverse operation %q", dbo4wallet.ErrScopeRefused, origDbo.Operation)
	}

	applyWalletItemBounds(&walletItem, req.Currency, spec.MaxOverdraft, nextSeq)

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	// Update reversal tracking summary
	now := params.Started
	revDbo := revSummaryRecord.Data().(*walletReversalSummaryDbo)
	revDbo.OriginalKey = origTxID
	revDbo.TotalReversed = totalReversed + req.Amount
	revDbo.UpdatedAt = &now
	if !revExists {
		revDbo.CreatedAt = now
		if err = tx.Insert(ctx, revSummaryRecord); err != nil {
			return 0, 0, 0, fmt.Errorf("failed to insert reversal summary: %w", err)
		}
	} else {
		if err = tx.Set(ctx, revSummaryRecord); err != nil {
			return 0, 0, 0, fmt.Errorf("failed to update reversal summary: %w", err)
		}
	}

	// Insert reversal transaction row
	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      txnType,
		Operation: dbo4wallet.OpCmReversal,
		Currency:  req.Currency,
		Amount:    txnAmount,
		Balance:   walletItem.Balance,
		Scope:     spec.Product,
		Ref:       req.Ref,
		Reverses:  origTxID,
		Recovered: recovered,
		Seq:       walletItem.Seq,
	}
	txnDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, txnDbo.Overdrawn, txnDbo.Recovered)
	txnDbo.CreatedAt = params.Started
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to insert reversal transaction: %w", err)
	}

	// Insert idempotency record
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          string(txnType),
		Operation:     dbo4wallet.OpCmReversal,
		Currency:      req.Currency,
		Amount:        req.Amount,
		TransactionID: txnEntry.ID,
	}
	idemDbo.CreatedAt = params.Started
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo)); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}

	return walletItem.Balance, walletItem.Held, walletItem.Available(), nil
}
