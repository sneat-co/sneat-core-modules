package facade4wallet

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
	"github.com/strongo/validation"
)

// Earnings enter the wallet of the product named by EarningDbo.Product
// (founder, 2026-11-29: "{product}:{CUR}"; owner, 2026-11-16: "Balance doesn't
// know where money came from", so within a wallet Balance has no source). An earning is first Held, then released
// into Balance and EarnedIn once its hold has passed. Only Paymentus calls these
// functions, behind its contract; products never import the wallet
// (rule money-belongs-to-paymentus). Paymentus computes ReleaseAt from the
// product's payout terms.

// ErrEarningConflict is returned when an earning ID is replayed with different fields.
var ErrEarningConflict = errors.New("earning already recorded with different fields")

// ErrEarningNotFound is returned when an earning ID does not exist for the user.
var ErrEarningNotFound = errors.New("earning not found")

// ErrEarningNotCancellable is returned when cancelling an earning that has
// already been released.
var ErrEarningNotCancellable = errors.New("earning is already released and cannot be cancelled")

// ErrHeldBelowEarning is returned, fail-closed, when a held earning is larger
// than the wallet's Held amount for its currency: the records disagree.
var ErrHeldBelowEarning = errors.New("wallet held amount is below a held earning")

// EarningReleaseOperation labels the wallet transaction that releases an earning.
const EarningReleaseOperation = "earning_release"

// ReleaseDueEarningsBatchLimit bounds how many held earnings ReleaseDueEarnings
// releases in a single transaction (2 writes per earning plus 1 user update =
// 201 writes, safely below Firestore's 500-write transaction limit).
const ReleaseDueEarningsBatchLimit = 100

// earningsNow returns the current server time for the pre-transaction due query.
var earningsNow = time.Now

// RecordEarningRequest is one earning reported for the context user.
type RecordEarningRequest struct {
	EarningID  string // stable, from the reporting product's fact ID; the dedup key
	Kind       dbo4wallet.EarningKind
	Product    string
	ProductRef string
	Currency   string
	Amount     int
	BaseMinor  int                        // referral commission only
	BaseKind   dbo4wallet.EarningBaseKind // referral commission only
	RateBP     int                        // referral commission only
	EarnedAt   time.Time
	ReleaseAt  time.Time
	// VatPercent is the supplier's confirmed VAT rate, read by Paymentus from
	// the supplier's own record in the same transaction: "" (unconfirmed, no VAT)
	// or a decimal string with at most 2 decimals from "0" to "100". The wallet
	// computes VatMinor from it; it is not part of the reported fact, so a replay
	// after a rate change returns the stored rate and moves nothing.
	VatPercent string
}

// RecordEarningResult is the outcome of RecordEarningResultTx. VatPercent and
// VatMinor are the values stored on the earning: on a replay, the stored ones,
// never recomputed. Credit is Amount + VatMinor.
type RecordEarningResult struct {
	Held       int
	VatPercent string
	VatMinor   int
	Credit     int
}

// dbo builds the reported fact. It carries no VAT: the supplier VAT is
// computed only for a new earning (see RecordEarningResultTx).
func (r RecordEarningRequest) dbo(recordedAt time.Time) *dbo4wallet.EarningDbo {
	return &dbo4wallet.EarningDbo{
		Kind:       r.Kind,
		Product:    r.Product,
		ProductRef: r.ProductRef,
		Currency:   r.Currency,
		Amount:     r.Amount,
		BaseMinor:  r.BaseMinor,
		BaseKind:   r.BaseKind,
		RateBP:     r.RateBP,
		EarnedAt:   dbo4wallet.CanonicalTime(r.EarnedAt),
		ReleaseAt:  dbo4wallet.CanonicalTime(r.ReleaseAt),
		RecordedAt: dbo4wallet.CanonicalTime(recordedAt),
		Status:     dbo4wallet.EarningStatusHeld,
	}
}

// RecordEarning records an earning as held in the context user's wallet: one
// earning record and Held += credit (amount + supplier VAT), in one transaction. Balance, CashIn and
// EarnedIn do not change. An equal replay returns ErrAlreadyProcessed; a replay
// with different fields returns ErrEarningConflict. It returns the new Held.
func RecordEarning(ctx facade.ContextWithUser, req RecordEarningRequest) (held int, err error) {
	if err = dbo4wallet.ValidateDocumentID("earningID", req.EarningID); err != nil {
		return 0, err
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		held, err = RecordEarningTx(ctx, tx, params, req)
		return err
	})
	return held, err
}

// RecordEarningTx is RecordEarning inside the caller's user worker transaction.
// Callers must run at most one wallet operation per transaction, before any
// caller write (Firestore forbids read-after-write in a transaction and rejects
// duplicate update field paths such as wallet.{currency}).
func RecordEarningTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req RecordEarningRequest) (int, error) {
	result, err := RecordEarningResultTx(ctx, tx, params, req)
	return result.Held, err
}

// RecordEarningResultTx is RecordEarningTx that also reports the stored supplier
// VAT. Held rises by the credit (Amount + VatMinor); Balance and EarnedIn do not
// change. An equal replay returns ErrAlreadyProcessed together with the stored
// VatPercent, VatMinor and Credit (never recomputed from req.VatPercent).
func RecordEarningResultTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req RecordEarningRequest) (RecordEarningResult, error) {
	var zero RecordEarningResult
	if err := dbo4wallet.ValidateDocumentID("earningID", req.EarningID); err != nil {
		return zero, err
	}
	// Only the arithmetic happens here (it never exceeds the amount); the credit
	// is validated, and the VAT applied, only for a new earning below.
	vatPercent, vatMinor, err := dbo4wallet.VatFor(req.Amount, req.VatPercent)
	if err != nil {
		return zero, validation.NewErrBadRequestFieldValue("vatPercent", err.Error())
	}
	dbo := req.dbo(params.Started)
	if err := dbo.Validate(); err != nil { // the reported fact, without VAT
		return zero, err
	}
	walletKey, err := dbo4wallet.WalletKey(req.Product, req.Currency)
	if err != nil {
		return zero, err
	}
	userID := params.User.ID
	existing := dal4wallet.NewEarningEntry(userID, req.EarningID, new(dbo4wallet.EarningDbo))
	if err := tx.Get(ctx, existing.Record); err == nil {
		if existing.Data.SameFact(dbo) {
			stored := RecordEarningResult{VatPercent: existing.Data.VatPercent, VatMinor: existing.Data.VatMinor, Credit: existing.Data.Credit()}
			return stored, fmt.Errorf("%w: earningID=%s", ErrAlreadyProcessed, req.EarningID)
		}
		return zero, fmt.Errorf("%w: earningID=%s", ErrEarningConflict, req.EarningID)
	} else if !record.IsNotFound(err) {
		return zero, fmt.Errorf("failed to read earning: %w", err)
	}

	// A new earning: only now compute and validate the VAT and the credit.
	dbo.VatPercent, dbo.VatMinor = vatPercent, vatMinor
	if err := dbo.Validate(); err != nil {
		return zero, err
	}

	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	item := params.User.Data.Wallet[walletKey]
	credit := dbo.Credit()
	if item.Held > math.MaxInt-credit {
		return zero, errors.New("wallet earning exceeds maximum held amount")
	}
	item.Held += credit
	params.User.Data.Wallet[walletKey] = item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, item))
	params.User.Record.MarkAsChanged()

	entry := dal4wallet.NewEarningEntry(userID, req.EarningID, dbo)
	if err := tx.Insert(ctx, entry.Record); err != nil {
		return zero, fmt.Errorf("failed to insert earning: %w", err)
	}
	return RecordEarningResult{Held: item.Held, VatPercent: dbo.VatPercent, VatMinor: dbo.VatMinor, Credit: credit}, nil
}

// CancelEarningRequest cancels a held earning of the context user.
// ReleaseEnabled is the host's global release switch: while false, a held
// earning stays cancellable even past ReleaseAt and cancelling never releases;
// once true, now >= ReleaseAt releases a still-held earning in the same
// transaction and refuses cancellation with CancelEarningResult{Released: true}.
type CancelEarningRequest struct {
	EarningID      string
	Reason         string
	ReleaseEnabled bool
}

func (r CancelEarningRequest) validate() error {
	if err := dbo4wallet.ValidateDocumentID("earningID", r.EarningID); err != nil {
		return err
	}
	if r.Reason == "" {
		return validation.NewErrRequestIsMissingRequiredField("reason")
	}
	if strings.TrimSpace(r.Reason) != r.Reason {
		return validation.NewErrBadRequestFieldValue("reason", "has leading or trailing spaces")
	}
	if len(r.Reason) > dbo4wallet.MaxEarningCancelReasonLength {
		return validation.NewErrBadRequestFieldValue("reason",
			fmt.Sprintf("is longer than %d bytes", dbo4wallet.MaxEarningCancelReasonLength))
	}
	return nil
}

// CancelEarningResult is the outcome of CancelEarning or CancelEarningTx.
// When Released is true, ReleaseEnabled was true and now >= ReleaseAt for a
// still-held (dormant) earning: the earning was released in the same
// transaction (committing with a nil error) instead of being cancelled.
// Past the hold with ReleaseEnabled == true, an already-released earning
// returns ErrEarningNotCancellable while a dormant one returns
// CancelEarningResult{Released: true} with a nil error; callers must treat both
// as "cancel refused".
// Held is the user's resulting wallet Held amount for the earning's currency.
type CancelEarningResult struct {
	Held     int
	Released bool
}

// CancelEarning cancels a held earning in its own transaction. See
// CancelEarningTx for full semantics.
func CancelEarning(ctx facade.ContextWithUser, req CancelEarningRequest) (result CancelEarningResult, err error) {
	if err = req.validate(); err != nil {
		return result, err
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		result, err = CancelEarningTx(ctx, tx, params, req)
		return err
	})
	return result, err
}

// CancelEarningTx cancels a held earning inside the caller's user worker
// transaction. Callers must run at most one wallet operation per transaction,
// before any caller write (Firestore forbids read-after-write in a transaction
// and rejects duplicate update field paths such as wallet.{currency}).
//
// Semantics (global release switch + end-of-hold cancel cut-off):
//   - Missing earning: ErrEarningNotFound (wrapping record.ErrRecordNotFound).
//   - Already cancelled: ErrAlreadyProcessed; nothing changes.
//   - Already released: ErrEarningNotCancellable; nothing changes.
//   - Held with ReleaseEnabled == true and now >= releaseAt (dormant payee):
//     releases the earning in this same transaction (Held -= credit,
//     Balance += credit, EarnedIn += credit, status = released, releasedAt = now,
//     credit wallet transaction) and returns CancelEarningResult{Released: true}
//     with a nil error so the release commits.
//   - Held with ReleaseEnabled == false (even past releaseAt), or
//     ReleaseEnabled == true and now < releaseAt: cancels the earning
//     (Held -= credit, status = cancelled, cancelledAt = now, cancelReason = req.Reason;
//     Balance and EarnedIn unchanged; no wallet transaction, mirroring RecordEarning).
//
// Past the hold with ReleaseEnabled == true, an already-released earning
// returns ErrEarningNotCancellable, while a dormant one returns
// CancelEarningResult{Released: true} with a nil error. Callers must treat both
// as "cancel refused" and must not mark their own state as cancelled when
// Released is true.
func CancelEarningTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req CancelEarningRequest) (result CancelEarningResult, err error) {
	if err = req.validate(); err != nil {
		return result, err
	}
	userID := params.User.ID
	entry := dal4wallet.NewEarningEntry(userID, req.EarningID, new(dbo4wallet.EarningDbo))
	if err = tx.Get(ctx, entry.Record); err != nil {
		if record.IsNotFound(err) {
			return result, fmt.Errorf("%w: earningID=%s (%w)", ErrEarningNotFound, req.EarningID, err)
		}
		return result, fmt.Errorf("failed to read earning: %w", err)
	}
	switch entry.Data.Status {
	case dbo4wallet.EarningStatusCancelled:
		return result, fmt.Errorf("%w: earningID=%s", ErrAlreadyProcessed, req.EarningID)
	case dbo4wallet.EarningStatusReleased:
		return result, fmt.Errorf("%w: earningID=%s", ErrEarningNotCancellable, req.EarningID)
	case dbo4wallet.EarningStatusHeld:
	default:
		return result, fmt.Errorf("unexpected earning status %q: earningID=%s", entry.Data.Status, req.EarningID)
	}
	if entry.Data.Amount <= 0 {
		logus.Errorf(ctx, "wallet: non-positive earning amount on cancel (user=%s earning=%s amount=%d currency=%s)", userID, entry.ID, entry.Data.Amount, entry.Data.Currency)
		return result, fmt.Errorf("earning has non-positive amount %d: earningID=%s", entry.Data.Amount, req.EarningID)
	}

	if err = checkStoredVat(ctx, userID, entry.ID, entry.Data); err != nil {
		return result, err
	}
	walletKey, err := dbo4wallet.WalletKey(entry.Data.Product, entry.Data.Currency)
	if err != nil {
		return result, fmt.Errorf("earningID=%s: %w", req.EarningID, err)
	}
	now := dbo4wallet.CanonicalTime(params.Started)
	if req.ReleaseEnabled && !now.Before(dbo4wallet.CanonicalTime(entry.Data.ReleaseAt)) {
		txnRecord, releaseErr := applyEarningRelease(ctx, params, entry, walletKey, now)
		if releaseErr != nil {
			return result, releaseErr
		}
		item := params.User.Data.Wallet[walletKey]
		params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, item))
		params.User.Record.MarkAsChanged()
		if err = tx.Set(ctx, entry.Record); err != nil {
			return result, fmt.Errorf("failed to update earning: %w", err)
		}
		if err = tx.Insert(ctx, txnRecord); err != nil {
			return result, fmt.Errorf("failed to insert wallet transaction: %w", err)
		}
		return CancelEarningResult{Held: item.Held, Released: true}, nil
	}

	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	item := params.User.Data.Wallet[walletKey]
	credit := entry.Data.Credit()
	if item.Held < credit {
		logus.Errorf(ctx, "wallet: held amount below earning on cancel (user=%s earning=%s held=%d credit=%d currency=%s)", userID, entry.ID, item.Held, credit, entry.Data.Currency)
		return result, fmt.Errorf("%w: earningID=%s held=%d credit=%d %s", ErrHeldBelowEarning, entry.ID, item.Held, credit, entry.Data.Currency)
	}
	item.Held -= credit
	params.User.Data.Wallet[walletKey] = item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, item))
	params.User.Record.MarkAsChanged()

	cancelledAt := now
	entry.Data.Status = dbo4wallet.EarningStatusCancelled
	entry.Data.CancelledAt = &cancelledAt
	entry.Data.CancelReason = req.Reason
	if err = tx.Set(ctx, entry.Record); err != nil {
		return result, fmt.Errorf("failed to update earning: %w", err)
	}
	return CancelEarningResult{Held: item.Held}, nil
}

// ReleaseDueEarnings releases up to ReleaseDueEarningsBatchLimit held earnings
// of the context user whose release instant has passed (now >= ReleaseAt,
// server time), oldest releaseAt first: Held -= credit, Balance += credit,
// EarnedIn += credit, each earning is marked released and a credit transaction
// is written to the wallet ledger. It returns how many were released and
// whether more due earnings remain so callers can loop; a replay releases
// nothing more.
func ReleaseDueEarnings(ctx facade.ContextWithUser) (released int, more bool, err error) {
	ids, more, err := dueHeldEarningIDs(ctx, ctx.User().GetUserID(), earningsNow(), ReleaseDueEarningsBatchLimit)
	if err != nil {
		return 0, false, err
	}
	if len(ids) == 0 {
		return 0, false, nil
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		released, err = releaseEarningsTxWorker(ctx, tx, params, ids)
		return err
	})
	if err != nil {
		return 0, false, err
	}
	return released, more, nil
}

// dueHeldEarningIDs queries up to limit+1 held earnings whose releaseAt <= asOf,
// ordered by releaseAt ascending. Firestore requires the composite index
// (status ASC, releaseAt ASC) on the earnings collection, declared in
// firebase/policy.json; without that index Firestore returns
// FAILED_PRECONDITION and nothing is released (it fails closed).
func dueHeldEarningIDs(ctx facade.ContextWithUser, userID string, asOf time.Time, limit int) (ids []string, more bool, err error) {
	parent := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	query := dal.From(dal.NewCollectionRef(const4wallet.EarningsCollection, "", parent)).
		NewQuery().
		WhereField("status", dal.Equal, string(dbo4wallet.EarningStatusHeld)).
		WhereField("releaseAt", dal.LessOrEqual, dbo4wallet.CanonicalTime(asOf)).
		OrderBy(dal.AscendingField("releaseAt")).
		Limit(limit + 1).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(
				record.NewIncompleteKey(const4wallet.EarningsCollection, reflect.String, parent),
				new(dbo4wallet.EarningDbo),
			).SetError(nil)
		})
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, false, err
	}
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return nil, false, err
	}
	if len(records) > limit {
		more = true
		records = records[:limit]
	}
	ids = make([]string, 0, len(records))
	for _, r := range records {
		ids = append(ids, r.Key().ID.(string))
	}
	return ids, more, nil
}

// checkStoredVat refuses, fail-closed, a stored earning whose VAT fields are
// inconsistent (negative or above the amount, a bad rate, or a vatMinor that
// is not amount x rate) before a credit is computed from it.
func checkStoredVat(ctx facade.ContextWithUser, userID, id string, e *dbo4wallet.EarningDbo) error {
	if e.VatMinor < 0 || e.VatMinor > e.Amount {
		logus.Errorf(ctx, "wallet: earning vatMinor out of range (user=%s earning=%s vatMinor=%d amount=%d)", userID, id, e.VatMinor, e.Amount)
		return fmt.Errorf("earning has invalid vatMinor %d for amount %d: earningID=%s", e.VatMinor, e.Amount, id)
	}
	if err := e.ValidateVat(); err != nil {
		logus.Errorf(ctx, "wallet: earning has inconsistent VAT (user=%s earning=%s vatPercent=%q vatMinor=%d amount=%d)", userID, id, e.VatPercent, e.VatMinor, e.Amount)
		return fmt.Errorf("earning has inconsistent VAT: earningID=%s: %w", id, err)
	}
	return nil
}

// applyEarningRelease mutates the user's wallet item and earning record in
// memory for releasing one held earning, and builds its credit wallet
// transaction record. Callers must verify e.Data.Status == EarningStatusHeld
// and !now.Before(e.Data.ReleaseAt) beforehand.
func applyEarningRelease(
	ctx facade.ContextWithUser,
	params *dal4userus.UserWorkerParams,
	e dal4wallet.EarningEntry,
	walletKey string,
	now time.Time,
) (record.Record, error) {
	if e.Data.Amount <= 0 {
		logus.Errorf(ctx, "wallet: non-positive earning amount on release (user=%s earning=%s amount=%d currency=%s)", params.User.ID, e.ID, e.Data.Amount, e.Data.Currency)
		return nil, fmt.Errorf("earning has non-positive amount %d: earningID=%s", e.Data.Amount, e.ID)
	}
	if err := checkStoredVat(ctx, params.User.ID, e.ID, e.Data); err != nil {
		return nil, err
	}
	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	item := params.User.Data.Wallet[walletKey]
	credit := e.Data.Credit()
	if item.Held < credit {
		logus.Errorf(ctx, "wallet: held amount below earning (user=%s earning=%s held=%d credit=%d currency=%s)", params.User.ID, e.ID, item.Held, credit, e.Data.Currency)
		return nil, fmt.Errorf("%w: earningID=%s held=%d credit=%d %s", ErrHeldBelowEarning, e.ID, item.Held, credit, e.Data.Currency)
	}
	if item.Balance > math.MaxInt-credit {
		return nil, errors.New("earning release exceeds maximum balance")
	}
	if item.EarnedIn > math.MaxInt-credit {
		return nil, errors.New("earning release exceeds maximum earnedIn")
	}
	item.Held -= credit
	item.Balance += credit
	item.EarnedIn += credit
	params.User.Data.Wallet[walletKey] = item

	releasedAt := now
	e.Data.Status = dbo4wallet.EarningStatusReleased
	e.Data.ReleasedAt = &releasedAt

	txn := &dbo4wallet.WalletTransactionDbo{
		Type:      dbo4wallet.TransactionTypeCredit,
		Operation: EarningReleaseOperation,
		Currency:  e.Data.Currency,
		Product:   e.Data.Product,
		Amount:    credit,
		Balance:   item.Balance,
	}
	txn.CreatedAt = now
	return dal4wallet.NewTransactionEntry(params.User.ID, dal4wallet.NewTransactionID(params.Started), txn).Record, nil
}

// releaseEarningsTxWorker re-reads the candidates inside the transaction (all
// reads before any write), so an earning released or cancelled concurrently is
// skipped. Callers must run at most one wallet operation per transaction,
// before any caller write (Firestore forbids read-after-write in a transaction
// and rejects duplicate update field paths such as wallet.{currency}).
func releaseEarningsTxWorker(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, ids []string) (int, error) {
	userID := params.User.ID
	now := dbo4wallet.CanonicalTime(params.Started)
	entries := make([]dal4wallet.EarningEntry, len(ids))
	records := make([]record.Record, len(ids))
	for i, id := range ids {
		entries[i] = dal4wallet.NewEarningEntry(userID, id, new(dbo4wallet.EarningDbo))
		records[i] = entries[i].Record
	}
	if err := tx.GetMulti(ctx, records); err != nil {
		return 0, fmt.Errorf("failed to read earnings: %w", err)
	}
	changed := make(map[string]bool)
	var ledger []record.Record
	var released []dal4wallet.EarningEntry
	for _, e := range entries {
		if !e.Record.Exists() || e.Data.Status != dbo4wallet.EarningStatusHeld || now.Before(dbo4wallet.CanonicalTime(e.Data.ReleaseAt)) {
			continue
		}
		walletKey, err := dbo4wallet.WalletKey(e.Data.Product, e.Data.Currency)
		if err != nil {
			return 0, fmt.Errorf("earningID=%s: %w", e.ID, err)
		}
		txnRecord, err := applyEarningRelease(ctx, params, e, walletKey, now)
		if err != nil {
			return 0, err
		}
		changed[walletKey] = true
		released = append(released, e)
		ledger = append(ledger, txnRecord)
	}
	for walletKey := range changed {
		params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", walletKey}, params.User.Data.Wallet[walletKey]))
	}
	if len(released) > 0 {
		params.User.Record.MarkAsChanged()
	}
	for _, e := range released {
		if err := tx.Set(ctx, e.Record); err != nil {
			return 0, fmt.Errorf("failed to update earning: %w", err)
		}
	}
	for _, r := range ledger {
		if err := tx.Insert(ctx, r); err != nil {
			return 0, fmt.Errorf("failed to insert wallet transaction: %w", err)
		}
	}
	return len(released), nil
}
