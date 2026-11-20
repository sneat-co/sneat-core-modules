package referral4invitus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
)

type sharedRecordKey struct{}

type sharedRecord struct {
	userID, productID string
	rec               *Record
}

// WithSharedRecord makes rec the one in-memory copy of userID's productID
// record (users/{uid}/ext/invitus/products/{productID}) for a fix point run
// with the returned context. Use it when the fix point shares a transaction
// with another writer of that record, such as discount4invitus: two copies
// read separately would each Set the whole document, and the last write
// would drop the other's change. With a shared record the fix point skips
// only its read of that record (it still reads invites, eligibility and
// reverse records, so it must run before any write in the transaction). It
// decides on rec, and its writer, bound to rec when the fix point ran,
// applies its change to rec as it is at write time, so every writer writes
// every change, whatever ctx the writer is called with.
func WithSharedRecord(ctx context.Context, userID, productID string, rec *Record) context.Context {
	return context.WithValue(ctx, sharedRecordKey{}, sharedRecord{userID: userID, productID: productID, rec: rec})
}

func sharedRecordOf(ctx context.Context, userID, productID string) *Record {
	if s, ok := ctx.Value(sharedRecordKey{}).(sharedRecord); ok && s.userID == userID && s.productID == productID {
		return s.rec
	}
	return nil
}

// readRecord reads the shared record when there is one, the stored one
// otherwise.
func readRecord(ctx context.Context, store Store, tx dal.ReadSession, shared *Record, userID, productID string) (Record, error) {
	if shared != nil {
		return *shared, nil
	}
	return store.ReadTx(ctx, tx, userID, productID)
}

// fixWriter writes the fix point's result. On a shared record it applies the
// fix to the record as it is at write time, unless a referrer was fixed on
// it since (a real referrer is never overwritten).
func fixWriter(store Store, shared *Record, userID, productID string, rec Record, now time.Time, fixed *Candidate, all []Candidate) Writer {
	return func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if shared == nil {
			rec.FixedAt, rec.Fixed, rec.Candidates = now, fixed, all
			return writer(store, userID, productID, rec)(ctx, tx)
		}
		if shared.Fixed != nil {
			return nil
		}
		next := *shared
		next.FixedAt, next.Fixed, next.Candidates = now, fixed, all
		if err := writer(store, userID, productID, next)(ctx, tx); err != nil {
			return err
		}
		*shared = next
		return nil
	}
}
