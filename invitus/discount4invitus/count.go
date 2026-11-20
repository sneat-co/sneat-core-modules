package discount4invitus

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
)

const (
	// CountCodeClaimsTaskKey is the delayed-function key the host registers
	// CountCodeClaimsTask under.
	CountCodeClaimsTaskKey = "invitus.countCodeClaims"
	// CountBatchSize is the most uncounted claims one transaction counts:
	// with the code doc, at most 201 writes, under Firestore's 500.
	CountBatchSize = 200
	// CountBudget is how long one task counts before it enqueues a
	// continuation.
	CountBudget = 5 * time.Minute
)

// EnqueueCodeCount enqueues CountCodeClaimsTask(codeID) to run after delay,
// deduplicated by key (the host binds it to a named, delayed Cloud Task).
type EnqueueCodeCount = func(ctx context.Context, codeID, key string, delay time.Duration) error

// CountTaskKey is the idempotency key of the counting task of codeID for the
// UTC minute of now: "invitus-count-{codeID}-20060102-1504". Every claim of
// one code in one minute shares it, so a burst enqueues one task.
func CountTaskKey(codeID string, now time.Time) string {
	return "invitus-count-" + codeID + "-" + now.UTC().Format("20060102-1504")
}

// CountTaskDelay is the delay from now to the end of now's minute plus 5 s.
func CountTaskDelay(now time.Time) time.Duration {
	return now.Truncate(time.Minute).Add(time.Minute + 5*time.Second).Sub(now)
}

func (s *Service) enqueueCount(ctx context.Context, codeID string) error {
	if s.enqueue == nil {
		return nil
	}
	now := s.now()
	return s.enqueue(ctx, codeID, CountTaskKey(codeID, now), CountTaskDelay(now))
}

// EnqueueCodeCount enqueues the counting task when a write on st changed
// the payer's code claim. Call it after the caller's transaction commits.
// A failure is logged, never returned: the claim stands. A lost enqueue (a
// failure here, or a crash after the commit) leaves the claim uncounted
// until the code's next claim or status change runs the count, which counts
// it too; accepted for the MVP.
func (s *Service) EnqueueCodeCount(ctx context.Context, st *FirstDiscountState) {
	if st == nil || !st.countDue {
		return
	}
	if err := s.enqueueCount(ctx, st.CodeID); err != nil {
		logus.Errorf(ctx, "invitus: failed to enqueue the count of discount code %s: %v", st.CodeID, err)
		return
	}
	st.countDue = false
}

// CountCodeClaimsTask is the delayed function to register under
// CountCodeClaimsTaskKey: CountCodeClaims over the context's database within
// CountBudget.
func (s *Service) CountCodeClaimsTask(ctx context.Context, codeID string) error {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return s.CountCodeClaims(ctx, db, codeID, CountBudget)
}

func isCodeType(targetType string) bool {
	for _, types := range products {
		if types.code == targetType {
			return true
		}
	}
	return false
}

// CountExpiryMargin is how long after a reserved claim's expiresAt the
// counting task runs again to drop it from reservedCount.
const CountExpiryMargin = 2 * time.Minute

// CountExpiryTaskKey is the idempotency key of the counting task that drops
// a code's holds expiring in the UTC minute of eta. Its "-exp-" part keeps it
// apart from CountTaskKey, so a claim-triggered task of that minute is not
// mistaken for it.
func CountExpiryTaskKey(codeID string, eta time.Time) string {
	return "invitus-count-" + codeID + "-exp-" + eta.UTC().Format("20060102-1504")
}

type countPass int

const (
	passUncounted   countPass = iota // claims with counted == false
	passExpiredHold                  // counted reservations past their expiresAt
)

type batchResult struct {
	full, changed bool
	last          string               // the last claim ID read: the next page starts after it
	expiries      map[string]time.Time // key -> ETA of the expiry counts to enqueue
}

// CountCodeClaims updates the counters of code codeID in two passes, each a
// loop of transactions reading at most CountBatchSize claims through an
// automatic single-field index, plus the code doc:
//   - uncounted claims (counted == false): it applies each claim's change
//     from countedStatus to the status it counts as now, and marks it
//     counted. A reserved claim past its expiresAt counts as
//     dbo4invitus.CountedExpired (adding nothing); a live one also has an
//     expiry count enqueued (CountExpiryTaskKey) for expiresAt +
//     CountExpiryMargin, after the commit.
//   - expired holds (countedStatus == "reserved", paged by claim ID, which
//     needs no composite index): a reservation counted while live and now
//     past its expiresAt moves to CountedExpired, leaving reservedCount.
//
// The uncounted pass loops while a batch comes back full (each batch counts
// all it reads); the expired-hold pass pages on while a page comes back
// full, past pages of live holds. Past budget either enqueues a
// continuation. A counted claim is never counted again at the same status,
// and a concurrent run conflicts on the same docs, so Firestore retries it
// and the retry finds them counted.
func (s *Service) CountCodeClaims(ctx context.Context, db dal.DB, codeID string, budget time.Duration) error {
	if !dbo4invitus.IsDiscountCodeID(codeID) {
		return ErrDiscountNotFound
	}
	start := s.now()
	for _, pass := range []countPass{passUncounted, passExpiredHold} {
		after := ""
		for {
			var res batchResult
			err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var err error
				res, err = s.countBatch(ctx, tx, codeID, pass, after)
				return err
			})
			if err != nil {
				return err
			}
			s.enqueueExpiries(ctx, codeID, res.expiries)
			if !res.full {
				break
			}
			if pass == passExpiredHold {
				after = res.last
			}
			if s.now().Sub(start) >= budget {
				return s.enqueueCount(ctx, codeID)
			}
		}
	}
	return nil
}

// enqueueExpiries enqueues the expiry counts after the commit; a failure is
// logged, as for EnqueueCodeCount.
func (s *Service) enqueueExpiries(ctx context.Context, codeID string, expiries map[string]time.Time) {
	if s.enqueue == nil {
		return
	}
	for key, eta := range expiries {
		if err := s.enqueue(ctx, codeID, key, max(eta.Sub(s.now()), 0)); err != nil {
			logus.Errorf(ctx, "invitus: failed to enqueue the expiry count of discount code %s: %v", codeID, err)
		}
	}
}

func (s *Service) countBatch(ctx context.Context, tx dal.ReadwriteTransaction, codeID string, pass countPass, after string) (res batchResult, err error) {
	code := facade4invitus.NewMassInviteEntry(codeID)
	if err = tx.Get(ctx, code.Record); err != nil {
		if record.IsNotFound(err) {
			return res, ErrDiscountNotFound
		}
		return res, err
	}
	if !isCodeType(code.Data.TargetType) {
		return res, ErrWrongTargetType
	}
	field, value := "counted", any(false)
	if pass == passExpiredHold {
		field, value = "countedStatus", any(dbo4invitus.DiscountClaimReserved)
	}
	claims := dal.NewCollectionRef(dbo4invitus.CodeClaimsCollection, "c", facade4invitus.NewInviteKey(codeID))
	qb := dal.From(claims).NewQuery().
		WhereField(field, dal.Equal, value).
		Limit(CountBatchSize)
	if pass == passExpiredHold {
		qb = qb.OrderBy(dal.Ascending(dal.DocumentID()))
		if after != "" {
			qb = qb.StartAfter(dal.Cursor(after))
		}
	}
	q := qb.SelectIntoRecord(func() record.Record {
		return record.NewRecordWithData(record.NewIncompleteKey(dbo4invitus.CodeClaimsCollection, reflect.String, facade4invitus.NewInviteKey(codeID)), new(dbo4invitus.CodeClaim))
	})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return res, fmt.Errorf("failed to read code claims to count: %w", err)
	}
	res.full = len(records) == CountBatchSize
	if n := len(records); n > 0 {
		res.last = fmt.Sprint(records[n-1].Key().ID)
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	invite := code.Data
	for _, r := range records {
		c := r.Data().(*dbo4invitus.CodeClaim)
		status := c.CountingStatus(now)
		if pass == passExpiredHold && (!c.Counted || status != dbo4invitus.CountedExpired) {
			continue // live, or left to the uncounted pass
		}
		reserved, accepted := dbo4invitus.CounterContribution(status)
		wasReserved, wasAccepted := dbo4invitus.CounterContribution(c.CountedStatus)
		invite.ReservedCount += reserved - wasReserved
		invite.AcceptedCount += accepted - wasAccepted
		c.Counted, c.CountedStatus, c.CountedAt = true, status, &now
		if err = tx.Set(ctx, r); err != nil {
			return res, err
		}
		res.changed = true
		if status == dbo4invitus.DiscountClaimReserved {
			eta := c.ExpiresAt.Add(CountExpiryMargin)
			if res.expiries == nil {
				res.expiries = map[string]time.Time{}
			}
			// One task per minute, run after the latest hold of that minute.
			if key := CountExpiryTaskKey(codeID, eta); eta.After(res.expiries[key]) {
				res.expiries[key] = eta
			}
		}
	}
	if !res.changed {
		return res, nil
	}
	invite.ReservedCount, invite.AcceptedCount = max(invite.ReservedCount, 0), max(invite.AcceptedCount, 0)
	if err = tx.Set(ctx, code.Record); err != nil {
		return res, err
	}
	return res, nil
}
