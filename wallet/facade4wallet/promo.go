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
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
	"github.com/strongo/validation"
)

// Promo vouchers (owner, 2026-11-16). A promo credit is gifted money kept in the
// shared wallet next to — never inside — the paid Balance. A purchase uses promo
// credits first (soonest expiry first), then the paid Balance; a card tops up
// only the rest. A cancel puts the promo part back onto the same credits (with
// their original expiry) and the paid part back onto the Balance. Promo money is
// never withdrawn and never refunded to a card: WithdrawFromUserWallet and every
// VAT figure read only Balance, CashIn and CashOut.

const (
	PromoGrantOperation     = "promo-grant"
	PurchaseCancelOperation = "purchase-cancel"
)

var (
	// ErrPromoCreditsFull refuses a grant when the currency already holds
	// dbo4wallet.MaxPromoCreditsPerCurrency credits.
	ErrPromoCreditsFull = errors.New("the wallet already holds the maximum number of promo credits")
	// ErrPurchaseNotFound is returned by a cancel of an unknown purchase key.
	ErrPurchaseNotFound = errors.New("wallet purchase not found")
	// ErrPurchaseConflict is returned when a purchase idempotency key is
	// replayed with a different price or currency, or already belongs to a
	// non-purchase record.
	ErrPurchaseConflict = errors.New("wallet purchase key already used with different details")
	// ErrPurchaseCancelled is returned when a purchase idempotency key is
	// replayed after the purchase was cancelled.
	ErrPurchaseCancelled = errors.New("wallet purchase was cancelled")
	// ErrPromoCreditMissing is returned by a cancel when a promo credit used by
	// the purchase is absent from the wallet (not pruned in this transaction)
	// and has no matching grant idempotency record.
	ErrPromoCreditMissing = errors.New("promo credit used by the purchase is missing")
	// ErrPromoCreditInconsistent is returned by a cancel when a live promo credit
	// has less redeemed amount than the purchase claims to have used (a damaged record).
	ErrPromoCreditInconsistent = errors.New("promo credit redeemed amount is less than the purchase used")
)

// GrantPromoCreditRequest grants one promo credit. IdempotencyKey is also the
// credit's ID, e.g. "invitus:gift:{inviteID}": the key lives under the user's
// wallet, so the same key grants at most once per person.
type GrantPromoCreditRequest struct {
	// Product names the product wallet that receives the credit; is
	// mandatory (dbo4wallet.ProductSneat is the general wallet).
	Product        string
	Currency       string
	Amount         int
	Source         dbo4wallet.PromoSource
	ExpiresAt      *time.Time
	IdempotencyKey string
}

func (r GrantPromoCreditRequest) validate() error {
	_, err := r.resolve()
	return err
}

// resolve validates the request and returns the wallet key it credits.
func (r GrantPromoCreditRequest) resolve() (walletKey string, err error) {
	if walletKey, err = dbo4wallet.WalletKey(r.Product, r.Currency); err != nil {
		return "", errBadProduct(err)
	}
	if r.Amount <= 0 {
		return "", validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	if err = validateReceiptID("idempotencyKey", r.IdempotencyKey); err != nil {
		return "", err
	}
	if len(r.IdempotencyKey) > dbo4wallet.MaxPromoCreditIDLength {
		return "", validation.NewErrBadRequestFieldValue("idempotencyKey",
			fmt.Sprintf("is longer than %d bytes", dbo4wallet.MaxPromoCreditIDLength))
	}
	return walletKey, nil
}

// PrunedPromoCredit reports an expired promo credit removed from the wallet
// during a promo write. It is an in-memory value returned in result structs so
// callers can log it after the transaction commits.
type PrunedPromoCredit struct {
	CreditID  string
	Remaining int
}

// GrantPromoCreditResult is the in-memory result of GrantPromoCreditTx.
// PrunedPromoCredits lists any expired credits pruned during the grant so the
// caller can log them after the transaction commits.
type GrantPromoCreditResult struct {
	PromoAmount        int
	PrunedPromoCredits []PrunedPromoCredit
}

// GrantPromoCredit adds a promo credit to the user's wallet in its own
// transaction. It returns the new PromoAmount, or ErrAlreadyProcessed on a replay.
func GrantPromoCredit(ctx facade.ContextWithUser, req GrantPromoCreditRequest) (promoAmount int, err error) {
	if err = req.validate(); err != nil {
		return 0, err
	}
	var (
		userID string
		result GrantPromoCreditResult
	)
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		userID = params.User.ID
		result, err = GrantPromoCreditTx(ctx, tx, params, req)
		return err
	})
	if err != nil {
		return 0, err
	}
	logPrunedPromoCredits(ctx, userID, result.PrunedPromoCredits)
	return result.PromoAmount, nil
}

// GrantPromoCreditTx is GrantPromoCredit inside the caller's user worker.
// Callers must run at most one wallet operation per transaction, before any
// caller write (Firestore forbids read-after-write in a transaction and rejects
// duplicate update field paths such as wallet.{currency}).
// GrantPromoCreditTx does not log; the caller must log result.PrunedPromoCredits
// after the transaction commits.
func GrantPromoCreditTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req GrantPromoCreditRequest) (result GrantPromoCreditResult, err error) {
	walletKey, err := req.resolve()
	if err != nil {
		return result, err
	}
	idemKey := newWalletIdempotencyKey(params.User.ID, req.IdempotencyKey)
	if _, err = refuseMoveReplay(ctx, tx, idemKey, req.IdempotencyKey, PromoGrantOperation, PromoGrantOperation, req.Product, req.Currency, req.Amount); err != nil {
		return result, err
	}
	now := dbo4wallet.CanonicalTime(params.Started)
	credit := dbo4wallet.PromoCredit{
		ID:        req.IdempotencyKey,
		Amount:    req.Amount,
		Remaining: req.Amount,
		Currency:  req.Currency,
		Source:    req.Source,
		GrantedAt: now,
		ExpiresAt: dbo4wallet.CanonicalTimePtr(req.ExpiresAt),
	}
	if err = credit.Validate(); err != nil {
		return result, validation.NewErrBadRequestFieldValue("promoCredit", err.Error())
	}
	item := walletItemOf(params, walletKey)
	pruned := pruneExpiredPromoCredits(&item, now)
	if len(item.Promos) >= dbo4wallet.MaxPromoCreditsPerCurrency {
		return result, fmt.Errorf("%w: %d %s credits", ErrPromoCreditsFull, len(item.Promos), req.Currency)
	}
	if item.PromoAmount > math.MaxInt-req.Amount {
		return result, errors.New("promo grant exceeds maximum promo amount")
	}
	item.Promos = append(cloneCredits(item.Promos), credit)
	item.PromoAmount += req.Amount
	uses := []dbo4wallet.PromoUse{{CreditID: credit.ID, Amount: req.Amount}}
	txn := &dbo4wallet.WalletTransactionDbo{
		Type:        dbo4wallet.TransactionTypeCredit,
		Operation:   PromoGrantOperation,
		Currency:    req.Currency,
		Product:     req.Product,
		Balance:     item.Balance,
		PromoAmount: req.Amount,
		PromoUses:   uses,
	}
	if _, err = writeWalletItemAndTransaction(ctx, tx, params, walletKey, item, txn); err != nil {
		return result, err
	}
	idem := &walletMoveIdempotencyDbo{Kind: PromoGrantOperation, Operation: PromoGrantOperation, Currency: req.Currency, Product: req.Product, Amount: req.Amount}
	idem.CreatedAt = now
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, idem)); err != nil {
		return result, fmt.Errorf("failed to record wallet idempotency key: %w", err)
	}
	result.PromoAmount = item.PromoAmount
	result.PrunedPromoCredits = pruned
	return result, nil
}

// WalletPurchaseRequest pays Price of Currency from the wallet.
type WalletPurchaseRequest struct {
	// Product names the product wallet that pays; is mandatory
	// (dbo4wallet.ProductSneat is the general wallet). A purchase never reaches another product's money.
	Product        string
	Currency       string
	Price          int
	IdempotencyKey string // e.g. "askstage:show:{space}:{show}:fee:{level}"
	Operation      string // audit label on the wallet transaction
}

// resolve validates the request and returns the wallet key that pays.
func (r WalletPurchaseRequest) resolve() (walletKey string, err error) {
	if r.Currency == "" {
		return "", validation.NewErrRequestIsMissingRequiredField("currency")
	}
	if dbo4wallet.IsGameCurrency(r.Currency) {
		// A purchase may be card-funded (PurchaseSplit.Card), and non-cash
		// currencies (BONUS, COIN, TEST_XTR) never meet a card.
		return "", fmt.Errorf("%w: %w", validation.NewErrBadRequestFieldValue("currency", dbo4wallet.ErrGameCurrencyNotAllowed.Error()), dbo4wallet.ErrGameCurrencyNotAllowed)
	}
	if walletKey, err = dbo4wallet.WalletKey(r.Product, r.Currency); err != nil {
		return "", errBadProduct(err)
	}
	if r.Price <= 0 {
		return "", validation.NewErrBadRequestFieldValue("price", "must be a positive magnitude")
	}
	if err = validateReceiptID("idempotencyKey", r.IdempotencyKey); err != nil {
		return "", err
	}
	return walletKey, nil
}

// PurchaseSplit is how a price is paid: Promo + Paid + Card = price.
type PurchaseSplit struct {
	Promo     int // from promo credits
	Paid      int // from the paid Balance
	Card      int // still missing: the card tops this up first
	PromoUses []dbo4wallet.PromoUse
}

// SplitPurchase computes the split of price for a wallet item at now without
// changing it: promo credits first, soonest expiry first, never more than the
// price; then the paid Balance; the rest is the card's.
func SplitPurchase(item dbo4wallet.WalletItem, price int, now time.Time) (split PurchaseSplit) {
	due := price
	for _, i := range dbo4wallet.PromoSpendOrder(item.Promos, now) {
		if due == 0 {
			break
		}
		use := min(item.Promos[i].Remaining, due)
		split.PromoUses = append(split.PromoUses, dbo4wallet.PromoUse{CreditID: item.Promos[i].ID, Amount: use})
		split.Promo += use
		due -= use
	}
	split.Paid = min(max(item.Balance, 0), due)
	split.Card = due - split.Paid
	return split
}

// WalletPurchaseResult is the split that was applied and the wallet after it.
// PrunedPromoCredits lists any expired credits pruned during the write so
// callers of the Tx variants can log them after the transaction commits.
// On CancelWalletPurchase, ForfeitedPromo reports any promo amount from the
// cancelled purchase that was not restored because its credit had expired or
// was absent when the cancel ran; MissingPromoCredits lists the IDs and
// MissingPromoUses lists the credit IDs and amounts of forfeited credits that
// were absent before this transaction's pruning (with an existing grant
// idempotency record).
type WalletPurchaseResult struct {
	PurchaseSplit
	Balance             int
	PromoAmount         int
	ForfeitedPromo      int
	MissingPromoCredits []string
	MissingPromoUses    []dbo4wallet.PromoUse
	PrunedPromoCredits  []PrunedPromoCredit
}

// PayFromWallet pays a purchase in its own transaction. When promo credits and
// the paid Balance together fall short it changes nothing, returns the split
// (Card = the top-up needed) and ErrInsufficientFunds. A replay returns
// ErrAlreadyProcessed.
func PayFromWallet(ctx facade.ContextWithUser, req WalletPurchaseRequest) (result WalletPurchaseResult, err error) {
	var userID string
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		userID = params.User.ID
		result, err = PayFromWalletTx(ctx, tx, params, req)
		return err
	})
	if err == nil {
		logPrunedPromoCredits(ctx, userID, result.PrunedPromoCredits)
	}
	return result, err
}

// PayFromWalletTx is PayFromWallet inside the caller's user worker, so a
// product's own write (e.g. publishing a show) can commit with the payment.
// Callers must run at most one wallet operation per transaction, before any
// caller write (Firestore forbids read-after-write in a transaction and rejects
// duplicate update field paths such as wallet.{currency}).
// PayFromWalletTx does not log; the caller must log result.PrunedPromoCredits
// after the transaction commits.
func PayFromWalletTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req WalletPurchaseRequest) (result WalletPurchaseResult, err error) {
	walletKey, err := req.resolve()
	if err != nil {
		return result, err
	}
	idemKey := newWalletIdempotencyKey(params.User.ID, req.IdempotencyKey)
	existing := new(dbo4wallet.WalletPurchaseDbo)
	if err = tx.Get(ctx, record.NewRecordWithData(idemKey, existing)); err == nil {
		if existing.Kind != dbo4wallet.WalletPurchaseKind || existing.Currency != req.Currency || existing.Product != req.Product || existing.Amount != req.Price {
			return result, fmt.Errorf("%w: idempotencyKey=%s", ErrPurchaseConflict, req.IdempotencyKey)
		}
		if existing.CancelledAt != nil {
			return result, fmt.Errorf("%w: idempotencyKey=%s", ErrPurchaseCancelled, req.IdempotencyKey)
		}
		return result, fmt.Errorf("%w: idempotencyKey=%s", ErrAlreadyProcessed, req.IdempotencyKey)
	} else if !record.IsNotFound(err) {
		return result, fmt.Errorf("failed to read wallet purchase: %w", err)
	}
	now := dbo4wallet.CanonicalTime(params.Started)
	item := walletItemOf(params, walletKey)
	pruned := pruneExpiredPromoCredits(&item, now)
	result.PurchaseSplit = SplitPurchase(item, req.Price, now)
	result.Balance, result.PromoAmount = item.Balance, item.PromoAmount
	if result.Card > 0 {
		return result, fmt.Errorf("%w: price %d, promo %d, paid %d, card top-up %d %s",
			ErrInsufficientFunds, req.Price, result.Promo, result.Paid, result.Card, req.Currency)
	}
	item.Promos = cloneCredits(item.Promos)
	for _, use := range result.PromoUses {
		c := &item.Promos[indexOfCredit(item.Promos, use.CreditID)] // the split took it from this list
		c.Redeemed += use.Amount
		c.Remaining -= use.Amount
	}
	item.PromoAmount -= result.Promo
	item.Balance -= result.Paid
	txn := &dbo4wallet.WalletTransactionDbo{
		Type:        dbo4wallet.TransactionTypeDebit,
		Operation:   req.Operation,
		Currency:    req.Currency,
		Product:     req.Product,
		Amount:      -result.Paid,
		Balance:     item.Balance,
		PromoAmount: -result.Promo,
		PromoUses:   result.PromoUses,
	}
	var txnID string
	if txnID, err = writeWalletItemAndTransaction(ctx, tx, params, walletKey, item, txn); err != nil {
		return result, err
	}
	purchase := &dbo4wallet.WalletPurchaseDbo{
		CreatedAt:     now,
		Kind:          dbo4wallet.WalletPurchaseKind,
		Operation:     req.Operation,
		Currency:      req.Currency,
		Product:       req.Product,
		Amount:        req.Price,
		PaidAmount:    result.Paid,
		PromoAmount:   result.Promo,
		PromoUses:     result.PromoUses,
		TransactionID: txnID,
	}
	if err = tx.Insert(ctx, record.NewRecordWithData(idemKey, purchase)); err != nil {
		return result, fmt.Errorf("failed to record wallet purchase: %w", err)
	}
	result.Balance, result.PromoAmount = item.Balance, item.PromoAmount
	result.PrunedPromoCredits = pruned
	return result, nil
}

// CancelWalletPurchaseRequest cancels the purchase made under PurchaseKey.
type CancelWalletPurchaseRequest struct {
	PurchaseKey string
	Operation   string // audit label; PurchaseCancelOperation when empty
}

// CancelWalletPurchase returns a purchase in its own transaction: each promo
// use whose credit is still alive (not expired and not pruned) goes back onto
// the same credit (keeping its original expiry), and the paid part goes back
// onto the Balance. If a PromoUse's credit expired and is pruned by this
// transaction, that promo part is legitimately forfeited. If a credit is
// already absent when the cancel starts, the cancel checks its grant
// idempotency record before any write: without that record it fails closed with
// ErrPromoCreditMissing; with that record it forfeits that promo part, restores
// the paid part atomically, logs a warning after commit, and lists the credit
// in WalletPurchaseResult.MissingPromoCredits and MissingPromoUses. If a live
// credit has less redeemed amount than the purchase used, it fails closed with
// ErrPromoCreditInconsistent. Nothing goes to a card. A second cancel returns
// ErrAlreadyProcessed; an unknown key returns ErrPurchaseNotFound.
func CancelWalletPurchase(ctx facade.ContextWithUser, req CancelWalletPurchaseRequest) (result WalletPurchaseResult, err error) {
	var userID string
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		userID = params.User.ID
		result, err = CancelWalletPurchaseTx(ctx, tx, params, req)
		return err
	})
	if err == nil {
		logPrunedPromoCredits(ctx, userID, result.PrunedPromoCredits)
		logMissingPromoCredits(ctx, userID, req.PurchaseKey, result.MissingPromoUses)
	}
	return result, err
}

// CancelWalletPurchaseTx is CancelWalletPurchase inside the caller's user worker.
// Callers must run at most one wallet operation per transaction, before any
// caller write (Firestore forbids read-after-write in a transaction and rejects
// duplicate update field paths such as wallet.{currency}).
// CancelWalletPurchaseTx does not log; the caller must log
// result.PrunedPromoCredits and result.MissingPromoUses after the transaction
// commits.
func CancelWalletPurchaseTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req CancelWalletPurchaseRequest) (result WalletPurchaseResult, err error) {
	if err = validateReceiptLookupID("purchaseKey", req.PurchaseKey); err != nil {
		return result, err
	}
	if req.Operation == "" {
		req.Operation = PurchaseCancelOperation
	}
	purchase := new(dbo4wallet.WalletPurchaseDbo)
	purchaseRecord := record.NewRecordWithData(newWalletIdempotencyKey(params.User.ID, req.PurchaseKey), purchase)
	if err = tx.Get(ctx, purchaseRecord); err != nil {
		if record.IsNotFound(err) {
			return result, fmt.Errorf("%w: %s", ErrPurchaseNotFound, req.PurchaseKey)
		}
		return result, fmt.Errorf("failed to read wallet purchase: %w", err)
	}
	if purchase.Kind != dbo4wallet.WalletPurchaseKind {
		return result, fmt.Errorf("%w: %s is a %q record", ErrPurchaseNotFound, req.PurchaseKey, purchase.Kind)
	}
	if err = purchase.Validate(); err != nil {
		return result, fmt.Errorf("invalid wallet purchase %s: %w", req.PurchaseKey, err)
	}
	// The wallet is named by the stored purchase, never by the caller: a cancel
	// restores into exactly the wallet that paid. It is resolved before the
	// cancelled-replay branch, so a stored purchase without a registered product
	// is a failure, never "already processed".
	walletKey, err := dbo4wallet.WalletKey(purchase.Product, purchase.Currency)
	if err != nil {
		return result, fmt.Errorf("invalid wallet purchase %s: %w", req.PurchaseKey, err)
	}
	if purchase.CancelledAt != nil {
		return result, fmt.Errorf("%w: purchaseKey=%s", ErrAlreadyProcessed, req.PurchaseKey)
	}
	now := dbo4wallet.CanonicalTime(params.Started)
	item := walletItemOf(params, walletKey)
	pruned := pruneExpiredPromoCredits(&item, now)
	prunedIDs := make(map[string]struct{}, len(pruned))
	for _, p := range pruned {
		prunedIDs[p.CreditID] = struct{}{}
	}
	item.Promos = cloneCredits(item.Promos)
	var (
		restoredPromo       int
		forfeitedPromo      int
		restoredUses        []dbo4wallet.PromoUse
		missingPromoUses    []dbo4wallet.PromoUse
		missingPromoCredits []string
	)
	for _, use := range purchase.PromoUses {
		i := indexOfCredit(item.Promos, use.CreditID)
		if i < 0 {
			if _, wasPruned := prunedIDs[use.CreditID]; wasPruned {
				forfeitedPromo += use.Amount
				continue
			}
			// Absent before this transaction's pruning: verify the grant idempotency
			// record exists before any write, failing closed if it does not.
			grant := new(walletMoveIdempotencyDbo)
			if err = tx.Get(ctx, record.NewRecordWithData(newWalletIdempotencyKey(params.User.ID, use.CreditID), grant)); err != nil {
				if record.IsNotFound(err) {
					return result, fmt.Errorf("%w: credit %s", ErrPromoCreditMissing, use.CreditID)
				}
				return result, fmt.Errorf("failed to read promo grant record: %w", err)
			}
			if grant.Kind != PromoGrantOperation || grant.Currency != purchase.Currency || grant.Product != purchase.Product {
				return result, fmt.Errorf("%w: credit %s", ErrPromoCreditMissing, use.CreditID)
			}
			forfeitedPromo += use.Amount
			missingPromoUses = append(missingPromoUses, use)
			missingPromoCredits = append(missingPromoCredits, use.CreditID)
			continue
		}
		if item.Promos[i].Redeemed < use.Amount {
			return result, fmt.Errorf("%w: credit %s, redeemed %d, purchase used %d", ErrPromoCreditInconsistent, use.CreditID, item.Promos[i].Redeemed, use.Amount)
		}
		item.Promos[i].Redeemed -= use.Amount
		item.Promos[i].Remaining += use.Amount
		restoredPromo += use.Amount
		restoredUses = append(restoredUses, use)
	}
	if item.PromoAmount > math.MaxInt-restoredPromo {
		return result, errors.New("purchase cancel exceeds maximum promo amount")
	}
	if item.Balance > math.MaxInt-purchase.PaidAmount {
		return result, errors.New("purchase cancel exceeds maximum balance")
	}
	item.PromoAmount += restoredPromo
	item.Balance += purchase.PaidAmount
	if purchase.PaidAmount > 0 || restoredPromo > 0 {
		txn := &dbo4wallet.WalletTransactionDbo{
			RelatedTransactionID: purchase.TransactionID,
			Type:                 dbo4wallet.TransactionTypeCredit,
			Operation:            req.Operation,
			Currency:             purchase.Currency,
			Product:              purchase.Product,
			Amount:               purchase.PaidAmount,
			Balance:              item.Balance,
			PromoAmount:          restoredPromo,
			PromoUses:            restoredUses,
		}
		if _, err = writeWalletItemAndTransaction(ctx, tx, params, walletKey, item, txn); err != nil {
			return result, err
		}
	} else {
		writeWalletItem(params, walletKey, item)
	}
	cancelledAt := now
	purchase.CancelledAt = &cancelledAt
	if err = tx.Set(ctx, purchaseRecord); err != nil {
		return result, fmt.Errorf("failed to record wallet purchase cancellation: %w", err)
	}
	result.PurchaseSplit = PurchaseSplit{Promo: restoredPromo, Paid: purchase.PaidAmount, PromoUses: restoredUses}
	result.ForfeitedPromo = forfeitedPromo
	result.MissingPromoCredits = missingPromoCredits
	result.MissingPromoUses = missingPromoUses
	result.PrunedPromoCredits = pruned
	result.Balance, result.PromoAmount = item.Balance, item.PromoAmount
	return result, nil
}

func walletItemOf(params *dal4userus.UserWorkerParams, walletKey string) dbo4wallet.WalletItem {
	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	return params.User.Data.Wallet[walletKey]
}

// pruneExpiredPromoCredits drops credits whose ExpiresAt <= now and lowers
// PromoAmount by their Remaining, preserving PromoAmount == sum(Remaining).
// Credits with no expiry or a future expiry are kept even when fully redeemed.
// It returns the pruned credits (IDs and remaining amounts) and never mutates
// the caller's backing slice.
func pruneExpiredPromoCredits(item *dbo4wallet.WalletItem, now time.Time) []PrunedPromoCredit {
	if len(item.Promos) == 0 {
		return nil
	}
	kept := make([]dbo4wallet.PromoCredit, 0, len(item.Promos))
	var pruned []PrunedPromoCredit
	prunedRemaining := 0
	for _, c := range item.Promos {
		if c.ExpiresAt != nil && !now.Before(*c.ExpiresAt) {
			pruned = append(pruned, PrunedPromoCredit{CreditID: c.ID, Remaining: c.Remaining})
			prunedRemaining += c.Remaining
			continue
		}
		kept = append(kept, c)
	}
	if len(pruned) == 0 {
		return nil
	}
	if len(kept) == 0 {
		kept = nil
	}
	item.Promos = kept
	item.PromoAmount -= prunedRemaining
	return pruned
}

func logPrunedPromoCredits(ctx facade.ContextWithUser, userID string, pruned []PrunedPromoCredit) {
	for _, p := range pruned {
		logus.Infof(ctx, "wallet: pruned expired promo credit (user=%s credit=%s remaining=%d)", userID, p.CreditID, p.Remaining)
	}
}

func logMissingPromoCredits(ctx facade.ContextWithUser, userID, purchaseKey string, missing []dbo4wallet.PromoUse) {
	for _, use := range missing {
		logus.Warningf(ctx, "wallet: promo credit expired-and-pruned or damaged (user=%s purchaseKey=%s credit=%s amount=%d)", userID, purchaseKey, use.CreditID, use.Amount)
	}
}

func writeWalletItem(params *dal4userus.UserWorkerParams, walletKey string, item dbo4wallet.WalletItem) {
	params.User.Data.Wallet[walletKey] = item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, item))
	params.User.Record.MarkAsChanged()
}

// writeWalletItemAndTransaction stores the item on the user record (one field
// update, wallet.{walletKey}) and inserts the wallet transaction.
func writeWalletItemAndTransaction(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, walletKey string, item dbo4wallet.WalletItem, txn *dbo4wallet.WalletTransactionDbo) (txnID string, err error) {
	writeWalletItem(params, walletKey, item)
	txn.CreatedAt = dbo4wallet.CanonicalTime(params.Started)
	txnID = dal4wallet.NewTransactionID(params.Started)
	entry := dal4wallet.NewTransactionEntry(params.User.ID, txnID, txn)
	if err = tx.Insert(ctx, entry.Record); err != nil {
		return "", fmt.Errorf("failed to insert wallet transaction: %w", err)
	}
	return txnID, nil
}

func cloneCredits(credits []dbo4wallet.PromoCredit) []dbo4wallet.PromoCredit {
	return append([]dbo4wallet.PromoCredit(nil), credits...)
}

func indexOfCredit(credits []dbo4wallet.PromoCredit, id string) int {
	for i, c := range credits {
		if c.ID == id {
			return i
		}
	}
	return -1
}
