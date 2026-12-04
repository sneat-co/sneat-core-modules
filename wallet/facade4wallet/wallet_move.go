package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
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

// ErrWithdrawalExceedsPaidIn means the top-up withdrawal exceeds the available
// headroom of paid-in cash plus released earnings, or the resulting gross
// outflow cannot be represented. Fail-closed.
var ErrWithdrawalExceedsPaidIn = errors.New("withdrawal exceeds paid-in cash for this currency")

// moveKind is the direction/semantics of a wallet move.
type moveKind int

const (
	moveCredit   moveKind = iota // add to balance (internal credit; e.g. stake refund)
	moveSpend                    // subtract from balance (internal spend; e.g. stake hold)
	moveWithdraw                 // subtract from balance AND cash-out, capped at cash-in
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
	// Product names the product wallet to move; is mandatory:
	// dbo4wallet.ProductSneat for the general wallet, dbo4wallet.ProductGames
	// for game coins. Core builds the wallet key.
	Product        string
	Currency       string
	Amount         int
	IdempotencyKey string // durable dedup; a replay is a no-op (ErrAlreadyProcessed)
	Operation      string // audit label recorded on the wallet transaction
}

func (r WalletMoveRequest) validate() error {
	_, err := r.resolve()
	return err
}

// errBadProduct reports a refused product wallet as a bad "product" field while
// keeping the cause (dbo4wallet.ErrScopedCurrencyNotAllowed, ErrGameCurrencyNotAllowed)
// matchable with errors.Is.
func errBadProduct(cause error) error {
	return fmt.Errorf("%w: %w", validation.NewErrBadRequestFieldValue("product", cause.Error()), cause)
}

// resolve validates the request and returns the wallet key it moves.
func (r WalletMoveRequest) resolve() (walletKey string, err error) {
	if r.Currency == "" {
		return "", validation.NewErrRequestIsMissingRequiredField("currency")
	}
	if walletKey, err = dbo4wallet.WalletKey(r.Product, r.Currency); err != nil {
		return "", errBadProduct(err)
	}
	if r.Amount <= 0 {
		return "", validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	if err = validateReceiptID("idempotencyKey", r.IdempotencyKey); err != nil {
		return "", err
	}
	return walletKey, nil
}

// validateReceiptLookupID checks a caller-supplied receipt ID: a valid
// document ID with no "%". DALGo stores "." as "%2E", so a literal "%" would
// let two distinct IDs ("order.1", "order%2E1") share one receipt.
//
// Receipts written before this check (unreleased 5179545 and earlier) could
// hold a "%" key; no production caller writes one (Codex review 2 searched
// sneat-go, paymentus and commitius), so no legacy lookup path is kept. The
// host's "refund:<provider ID>" keys forward Stripe IDs (re_…, ch_…, pi_…),
// which never contain "%" or "/", so they pass.
func validateReceiptLookupID(field, id string) error {
	if err := dbo4wallet.ValidateDocumentID(field, id); err != nil {
		return err
	}
	if err := record.ValidateStringID(id); err != nil {
		return validation.NewErrBadRequestFieldValue(field, err.Error())
	}
	return nil
}

// ForfeitKeyPrefix starts the idempotency key of every WalletMoveForfeit leg
// ("forfeit:{requestID}"), and only of those: a fixed credit or spend can
// never own a forfeit's receipt, so a forfeit replay matches only a forfeit.
const ForfeitKeyPrefix = "forfeit:"

// serviceWithdrawalPhaseKey matches the receipts of service-withdrawal phases
// ({wd_…}.{reserve|book|release|reverse}).
var serviceWithdrawalPhaseKey = regexp.MustCompile(`^wd_[0-9a-f]{64}\.`)

// validateReceiptID is validateReceiptLookupID for an ID an ordinary writer
// (credit, spend, withdraw, promo, purchase, provider out) records a receipt
// under. Three key spaces are reserved for receipts core derives itself:
// "back:" (provider outflow backs, back:{OutHandle}), "forfeit:" (forfeit
// legs) and service-withdrawal phase keys ({wd_…}.{phase}).
func validateReceiptID(field, id string) error {
	if err := validateReceiptLookupID(field, id); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(id, providerOutflowBackPrefix):
		return validation.NewErrBadRequestFieldValue(field, "must not start with "+providerOutflowBackPrefix+" (reserved for provider outflow backs)")
	case strings.HasPrefix(id, ForfeitKeyPrefix):
		return validation.NewErrBadRequestFieldValue(field, "must not start with "+ForfeitKeyPrefix+" (reserved for forfeit legs)")
	case serviceWithdrawalPhaseKey.MatchString(id):
		return validation.NewErrBadRequestFieldValue(field, "is reserved for service withdrawal phase receipts")
	}
	return nil
}

// anyAmount tells refuseMoveReplay to match a marker of any amount (a forfeit).
const anyAmount = -1

// ErrIdempotencyConflict is returned when an idempotency key was already used
// for a different product, currency or amount. It is NOT ErrAlreadyProcessed:
// the money requested now has not moved.
var ErrIdempotencyConflict = errors.New("wallet idempotency key already used with different details")

// refuseMoveReplay returns nil when the key is unused, ErrAlreadyProcessed (with
// the recorded amount) when
// the stored marker has the same kind, operation, product, currency and amount, and
// ErrIdempotencyConflict otherwise. A marker without a product field (an old
// marker) never equals a request, so it is always a conflict.
func refuseMoveReplay(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, id, idemKind, operation, product, currency string, amount int) (recorded int, err error) {
	marker := new(walletMoveIdempotencyDbo)
	err = tx.Get(ctx, record.NewRecordWithData(key, marker))
	if record.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to check wallet idempotency key: %w", err)
	}
	if marker.Kind != idemKind || marker.Operation != operation || marker.Product != product || marker.Currency != currency || (amount != anyAmount && marker.Amount != amount) {
		return 0, fmt.Errorf("%w: idempotencyKey=%s", ErrIdempotencyConflict, id)
	}
	return marker.Amount, fmt.Errorf("%w: idempotencyKey=%s", ErrAlreadyProcessed, id)
}

// moveIdempotencyKind is the marker Kind a move leaves behind.
func moveIdempotencyKind(kind moveKind) string {
	switch kind {
	case moveSpend:
		return "debit"
	case moveWithdraw:
		return "withdraw"
	default:
		return "credit"
	}
}

// walletMoveIdempotencyDbo is the dedup marker stored under IdempotencyKeysCollection.
type walletMoveIdempotencyDbo struct {
	with.CreatedAtField
	Kind      string `json:"kind" firestore:"kind"` // "debit" | "credit"
	Operation string `json:"operation,omitempty" firestore:"operation,omitempty"`
	Currency  string `json:"currency" firestore:"currency"`
	// Product names the product wallet that moved (empty: general wallet).
	Product string `json:"product,omitempty" firestore:"product,omitempty"`
	Amount  int    `json:"amount" firestore:"amount"`
	// BalanceDebitMinor is, on a provider outflow receipt (kind service-out),
	// the part of Amount debited from Balance; Amount minus it was the
	// shortfall. A give-back restores exactly this (founder, 2026-12-04).
	BalanceDebitMinor int `json:"balanceDebitMinor,omitempty" firestore:"balanceDebitMinor,omitempty"`
}

func (v *walletMoveIdempotencyDbo) Validate() error {
	if v.Currency == "" {
		return validation.NewErrRecordIsMissingRequiredField("currency")
	}
	if v.Product != "" {
		if err := dbo4wallet.ValidateProductSlug(v.Product); err != nil {
			return validation.NewErrBadRecordFieldValue("product", err.Error())
		}
	}
	if v.Amount == 0 && v.Kind != "debit" { // a debit of 0: a forfeit that found nothing
		return validation.NewErrRecordIsMissingRequiredField("amount")
	}
	if v.BalanceDebitMinor < 0 || v.BalanceDebitMinor > v.Amount {
		return validation.NewErrBadRecordFieldValue("balanceDebitMinor", "must be between zero and amount")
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
	return applyWalletMove(ctx, req, moveSpend, nil)
}

// CreditUserWallet credits req.Amount of req.Currency to the user's wallet,
// idempotently by req.IdempotencyKey (e.g. a stake refund). It returns
// ErrAlreadyProcessed on a replay, else the new balance. It deliberately does
// NOT touch CashIn — internal credits are not paid-in cash and are not withdrawable.
func CreditUserWallet(ctx facade.ContextWithUser, req WalletMoveRequest) (balance int, err error) {
	return applyWalletMove(ctx, req, moveCredit, nil)
}

// CreditUserWalletTx credits the authenticated user's existing wallet in tx.
// Read the purchase first, then stage the credit and the matching return receipt
// in this same transaction. Abort the transaction on any error. A duplicate
// key yields ErrAlreadyProcessed, just as for CreditUserWallet.
func CreditUserWalletTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, req WalletMoveRequest) (int, error) {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return 0, errors.New("wallet credit requires a user and a transaction")
	}
	return applyWalletMove(ctx, req, moveCredit, tx)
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
		// Game currencies cannot be withdrawn through payment rails.
		return 0, fmt.Errorf("%w: cannot withdraw %s", dbo4wallet.ErrGameCurrencyNotAllowed, req.Currency)
	}
	return applyWalletMove(ctx, req, moveWithdraw, nil)
}

func applyWalletMove(ctx facade.ContextWithUser, req WalletMoveRequest, kind moveKind, transaction dal.ReadwriteTransaction) (balance int, err error) {
	walletKey, err := req.resolve()
	if err != nil {
		return 0, err
	}
	worker := func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		balance, err = walletMoveTxWorker(ctx, tx, params, req, walletKey, kind)
		return err
	}
	if transaction == nil {
		err = dal4userus.RunUserWorker(ctx, true, worker)
	} else {
		err = dal4userus.RunUserWorkerTx(ctx, transaction, ctx.User(), true, worker)
	}
	return balance, err
}

func walletMoveTxWorker(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *dal4userus.UserWorkerParams,
	req WalletMoveRequest,
	walletKey string,
	kind moveKind,
) (balance int, err error) {
	item, err := writeWalletMove(ctx, tx, params, req, walletKey, kind, dal4wallet.NewTransactionID(params.Started))
	if err != nil {
		return 0, err
	}
	stageWalletBalance(params, walletKey, item)
	return item.Balance, nil
}

// stageWalletBalance stores item under walletKey (built by dbo4wallet.WalletKey).
func stageWalletBalance(params *dal4userus.UserWorkerParams, walletKey string, item dbo4wallet.WalletItem) {
	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	params.User.Data.Wallet[walletKey] = item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, item))
	params.User.Record.MarkAsChanged()
}

// writeWalletMove inserts the journal entry and its receipt. The caller stages the
// closing wallet balance once, after all movements in the transaction are known.
// It composes the three phases MoveUserWalletsTx runs separately: the marker
// read, the balance step and the inserts.
func writeWalletMove(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams,
	req WalletMoveRequest, walletKey string, kind moveKind, journalID string) (dbo4wallet.WalletItem, error) {
	idemKey := newWalletIdempotencyKey(params.User.ID, req.IdempotencyKey)
	_, err := refuseMoveReplay(ctx, tx, idemKey, req.IdempotencyKey, moveIdempotencyKind(kind), req.Operation, req.Product, req.Currency, req.Amount)
	if err != nil {
		return dbo4wallet.WalletItem{}, err
	}
	walletItem, err := stepWalletMove(params.User.Data.Wallet[walletKey], req, kind)
	if err != nil {
		return dbo4wallet.WalletItem{}, err
	}
	if err = insertWalletMove(ctx, tx, params, req, kind, walletItem.Balance, journalID); err != nil {
		return dbo4wallet.WalletItem{}, err
	}
	return walletItem, nil
}

// stepWalletMove applies one move to a wallet item in memory. It reads and
// writes nothing.
func stepWalletMove(walletItem dbo4wallet.WalletItem, req WalletMoveRequest, kind moveKind) (dbo4wallet.WalletItem, error) {
	switch kind {
	case moveCredit:
		if walletItem.Balance > math.MaxInt-req.Amount {
			return dbo4wallet.WalletItem{}, errors.New("wallet credit exceeds maximum balance")
		}
		walletItem.Balance += req.Amount
	case moveSpend:
		if walletItem.Balance < req.Amount {
			return dbo4wallet.WalletItem{}, fmt.Errorf("%w: have %d, need %d %s", ErrInsufficientFunds, walletItem.Balance, req.Amount, req.Currency)
		}
		walletItem.Balance -= req.Amount
	case moveWithdraw:
		if walletItem.Balance < req.Amount {
			return dbo4wallet.WalletItem{}, fmt.Errorf("%w: have %d, need %d %s", ErrInsufficientFunds, walletItem.Balance, req.Amount, req.Currency)
		}
		// Ceiling: top-ups + released earnings (owner, 2026-11-16), less top-up
		// outflows; see WalletItem.WithdrawableCents.
		if req.Amount > walletItem.WithdrawableCents() || walletItem.CashOut > math.MaxInt-req.Amount {
			return dbo4wallet.WalletItem{}, fmt.Errorf("%w: cashIn=%d earnedIn=%d cashOut=%d requested=%d %s", ErrWithdrawalExceedsPaidIn, walletItem.CashIn, walletItem.EarnedIn, walletItem.CashOut, req.Amount, req.Currency)
		}
		walletItem.Balance -= req.Amount
		walletItem.CashOut += req.Amount
	}
	return walletItem, nil
}

// insertWalletMove inserts the journal entry (closing balance) and the
// idempotency marker of one move. It reads nothing.
func insertWalletMove(ctx context.Context, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams,
	req WalletMoveRequest, kind moveKind, balance int, journalID string) error {
	txnType, txnAmount := dbo4wallet.TransactionTypeCredit, req.Amount
	if kind != moveCredit {
		txnType, txnAmount = dbo4wallet.TransactionTypeDebit, -req.Amount
	}
	txnDbo := &dbo4wallet.WalletTransactionDbo{
		Type:      txnType,
		Operation: req.Operation,
		Currency:  req.Currency,
		Product:   req.Product,
		Amount:    txnAmount,
		Balance:   balance,
	}
	txnDbo.CreatedAt = params.Started // explicit clock, not derived from the key ID
	// A forfeit of nothing moves no money: it writes its receipt only.
	if req.Amount > 0 {
		txnEntry := dal4wallet.NewTransactionEntry(params.User.ID, journalID, txnDbo)
		if err := tx.Insert(ctx, txnEntry.Record); err != nil {
			return fmt.Errorf("failed to insert wallet transaction: %w", err)
		}
	}

	idemDbo := &walletMoveIdempotencyDbo{Kind: moveIdempotencyKind(kind), Operation: req.Operation, Currency: req.Currency, Product: req.Product, Amount: req.Amount}
	idemDbo.CreatedAt = params.Started
	if err := tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey(params.User.ID, req.IdempotencyKey), idemDbo)); err != nil {
		return fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}
	return nil
}
