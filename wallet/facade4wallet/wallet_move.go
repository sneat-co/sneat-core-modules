package facade4wallet

import (
	"errors"
	"fmt"
	"math"
	"strings"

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

// ErrInsufficientFunds is returned by SpendFromUserWallet / WithdrawFromUserWallet
// when the wallet balance for the currency is below the requested amount.
var ErrInsufficientFunds = errors.New("insufficient wallet balance")

// ErrWithdrawalExceedsPaidIn is returned by WithdrawFromUserWallet when the
// withdrawal would push cumulative cash-out above cumulative cash-in for the
// currency — i.e. the user would withdraw more than they actually paid in
// (float-integrity / AML). Fail-closed.
var ErrWithdrawalExceedsPaidIn = errors.New("withdrawal exceeds paid-in cash for this currency")

// moveKind is the direction/semantics of a wallet move.
type moveKind int

const (
	moveCredit          moveKind = iota // add to balance (internal credit; e.g. stake refund)
	moveSpend                           // subtract from balance (internal spend; e.g. stake hold)
	moveWithdraw                        // subtract from balance AND cash-out, capped at cash-in
	moveProviderOutflow                 // mandatory provider outflow: deducts in full, raises CashOut, balance can go negative
)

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
	Ref            string // optional reference / ledger entry ID
	WriteOff       bool   // credit only: write-off cannot exceed max(0, -Balance)
	ExpectedSeq    *int   // optional expected sequence; mismatch returns ErrWalletStale
}

func (r WalletMoveRequest) validate() error {
	if r.Operation == dbo4wallet.ProviderReturnOperation || r.Operation == dbo4wallet.ProviderReturnCorrectionOperation || strings.HasPrefix(r.Ref, "wallet_withdrawal_absorbed:") || strings.HasPrefix(r.IdempotencyKey, "cm:wallet_withdrawal_absorbed:") {
		return ErrProviderWalletExecutionRequired
	}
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
	Kind          string `json:"kind" firestore:"kind"` // "debit" | "credit" | "withdraw" | "provider_outflow" | "hold" | "release" | "consume"
	Operation     string `json:"operation,omitempty" firestore:"operation,omitempty"`
	Currency      string `json:"currency" firestore:"currency"`
	Amount        int    `json:"amount" firestore:"amount"`
	TransactionID string `json:"transactionID,omitempty" firestore:"transactionID,omitempty"`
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

func newWalletIdempotencyKey(userID, idemKey string) *record.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return record.NewKeyWithParentAndID(userWalletKey, IdempotencyKeysCollection, idemKey)
}

// SpendFromUserWallet debits req.Amount of req.Currency from the user's wallet,
// idempotently by req.IdempotencyKey. It returns ErrInsufficientFunds when the
// balance is below the amount, or ErrAlreadyProcessed when the key was already
// applied (the money already moved). On success it returns the new balance.
func SpendFromUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	return applyWalletMove(ctx, req, moveSpend)
}

// CreditUserWallet credits req.Amount of req.Currency to the user's wallet,
// idempotently by req.IdempotencyKey (e.g. a stake refund). It returns
// ErrAlreadyProcessed on a replay, else the new balance. It deliberately does
// NOT touch CashIn — internal credits are not paid-in cash and are not withdrawable.
func CreditUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	return applyWalletMove(ctx, req, moveCredit)
}

// WithdrawFromUserWallet records the wallet side of money leaving to an external
// destination — in practice a REFUND of a prior top-up (full or partial: req.Amount
// is the concrete refunded amount the rail actually reversed). It debits the
// spendable balance AND increments cumulative cash-out, enforcing the
// float-integrity invariant — a user can only get back money they actually paid in.
// It returns ErrInsufficientFunds when the balance is too low (credits already
// spent/held), ErrWithdrawalExceedsPaidIn when cash-out would exceed cash-in, or
// ErrAlreadyProcessed on a replay. Idempotent by req.IdempotencyKey. The rail-side
// refund (refundStarPayment / Stripe refund; "0 = full" is a rail convention
// resolved before this call) is the host's concern.
func WithdrawFromUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	if dbo4wallet.IsGameCurrency(req.Currency) {
		// A game currency (e.g. coins) is non-cashable. This is already implied
		// (it never accrues CashIn, so the CashOut ≤ CashIn invariant would fail),
		// but reject it explicitly so the boundary is obvious and cannot be
		// bypassed by any future CashIn write.
		return 0, fmt.Errorf("%w: cannot withdraw %s", dbo4wallet.ErrGameCurrencyNotAllowed, req.Currency)
	}
	return applyWalletMove(ctx, req, moveWithdraw)
}

// RecordProviderOutflow records a mandatory payment provider outflow (an out-of-band
// refund or dispute withdrawal). It is never refused for insufficient funds: it deducts
// in full, raises CashOut, and allows Balance to go negative, setting OverdraftLimit
// to -Balance. It records overdrawn on the transaction row.
// Game currencies are rejected (game currency never leaves through a provider).
func RecordProviderOutflow(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	if dbo4wallet.IsGameCurrency(req.Currency) {
		return 0, fmt.Errorf("%w: cannot record provider outflow for %s", dbo4wallet.ErrGameCurrencyNotAllowed, req.Currency)
	}
	return applyWalletMove(ctx, req, moveProviderOutflow)
}

func applyWalletMove(ctx facade.ContextWithUser, req WalletMoveRequest, kind moveKind) (balance int, err error) {
	// The owning executor prohibits new ordinary absorption credits, but cannot
	// revoke an already committed credit's durable public replay contract.
	if kind == moveCredit && req.Operation == dbo4wallet.OpCmCredit && strings.HasPrefix(req.IdempotencyKey, "cm:wallet_withdrawal_absorbed:") {
		err = dal4userus.RunUserWorker(ctx, true, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
			idx := record.NewRecordWithData(newWalletIdempotencyKey(p.User.ID, req.IdempotencyKey), new(walletMoveIdempotencyDbo))
			exists, readErr := providerGet(c, tx, idx)
			if readErr != nil {
				return readErr
			}
			if !exists {
				return ErrProviderWalletExecutionRequired
			}
			marker := idx.Data().(*walletMoveIdempotencyDbo)
			if marker.TransactionID == "" || marker.Kind != "credit" || marker.Currency != req.Currency || marker.Operation != req.Operation || marker.Amount != req.Amount {
				return ErrProviderWalletEvidence
			}
			entry := dal4wallet.NewTransactionEntry(p.User.ID, marker.TransactionID, new(dbo4wallet.WalletTransactionDbo))
			if readErr = tx.Get(c, entry.Record); readErr != nil {
				return readErr
			}
			m := providerMove(req.IdempotencyKey, entry.ID, entry.Data)
			source := dbo4wallet.ProviderWalletSource{Currency: req.Currency, Amount: req.Amount, OutflowRef: strings.TrimPrefix(req.Ref, "wallet_withdrawal_absorbed:")}
			if req.WriteOff || req.Amount <= 0 || !dbo4wallet.IsScopedCurrency(req.Currency) || (m.Data.Result != nil && !validProviderWalletResult(&m.Data)) || m.Data.Validate() != nil || !validProviderAbsorption(source, m) || m.Data.Ref != req.Ref {
				return ErrProviderWalletEvidence
			}
			return fmt.Errorf("%w: idempotencyKey=%s", ErrAlreadyProcessed, req.IdempotencyKey)
		})
		return 0, err
	}
	if err = req.validate(); err != nil {
		return 0, err
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, err = walletMoveTxWorker(ctx, tx, params, req, kind)
		return err
	})
	return balance, err
}

func isCmOperation(op string) bool {
	return strings.HasPrefix(op, "cm-")
}

func isMoneyInOperation(op string) bool {
	return op == dbo4wallet.TopupOperation || strings.HasPrefix(op, "topup") || strings.HasPrefix(op, "money_in")
}

func isRequestedWithdrawalOperation(op string) bool {
	switch op {
	case "wallet_refund", "refund", "withdrawal", "requested_refund":
		return true
	default:
		return false
	}
}

func isProviderOutflowOperation(op string) bool {
	switch op {
	case "dispute_withdrawal", "out_of_band_refund", "chargeback", "dispute_outflow", "provider_outflow":
		return true
	default:
		return false
	}
}

func walletMoveTxWorker(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req WalletMoveRequest,
	kind moveKind,
) (balance int, err error) {
	userID := params.User.ID

	// Scope and game currency guards (M1)
	var spec dbo4wallet.ScopeSpec
	isScoped := dbo4wallet.IsScopedCurrency(req.Currency)
	if isScoped {
		switch kind {
		case moveSpend:
			// Direct/free-standing spend is forbidden for scoped currency (§4.2, §4.10)
			return 0, fmt.Errorf("%w: direct spend not allowed for scoped currency %s", dbo4wallet.ErrScopedCurrencyNotAllowed, req.Currency)
		case moveCredit:
			// Scoped credit must be bound to OpCmCredit
			if req.Operation != dbo4wallet.OpCmCredit {
				return 0, fmt.Errorf("%w: scoped credit must use operation %q, got %q", dbo4wallet.ErrScopedCurrencyNotAllowed, dbo4wallet.OpCmCredit, req.Operation)
			}
			spec, err = dbo4wallet.ValidateScopeMove(req.Currency, req.Operation)
			if err != nil {
				return 0, err
			}
		case moveWithdraw:
			spec, err = dbo4wallet.ValidateScopeMove(req.Currency, req.Operation)
			if err != nil {
				return 0, err
			}
			if !spec.RefundableToOriginalMethod {
				return 0, fmt.Errorf("%w: refund not permitted for scope %s", dbo4wallet.ErrScopedCurrencyNotAllowed, spec.Product)
			}
			if isMoneyInOperation(req.Operation) || isCmOperation(req.Operation) || !isRequestedWithdrawalOperation(req.Operation) || isProviderOutflowOperation(req.Operation) {
				return 0, fmt.Errorf("%w: invalid withdrawal operation %q", dbo4wallet.ErrScopedCurrencyNotAllowed, req.Operation)
			}
		case moveProviderOutflow:
			spec, err = dbo4wallet.ValidateScopeMove(req.Currency, req.Operation)
			if err != nil {
				return 0, err
			}
			if isMoneyInOperation(req.Operation) || isCmOperation(req.Operation) || !isProviderOutflowOperation(req.Operation) || isRequestedWithdrawalOperation(req.Operation) {
				return 0, fmt.Errorf("%w: invalid provider outflow operation %q", dbo4wallet.ErrScopedCurrencyNotAllowed, req.Operation)
			}
		}
	} else if dbo4wallet.IsGameCurrency(req.Currency) {
		if kind == moveWithdraw || kind == moveProviderOutflow {
			return 0, fmt.Errorf("%w: cannot withdraw or outflow game currency %s", dbo4wallet.ErrGameCurrencyNotAllowed, req.Currency)
		}
	}

	// 1. Durable idempotency lookup first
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

	// 2. ExpectedSeq check after idempotency lookup (M3: required for new CM mutation)
	isCmIntent := isScoped && kind == moveCredit && req.Operation == dbo4wallet.OpCmCredit
	if isCmIntent {
		if req.ExpectedSeq == nil || *req.ExpectedSeq != walletItem.Seq {
			return 0, fmt.Errorf("%w: expected seq missing or mismatch", dbo4wallet.ErrWalletStale)
		}
	} else {
		if req.ExpectedSeq != nil && *req.ExpectedSeq != walletItem.Seq {
			return 0, fmt.Errorf("%w: expected seq %d, have %d", dbo4wallet.ErrWalletStale, *req.ExpectedSeq, walletItem.Seq)
		}
	}
	nextSeq, err := checkNextSeq(walletItem.Seq)
	if err != nil {
		return 0, err
	}

	// 3. WriteOff credit check (§4.10): refused with stale above max(0, -Balance)
	if req.WriteOff {
		maxWriteOff := 0
		if walletItem.Balance < 0 {
			maxWriteOff = -walletItem.Balance
		}
		if req.Amount > maxWriteOff {
			return 0, fmt.Errorf("%w: write-off %d exceeds negative balance %d", dbo4wallet.ErrWalletStale, req.Amount, maxWriteOff)
		}
	}

	walletItem, txnDbo, idemKind, err := calculateWalletMove(req, kind, spec, isScoped, walletItem, nextSeq)
	if err != nil {
		return 0, err
	}

	params.User.Data.Wallet[req.Currency] = walletItem
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, walletItem))
	params.User.Record.MarkAsChanged()

	txnDbo.CreatedAt = params.Started // explicit clock, not derived from the key ID
	txnEntry := dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txnDbo)
	if err = tx.Insert(ctx, txnEntry.Record); err != nil {
		return 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
	}

	idemDbo := &walletMoveIdempotencyDbo{
		Kind:          idemKind,
		Operation:     req.Operation,
		Currency:      req.Currency,
		Amount:        req.Amount,
		TransactionID: txnEntry.ID,
	}
	idemDbo.CreatedAt = params.Started
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, idemDbo)); err != nil {
		return 0, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}
	return walletItem.Balance, nil
}

// calculateWalletMove stages the existing native arithmetic without database I/O.
// Callers validate scope, idempotency and sequence before applying its values.
func calculateWalletMove(req WalletMoveRequest, kind moveKind, spec dbo4wallet.ScopeSpec, isScoped bool, walletItem dbo4wallet.WalletItem, nextSeq int) (dbo4wallet.WalletItem, *dbo4wallet.WalletTransactionDbo, string, error) {
	bBefore := walletItem.Balance
	recovered := 0
	overdrawn := 0
	txnType := dbo4wallet.TransactionTypeCredit
	txnAmount := req.Amount
	idemKind := "credit"

	switch kind {
	case moveCredit:
		if walletItem.Balance > math.MaxInt-req.Amount {
			return dbo4wallet.WalletItem{}, nil, "", errors.New("balance overflow on credit")
		}
		walletItem.Balance += req.Amount
		if bBefore < 0 {
			rec := -bBefore
			if req.Amount < rec {
				rec = req.Amount
			}
			recovered = rec
		}
	case moveSpend:
		if walletItem.Balance < req.Amount {
			return dbo4wallet.WalletItem{}, nil, "", fmt.Errorf("%w: have %d, need %d %s", ErrInsufficientFunds, walletItem.Balance, req.Amount, req.Currency)
		}
		// Invariant: req.Amount > 0 and Balance >= req.Amount > 0, so Balance - req.Amount >= 0 (no underflow possible).
		walletItem.Balance -= req.Amount
		txnType = dbo4wallet.TransactionTypeDebit
		txnAmount = -req.Amount
		idemKind = "debit"
	case moveWithdraw:
		// M2: Check Available (cannot spend an open hold) and Withdrawable
		if walletItem.Available() < req.Amount {
			return dbo4wallet.WalletItem{}, nil, "", fmt.Errorf("%w: have available %d, need %d %s", ErrInsufficientFunds, walletItem.Available(), req.Amount, req.Currency)
		}
		withdrawable := walletItem.WithdrawableCents()
		if req.Amount > withdrawable {
			return dbo4wallet.WalletItem{}, nil, "", fmt.Errorf("%w: cashIn=%d cashOut=%d requested=%d %s", ErrWithdrawalExceedsPaidIn, walletItem.CashIn, walletItem.CashOut, req.Amount, req.Currency)
		}
		// Invariant: Balance >= Available() >= req.Amount > 0, so Balance - req.Amount >= 0 (no underflow possible).
		// Invariant: req.Amount <= withdrawable <= CashIn - CashOut <= math.MaxInt - CashOut, so CashOut + req.Amount <= math.MaxInt (no overflow possible).
		walletItem.Balance -= req.Amount
		walletItem.CashOut += req.Amount
		txnType = dbo4wallet.TransactionTypeDebit
		txnAmount = -req.Amount
		idemKind = "withdraw"
	case moveProviderOutflow:
		if walletItem.Balance < math.MinInt+req.Amount {
			return dbo4wallet.WalletItem{}, nil, "", errors.New("balance underflow on provider outflow")
		}
		if walletItem.CashOut > math.MaxInt-req.Amount {
			return dbo4wallet.WalletItem{}, nil, "", errors.New("cashOut overflow on provider outflow")
		}
		walletItem.Balance -= req.Amount
		walletItem.CashOut += req.Amount
		coverable := 0
		if bBefore > 0 {
			coverable = bBefore
		}
		if coverable > req.Amount {
			coverable = req.Amount
		}
		overdrawn = req.Amount - coverable
		txnType = dbo4wallet.TransactionTypeDebit
		txnAmount = -req.Amount
		idemKind = "provider_outflow"
	}

	maxOverdraft := 0
	if isScoped {
		maxOverdraft = spec.MaxOverdraft
	}
	applyWalletItemBounds(&walletItem, req.Currency, maxOverdraft, nextSeq)

	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      txnType,
		Operation: req.Operation,
		Currency:  req.Currency,
		Amount:    txnAmount,
		Balance:   walletItem.Balance,
		Ref:       req.Ref,
		Seq:       walletItem.Seq,
		Overdrawn: overdrawn,
		Recovered: recovered,
	}
	if isScoped {
		txnDbo.Scope = spec.Product
	}
	txnDbo.Result = dbo4wallet.NewWalletMoveResult(walletItem, txnDbo.Overdrawn, txnDbo.Recovered)
	return walletItem, txnDbo, idemKind, nil
}
