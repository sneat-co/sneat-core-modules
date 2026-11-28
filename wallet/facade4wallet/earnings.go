package facade4wallet

import (
	"errors"
	"fmt"
	"math"
	"reflect"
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
)

// Earnings enter the user's one wallet balance (owner, 2026-11-16: "Balance
// doesn't know where money came from"). An earning is first Held, then released
// into Balance and EarnedIn once its hold has passed. Only Paymentus calls these
// functions, behind its contract; products never import the wallet
// (rule money-belongs-to-paymentus). Paymentus computes ReleaseAt from the
// product's payout terms.

// ErrEarningConflict is returned when an earning ID is replayed with different fields.
var ErrEarningConflict = errors.New("earning already recorded with different fields")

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
	EarningID    string // stable, from the reporting product's fact ID; the dedup key
	Kind         dbo4wallet.EarningKind
	Product      string
	ProductRef   string
	Currency     string
	Amount       int
	BaseAfterVat int // referral commission only
	RateBP       int // referral commission only
	EarnedAt     time.Time
	ReleaseAt    time.Time
}

func (r RecordEarningRequest) dbo(recordedAt time.Time) *dbo4wallet.EarningDbo {
	return &dbo4wallet.EarningDbo{
		Kind:         r.Kind,
		Product:      r.Product,
		ProductRef:   r.ProductRef,
		Currency:     r.Currency,
		Amount:       r.Amount,
		BaseAfterVat: r.BaseAfterVat,
		RateBP:       r.RateBP,
		EarnedAt:     dbo4wallet.CanonicalTime(r.EarnedAt),
		ReleaseAt:    dbo4wallet.CanonicalTime(r.ReleaseAt),
		RecordedAt:   dbo4wallet.CanonicalTime(recordedAt),
		Status:       dbo4wallet.EarningStatusHeld,
	}
}

// RecordEarning records an earning as held in the context user's wallet: one
// earning record and Held += Amount, in one transaction. Balance, CashIn and
// EarnedIn do not change. An equal replay returns ErrAlreadyProcessed; a replay
// with different fields returns ErrEarningConflict. It returns the new Held.
func RecordEarning(ctx facade.ContextWithUser, req RecordEarningRequest) (held int, err error) {
	if err = dbo4wallet.ValidateDocumentID("earningID", req.EarningID); err != nil {
		return 0, err
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		held, err = recordEarningTxWorker(ctx, tx, params, req)
		return err
	})
	return held, err
}

// recordEarningTxWorker records one held earning inside a user worker
// transaction. Callers must run at most one wallet operation per transaction,
// before any caller write (Firestore forbids read-after-write in a transaction
// and rejects duplicate update field paths such as wallet.{currency}).
func recordEarningTxWorker(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams, req RecordEarningRequest) (int, error) {
	dbo := req.dbo(params.Started)
	if err := dbo.Validate(); err != nil {
		return 0, err
	}
	userID := params.User.ID
	existing := dal4wallet.NewEarningEntry(userID, req.EarningID, new(dbo4wallet.EarningDbo))
	if err := tx.Get(ctx, existing.Record); err == nil {
		if existing.Data.SameFact(dbo) {
			return 0, fmt.Errorf("%w: earningID=%s", ErrAlreadyProcessed, req.EarningID)
		}
		return 0, fmt.Errorf("%w: earningID=%s", ErrEarningConflict, req.EarningID)
	} else if !record.IsNotFound(err) {
		return 0, fmt.Errorf("failed to read earning: %w", err)
	}

	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	item := params.User.Data.Wallet[req.Currency]
	if item.Held > math.MaxInt-req.Amount {
		return 0, errors.New("wallet earning exceeds maximum held amount")
	}
	item.Held += req.Amount
	params.User.Data.Wallet[req.Currency] = item
	params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", req.Currency}, item))
	params.User.Record.MarkAsChanged()

	entry := dal4wallet.NewEarningEntry(userID, req.EarningID, dbo)
	if err := tx.Insert(ctx, entry.Record); err != nil {
		return 0, fmt.Errorf("failed to insert earning: %w", err)
	}
	return item.Held, nil
}

// ReleaseDueEarnings releases up to ReleaseDueEarningsBatchLimit held earnings
// of the context user whose release instant has passed (now >= ReleaseAt,
// server time), oldest releaseAt first: Held -= Amount, Balance += Amount,
// EarnedIn += Amount, each earning is marked released and a credit transaction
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

// releaseEarningsTxWorker re-reads the candidates inside the transaction (all
// reads before any write), so an earning released concurrently is skipped.
// Callers must run at most one wallet operation per transaction, before any
// caller write (Firestore forbids read-after-write in a transaction and rejects
// duplicate update field paths such as wallet.{currency}).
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
	if params.User.Data.Wallet == nil {
		params.User.Data.Wallet = make(map[string]dbo4wallet.WalletItem, 1)
	}
	changed := make(map[string]bool)
	var ledger []record.Record
	var released []dal4wallet.EarningEntry
	for _, e := range entries {
		if !e.Record.Exists() || e.Data.Status != dbo4wallet.EarningStatusHeld || now.Before(e.Data.ReleaseAt) {
			continue
		}
		item := params.User.Data.Wallet[e.Data.Currency]
		if item.Held < e.Data.Amount {
			logus.Errorf(ctx, "wallet: held amount below earning (user=%s earning=%s held=%d amount=%d currency=%s)", userID, e.ID, item.Held, e.Data.Amount, e.Data.Currency)
			return 0, fmt.Errorf("%w: earningID=%s held=%d amount=%d %s", ErrHeldBelowEarning, e.ID, item.Held, e.Data.Amount, e.Data.Currency)
		}
		if item.Balance > math.MaxInt-e.Data.Amount {
			return 0, errors.New("earning release exceeds maximum balance")
		}
		if item.EarnedIn > math.MaxInt-e.Data.Amount {
			return 0, errors.New("earning release exceeds maximum earnedIn")
		}
		item.Held -= e.Data.Amount
		item.Balance += e.Data.Amount
		item.EarnedIn += e.Data.Amount
		params.User.Data.Wallet[e.Data.Currency] = item
		changed[e.Data.Currency] = true

		releasedAt := now
		e.Data.Status = dbo4wallet.EarningStatusReleased
		e.Data.ReleasedAt = &releasedAt
		released = append(released, e)

		txn := &dbo4wallet.WalletTransactionDbo{
			Type:      dbo4wallet.TransactionTypeCredit,
			Operation: EarningReleaseOperation,
			Currency:  e.Data.Currency,
			Amount:    e.Data.Amount,
			Balance:   item.Balance,
		}
		txn.CreatedAt = now
		ledger = append(ledger, dal4wallet.NewTransactionEntry(userID, dal4wallet.NewTransactionID(params.Started), txn).Record)
	}
	for currency := range changed {
		params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", currency}, params.User.Data.Wallet[currency]))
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
