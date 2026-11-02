package passwordreset

import (
	"context"
	"errors"
	"github.com/dal-go/dalgo/access"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"testing"
)

type counterDecodeFixtureDB struct {
	dal.DB
	bad                   string
	gets, batches, writes int
}
type counterDecodeFixtureTx struct {
	dal.ReadwriteTransaction
	owner *counterDecodeFixtureDB
}

func (db *counterDecodeFixtureDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return fn(c, counterDecodeFixtureTx{tx, db})
	}, opts...)
}
func (tx counterDecodeFixtureTx) read(r record.Record) error {
	if r.Key().ID == tx.owner.bad {
		e := errors.New("owned malformed counter decode")
		r.SetError(e)
		return e
	}
	r.SetError(record.ErrRecordNotFound)
	return record.ErrRecordNotFound
}
func (tx counterDecodeFixtureTx) Get(_ context.Context, r record.Record) error {
	tx.owner.gets++
	return tx.read(r)
}

// Faithful pinned-provider terminal-state contract: Get returns the decode
// error, while GetMulti sets each record state but returns a nil aggregate.
// This is a local boundary fixture, not a native Firestore execution claim.
func (tx counterDecodeFixtureTx) GetMulti(_ context.Context, rs []record.Record) error {
	tx.owner.batches++
	for _, r := range rs {
		_ = tx.read(r)
	}
	return nil
}
func (tx counterDecodeFixtureTx) Set(ctx context.Context, r record.Record) error {
	tx.owner.writes++
	return tx.ReadwriteTransaction.Set(ctx, r)
}
func TestLimiterConditionalBatchDecodeReturnsErrorWithoutPanic(t *testing.T) {
	const key = "email:owned-conditional-counter"
	for _, conditional := range []bool{false, true} {
		for _, id := range []string{"global", hashLimiterKey(key)} {
			name := "root-only/" + id
			if conditional {
				name = "conditional/" + id
			}
			t.Run(name, func(t *testing.T) {
				raw := &counterDecodeFixtureDB{DB: protectedLimiterDB(t), bad: id}
				var db dal.DB = raw
				if conditional {
					policy := access.MustPolicy("owned-counter-policy", access.Root(access.Allow(access.Get, "conditional-read").Where(dal.WhereField("count", dal.GreaterOrEqual, 0)), access.Allow(access.Write, "write")))
					var err error
					db, err = access.SecureDB(raw, access.WithDatabasePolicies(policy))
					if err != nil {
						t.Fatal(err)
					}
				}
				limiter, err := NewDALLimiter(db, DALLimiterConfig{})
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if recovered := recover(); recovered != nil {
						t.Errorf("counter decode must return refusal, not panic: %v; gets=%d batches=%d writes=%d", recovered, raw.gets, raw.batches, raw.writes)
					}
				}()
				allowed, err := limiter.Allow(context.Background(), key)
				if allowed || err == nil || raw.writes != 0 || raw.gets+raw.batches == 0 {
					t.Fatalf("allowed=%v err=%v gets=%d batches=%d writes=%d", allowed, err, raw.gets, raw.batches, raw.writes)
				}
			})
		}
	}
}
