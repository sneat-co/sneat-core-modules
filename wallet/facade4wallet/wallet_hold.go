package facade4wallet

import (
	"errors"
	"fmt"
	"math"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// HoldInUserWalletRequest creates a hold in a user's scoped wallet item (§4.10).
type HoldInUserWalletRequest struct {
	Currency       string
	Amount         int
	HoldKey        string
	IdempotencyKey string
	Ref            string
	AllowOverdraft bool
	ExpectedSeq    *int
}

func (r HoldInUserWalletRequest) validate() error {
	if !dbo4wallet.IsScopedCurrency(r.Currency) {
		return fmt.Errorf("%w: hold currency must be scoped, got %q", dbo4wallet.ErrScopedCurrencyNotAllowed, r.Currency)
	}
	if r.Amount <= 0 {
		return validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	if r.HoldKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("holdKey")
	}
	if r.IdempotencyKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	return nil
}

// ReleaseUserWalletHoldRequest releases an open hold back to available balance (§4.10).
type ReleaseUserWalletHoldRequest struct {
	Currency       string
	HoldKey        string
	IdempotencyKey string
	ExpectedSeq    *int
}

func (r ReleaseUserWalletHoldRequest) validate() error {
	if !dbo4wallet.IsScopedCurrency(r.Currency) {
		return fmt.Errorf("%w: hold release currency must be scoped, got %q", dbo4wallet.ErrScopedCurrencyNotAllowed, r.Currency)
	}
	if r.HoldKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("holdKey")
	}
	if r.IdempotencyKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	return nil
}

// ConsumeUserWalletHoldRequest consumes an open hold as a charge (§4.10 cm-charge).
type ConsumeUserWalletHoldRequest struct {
	Currency       string
	HoldKey        string
	IdempotencyKey string
	Ref            string
	ExpectedSeq    *int
}

func (r ConsumeUserWalletHoldRequest) validate() error {
	if !dbo4wallet.IsScopedCurrency(r.Currency) {
		return fmt.Errorf("%w: hold consume currency must be scoped, got %q", dbo4wallet.ErrScopedCurrencyNotAllowed, r.Currency)
	}
	if r.HoldKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("holdKey")
	}
	if r.IdempotencyKey == "" {
		return validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	return nil
}

// HoldInUserWallet places a scoped hold against Available (§4.4, §4.10).
// An allocation hold enforces floor 0; a session hold with AllowOverdraft enforces floor -MaxOverdraft.
func HoldInUserWallet(ctx facade.ContextWithUser, req HoldInUserWalletRequest) (balance, held, available int, err error) {
	if err = req.validate(); err != nil {
		return 0, 0, 0, err
	}
	spec, err := dbo4wallet.ValidateScopeMove(req.Currency, dbo4wallet.OpCmHold)
	if err != nil {
		return 0, 0, 0, err
	}

	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, held, available, err = holdInUserWalletTx(ctx, tx, params, req, spec)
		return err
	})
	return balance, held, available, err
}

func holdInUserWalletTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req HoldInUserWalletRequest,
	spec dbo4wallet.ScopeSpec,
) (balance, held, available int, err error) {
	userID := params.User.ID

	// 1. Durable idempotency lookup first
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

	// 3. Precondition: floor test with safe bounds (M4: no arithmetic wrap)
	floor := 0
	if req.AllowOverdraft {
		floor = -spec.MaxOverdraft
	}
	avail := walletItem.Available()
	if avail < math.MinInt+req.Amount || avail-req.Amount < floor {
		return 0, 0, 0, fmt.Errorf("%w: available %d, hold %d, floor %d", dbo4wallet.ErrFloor, avail, req.Amount, floor)
	}
	if walletItem.Held > math.MaxInt-req.Amount {
		return 0, 0, 0, fmt.Errorf("held amount would overflow: %d + %d", walletItem.Held, req.Amount)
	}

	// 4. Ensure hold key not already taken
	holdDalKey := dal4wallet.NewHoldKey(userID, req.HoldKey)
	if exists, err = tx.Exists(ctx, holdDalKey); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to check hold key: %w", err)
	}
	if exists {
		return 0, 0, 0, fmt.Errorf("hold key %q already exists", req.HoldKey)
	}

	// 5. Mutate item
	walletItem.Held += req.Amount
	applyWalletItemBounds(&walletItem, req.Currency, spec.MaxOverdraft, nextSeq)

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	// 6. Insert hold record (M5: exact scope and currency binding)
	holdDbo := &dbo4wallet.WalletHoldDbo{
		Scope:    spec.Product,
		Amount:   req.Amount,
		Ref:      req.Ref,
		State:    dbo4wallet.HoldStateHeld,
		Currency: req.Currency,
	}
	holdDbo.CreatedAt = params.Started
	if err = holdDbo.Validate(); err != nil {
		return 0, 0, 0, fmt.Errorf("invalid hold record to insert: %w", err)
	}
	holdEntry := dal4wallet.NewHoldEntry(userID, req.HoldKey, holdDbo)
	if err = tx.Insert(ctx, holdEntry.Record); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to insert wallet hold: %w", err)
	}

	// 7. Insert transaction row
	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmHold,
		Currency:  req.Currency,
		Amount:    -req.Amount,
		Balance:   walletItem.Balance,
		Scope:     spec.Product,
		Ref:       req.Ref,
		HoldKey:   req.HoldKey,
		Seq:       walletItem.Seq,
	}
	txnDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, txnDbo.Overdrawn, txnDbo.Recovered)
	txnDbo.CreatedAt = params.Started
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
	}

	// 8. Insert idempotency record
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "hold",
		Operation:     dbo4wallet.OpCmHold,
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

// ReleaseUserWalletHold releases an existing hold (§4.4, §4.10).
func ReleaseUserWalletHold(ctx facade.ContextWithUser, req ReleaseUserWalletHoldRequest) (balance, held, available int, err error) {
	if err = req.validate(); err != nil {
		return 0, 0, 0, err
	}
	spec, err := dbo4wallet.ValidateScopeMove(req.Currency, dbo4wallet.OpCmHoldRelease)
	if err != nil {
		return 0, 0, 0, err
	}

	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, held, available, err = releaseUserWalletHoldTx(ctx, tx, params, req, spec)
		return err
	})
	return balance, held, available, err
}

func releaseUserWalletHoldTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req ReleaseUserWalletHoldRequest,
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

	// 2. ExpectedSeq check (M3: required for new CM mutation)
	if req.ExpectedSeq == nil || *req.ExpectedSeq != walletItem.Seq {
		return 0, 0, 0, fmt.Errorf("%w: expected seq missing or mismatch", dbo4wallet.ErrWalletStale)
	}
	nextSeq, err := checkNextSeq(walletItem.Seq)
	if err != nil {
		return 0, 0, 0, err
	}

	// 3. Load hold record (M5: exact identity and valid hold record)
	holdDalKey := dal4wallet.NewHoldKey(userID, req.HoldKey)
	holdRecord := record.NewRecordWithData(holdDalKey, new(dbo4wallet.WalletHoldDbo))
	if err = tx.Get(ctx, holdRecord); err != nil {
		if record.IsNotFound(err) {
			return 0, 0, 0, fmt.Errorf("%w: hold %q not found", dbo4wallet.ErrHoldNotFound, req.HoldKey)
		}
		return 0, 0, 0, err
	}
	holdDbo := holdRecord.Data().(*dbo4wallet.WalletHoldDbo)
	if err = holdDbo.Validate(); err != nil {
		return 0, 0, 0, fmt.Errorf("invalid hold record: %w", err)
	}
	if holdDbo.State != dbo4wallet.HoldStateHeld {
		return 0, 0, 0, fmt.Errorf("%w: hold %q state is %s", dbo4wallet.ErrHoldNotFound, req.HoldKey, holdDbo.State)
	}
	if holdDbo.Currency != req.Currency {
		return 0, 0, 0, fmt.Errorf("%w: hold currency %s does not match %s", dbo4wallet.ErrScopeRefused, holdDbo.Currency, req.Currency)
	}
	if holdDbo.Scope != spec.Product {
		return 0, 0, 0, fmt.Errorf("%w: hold scope %s does not match %s", dbo4wallet.ErrScopeRefused, holdDbo.Scope, spec.Product)
	}

	// 4. Mutate item (M5: reject inconsistent aggregate held rather than clamping)
	if walletItem.Held < holdDbo.Amount {
		return 0, 0, 0, fmt.Errorf("inconsistent aggregate held: item held %d < hold amount %d", walletItem.Held, holdDbo.Amount)
	}
	walletItem.Held -= holdDbo.Amount
	applyWalletItemBounds(&walletItem, req.Currency, spec.MaxOverdraft, nextSeq)

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	// 5. Update hold record
	holdDbo.State = dbo4wallet.HoldStateReleased
	now := params.Started
	holdDbo.UpdatedAt = &now
	if err = tx.Set(ctx, holdRecord); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to update hold record: %w", err)
	}

	// 6. Insert transaction row
	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeCredit,
		Operation: dbo4wallet.OpCmHoldRelease,
		Currency:  req.Currency,
		Amount:    holdDbo.Amount,
		Balance:   walletItem.Balance,
		Scope:     spec.Product,
		HoldKey:   req.HoldKey,
		Seq:       walletItem.Seq,
	}
	txnDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, txnDbo.Overdrawn, txnDbo.Recovered)
	txnDbo.CreatedAt = params.Started
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
	}

	// 7. Insert idempotency record
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "release",
		Operation:     dbo4wallet.OpCmHoldRelease,
		Currency:      req.Currency,
		Amount:        holdDbo.Amount,
		TransactionID: txnEntry.ID,
	}
	idemDbo.CreatedAt = params.Started
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo)); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}

	return walletItem.Balance, walletItem.Held, walletItem.Available(), nil
}

// ConsumeUserWalletHold consumes an existing hold as a charge (§4.4, §4.10).
// No floor test: Available is unchanged by a consume.
func ConsumeUserWalletHold(ctx facade.ContextWithUser, req ConsumeUserWalletHoldRequest) (balance, held, available int, err error) {
	if err = req.validate(); err != nil {
		return 0, 0, 0, err
	}
	spec, err := dbo4wallet.ValidateScopeMove(req.Currency, dbo4wallet.OpCmCharge)
	if err != nil {
		return 0, 0, 0, err
	}

	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, held, available, err = consumeUserWalletHoldTx(ctx, tx, params, req, spec)
		return err
	})
	return balance, held, available, err
}

func consumeUserWalletHoldTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req ConsumeUserWalletHoldRequest,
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

	// 2. ExpectedSeq check (M3: required for new CM mutation)
	if req.ExpectedSeq == nil || *req.ExpectedSeq != walletItem.Seq {
		return 0, 0, 0, fmt.Errorf("%w: expected seq missing or mismatch", dbo4wallet.ErrWalletStale)
	}
	nextSeq, err := checkNextSeq(walletItem.Seq)
	if err != nil {
		return 0, 0, 0, err
	}

	// 3. Load hold record (M5: exact identity and valid hold record)
	holdDalKey := dal4wallet.NewHoldKey(userID, req.HoldKey)
	holdRecord := record.NewRecordWithData(holdDalKey, new(dbo4wallet.WalletHoldDbo))
	if err = tx.Get(ctx, holdRecord); err != nil {
		if record.IsNotFound(err) {
			return 0, 0, 0, fmt.Errorf("%w: hold %q not found", dbo4wallet.ErrHoldNotFound, req.HoldKey)
		}
		return 0, 0, 0, err
	}
	holdDbo := holdRecord.Data().(*dbo4wallet.WalletHoldDbo)
	if err = holdDbo.Validate(); err != nil {
		return 0, 0, 0, fmt.Errorf("invalid hold record: %w", err)
	}
	if holdDbo.State != dbo4wallet.HoldStateHeld {
		return 0, 0, 0, fmt.Errorf("%w: hold %q state is %s", dbo4wallet.ErrHoldNotFound, req.HoldKey, holdDbo.State)
	}
	if holdDbo.Currency != req.Currency {
		return 0, 0, 0, fmt.Errorf("%w: hold currency %s does not match %s", dbo4wallet.ErrScopeRefused, holdDbo.Currency, req.Currency)
	}
	if holdDbo.Scope != spec.Product {
		return 0, 0, 0, fmt.Errorf("%w: hold scope %s does not match %s", dbo4wallet.ErrScopeRefused, holdDbo.Scope, spec.Product)
	}

	// 4. Overdrawn calculation and mutation (M4 & M5: no clamping, checked arithmetic)
	if walletItem.Held < holdDbo.Amount {
		return 0, 0, 0, fmt.Errorf("inconsistent aggregate held: item held %d < hold amount %d", walletItem.Held, holdDbo.Amount)
	}
	if walletItem.Balance < math.MinInt+holdDbo.Amount {
		return 0, 0, 0, errors.New("balance underflow")
	}

	// overdrawn = h − min(h, max(0, B_before))
	bBefore := walletItem.Balance
	walletItem.Balance -= holdDbo.Amount
	walletItem.Held -= holdDbo.Amount

	coverable := 0
	if bBefore > 0 {
		coverable = bBefore
	}
	if coverable > holdDbo.Amount {
		coverable = holdDbo.Amount
	}
	overdrawn := holdDbo.Amount - coverable

	applyWalletItemBounds(&walletItem, req.Currency, spec.MaxOverdraft, nextSeq)

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	// 5. Update hold record
	holdDbo.State = dbo4wallet.HoldStateConsumed
	now := params.Started
	holdDbo.UpdatedAt = &now
	if err = tx.Set(ctx, holdRecord); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to update hold record: %w", err)
	}

	// 6. Insert transaction row
	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeDebit,
		Operation: dbo4wallet.OpCmCharge,
		Currency:  req.Currency,
		Amount:    -holdDbo.Amount,
		Balance:   walletItem.Balance,
		Scope:     spec.Product,
		Ref:       req.Ref,
		HoldKey:   req.HoldKey,
		Overdrawn: overdrawn,
		Seq:       walletItem.Seq,
	}
	txnDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, txnDbo.Overdrawn, txnDbo.Recovered)
	txnDbo.CreatedAt = params.Started
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
	}

	// 7. Insert idempotency record
	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          "consume",
		Operation:     dbo4wallet.OpCmCharge,
		Currency:      req.Currency,
		Amount:        holdDbo.Amount,
		TransactionID: txnEntry.ID,
	}
	idemDbo.CreatedAt = params.Started
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo)); err != nil {
		return 0, 0, 0, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}

	return walletItem.Balance, walletItem.Held, walletItem.Available(), nil
}
