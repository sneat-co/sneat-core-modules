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
// the payer's code claim. A lost enqueue (a failure here, or a crash after
// commit) leaves the claim uncounted until the code's next claim or status
// change runs the count, which counts it too; accepted for the MVP. Call it after the caller's transaction commits. A
// failure is logged, never returned: the claim stands, and the code's next
// claim or status change counts it too.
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

// CountCodeClaims adds the uncounted claims of code codeID to its counters.
// Each transaction reads at most CountBatchSize claims with counted == false
// (the automatic single-field index) and the code doc, applies each claim's
// change from countedStatus to status, writes the counters and marks those
// claims counted. It loops while a batch comes back full, and past budget it
// enqueues a continuation. A counted claim is never counted again, and a
// concurrent run conflicts on the same docs, so Firestore retries it and the
// retry finds them counted.
func (s *Service) CountCodeClaims(ctx context.Context, db dal.DB, codeID string, budget time.Duration) error {
	if !dbo4invitus.IsDiscountCodeID(codeID) {
		return ErrDiscountNotFound
	}
	start := s.now()
	for {
		full := false
		err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			full, err = s.countBatch(ctx, tx, codeID)
			return err
		})
		if err != nil || !full {
			return err
		}
		if s.now().Sub(start) >= budget {
			return s.enqueueCount(ctx, codeID)
		}
	}
}

func (s *Service) countBatch(ctx context.Context, tx dal.ReadwriteTransaction, codeID string) (full bool, err error) {
	code := facade4invitus.NewMassInviteEntry(codeID)
	if err = tx.Get(ctx, code.Record); err != nil {
		if record.IsNotFound(err) {
			return false, ErrDiscountNotFound
		}
		return false, err
	}
	if !isCodeType(code.Data.TargetType) {
		return false, ErrWrongTargetType
	}
	claims := dal.NewCollectionRef(dbo4invitus.CodeClaimsCollection, "c", facade4invitus.NewInviteKey(codeID))
	q := dal.From(claims).NewQuery().
		WhereField("counted", dal.Equal, false).
		Limit(CountBatchSize).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(record.NewIncompleteKey(dbo4invitus.CodeClaimsCollection, reflect.String, facade4invitus.NewInviteKey(codeID)), new(dbo4invitus.CodeClaim))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return false, fmt.Errorf("failed to read uncounted code claims: %w", err)
	}
	if len(records) == 0 {
		return false, nil
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	invite := code.Data
	for _, r := range records {
		c := r.Data().(*dbo4invitus.CodeClaim)
		reserved, accepted := dbo4invitus.CounterContribution(c.Status)
		wasReserved, wasAccepted := dbo4invitus.CounterContribution(c.CountedStatus)
		invite.ReservedCount += reserved - wasReserved
		invite.AcceptedCount += accepted - wasAccepted
		c.Counted, c.CountedStatus, c.CountedAt = true, c.Status, &now
		if err = tx.Set(ctx, r); err != nil {
			return false, err
		}
	}
	invite.ReservedCount, invite.AcceptedCount = max(invite.ReservedCount, 0), max(invite.AcceptedCount, 0)
	if err = tx.Set(ctx, code.Record); err != nil {
		return false, err
	}
	return len(records) == CountBatchSize, nil
}
