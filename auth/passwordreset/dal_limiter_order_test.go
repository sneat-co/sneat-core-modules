package passwordreset

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/access"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

type limiterOrderDB struct {
	dal.DB
	reads, writes []string
	failRead      string
	afterRead     func(string)
	batches       int
	decodeRead    string
	afterBatch    func()
}

func (db *limiterOrderDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return work(txCtx, limiterOrderTx{ReadwriteTransaction: tx, db: db})
	}, opts...)
}

type limiterOrderTx struct {
	dal.ReadwriteTransaction
	db *limiterOrderDB
}

func (tx limiterOrderTx) Get(ctx context.Context, r record.Record) error {
	id := r.Key().ID.(string)
	tx.db.reads = append(tx.db.reads, id)
	if err := ctx.Err(); err != nil {
		return err
	}
	if id == tx.db.failRead {
		return errors.New("private fixture read failure")
	}
	err := tx.ReadwriteTransaction.Get(ctx, r)
	if tx.db.afterRead != nil {
		tx.db.afterRead(id)
	}
	return err
}

func (tx limiterOrderTx) GetMulti(ctx context.Context, records []record.Record) error {
	tx.db.batches++
	for _, rec := range records {
		if err := tx.Get(ctx, rec); err != nil && !record.IsNotFound(err) {
			return err
		}
	}
	for _, rec := range records {
		if rec.Key().ID == tx.db.decodeRead {
			rec.SetError(errors.New("owned decode failure"))
		}
	}
	if tx.db.afterBatch != nil {
		tx.db.afterBatch()
	}
	return nil
}

func (tx limiterOrderTx) Set(ctx context.Context, r record.Record) error {
	tx.db.writes = append(tx.db.writes, r.Key().ID.(string))
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func TestDALLimiterCounterOrderAndEarlyDenials(t *testing.T) {
	for _, email := range []bool{true, false} {
		t.Run(map[bool]string{true: "email", false: "ip"}[email], func(t *testing.T) {
			db := &limiterOrderDB{DB: protectedLimiterDB(t)}
			limiter, err := NewDALLimiter(db, DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 2, Window: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			key := "ip:owned-fixture"
			if email {
				key = "email:owned-fixture"
			}
			wantReads := []string{hashLimiterKey(key)}
			wantWrites := []string{hashLimiterKey(key)}
			if email {
				wantReads = append([]string{"global"}, wantReads...)
				wantWrites = append(wantWrites, "global")
			}
			if allowed, err := limiter.Allow(context.Background(), key); !allowed || err != nil {
				t.Fatalf("first admission allowed=%v err=%v", allowed, err)
			}
			if !reflect.DeepEqual(db.reads, wantReads) || !reflect.DeepEqual(db.writes, wantWrites) || email && db.batches != 1 || !email && db.batches != 0 {
				t.Fatalf("first admission reads=%v writes=%v", db.reads, db.writes)
			}
			db.reads, db.writes = nil, nil
			db.batches = 0
			if allowed, err := limiter.Allow(context.Background(), key); allowed || err != nil {
				t.Fatalf("cooldown allowed=%v err=%v", allowed, err)
			}
			if !reflect.DeepEqual(db.reads, wantReads) || len(db.writes) != 0 {
				t.Fatalf("cooldown reads=%v writes=%v", db.reads, db.writes)
			}
			if !email {
				return
			}
			if allowed, err := limiter.Allow(context.Background(), "email:second-owned-fixture"); !allowed || err != nil {
				t.Fatalf("second admission allowed=%v err=%v", allowed, err)
			}
			db.reads, db.writes = nil, nil
			db.batches = 0
			if allowed, err := limiter.Allow(context.Background(), "email:unread-owned-fixture"); allowed || err != nil {
				t.Fatalf("global cap allowed=%v err=%v", allowed, err)
			}
			if !reflect.DeepEqual(db.reads, []string{"global", hashLimiterKey("email:unread-owned-fixture")}) || len(db.writes) != 0 || db.batches != 1 {
				t.Fatalf("global-cap batch read or write-free refusal changed: reads=%v writes=%v", db.reads, db.writes)
			}
		})
	}
}

func TestDALLimiterCounterReadFailureAndCancellation(t *testing.T) {
	key := "email:owned-fixture"
	for _, mode := range []string{"global-read-error", "key-read-error", "canceled-before-read", "canceled-after-global"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			db := &limiterOrderDB{DB: protectedLimiterDB(t)}
			wantReads := []string{"global"}
			switch mode {
			case "global-read-error":
				db.failRead = "global"
			case "key-read-error":
				db.failRead = hashLimiterKey(key)
				wantReads = append(wantReads, hashLimiterKey(key))
			case "canceled-before-read":
				cancel()
				wantReads = nil
			case "canceled-after-global":
				db.afterRead = func(id string) {
					if id == "global" {
						cancel()
					}
				}
				wantReads = append(wantReads, hashLimiterKey(key))
			}
			limiter, err := NewDALLimiter(db, DALLimiterConfig{})
			if err != nil {
				t.Fatal(err)
			}
			allowed, err := limiter.Allow(ctx, key)
			if allowed || err == nil || err.Error() != "passwordreset: distributed limiter transaction failed" {
				t.Fatalf("failed read allowed=%v err=%v", allowed, err)
			}
			if !reflect.DeepEqual(db.reads, wantReads) || len(db.writes) != 0 {
				t.Fatalf("failed read reads=%v writes=%v", db.reads, db.writes)
			}
		})
	}
}

func TestDALLimiterBatchFailureCannotPublishAdmission(t *testing.T) {
	for _, mode := range []string{"global-decode", "key-decode", "canceled-after-batch", "ip-read-error"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			db := &limiterOrderDB{DB: protectedLimiterDB(t)}
			key := "email:owned-batch-failure"
			wantBatches := 1
			switch mode {
			case "global-decode":
				db.decodeRead = "global"
			case "key-decode":
				db.decodeRead = hashLimiterKey(key)
			case "canceled-after-batch":
				db.afterBatch = cancel
			case "ip-read-error":
				key = "ip:owned-batch-failure"
				db.failRead = hashLimiterKey(key)
				wantBatches = 0
			}
			limiter, err := NewDALLimiter(db, DALLimiterConfig{})
			if err != nil {
				t.Fatal(err)
			}
			allowed, err := limiter.Allow(ctx, key)
			if allowed || err == nil || len(db.writes) != 0 || db.batches != wantBatches {
				t.Fatalf("failed batch admitted=%v error=%v writes=%v batches=%d", allowed, err, db.writes, db.batches)
			}
		})
	}
}

// Retry one successfully evaluated callback after its transaction is rolled back.
// Native SDK transaction retries may leave a missing record's old target intact.
type limiterRetryDB struct {
	dal.DB
	calls int
}

func (db *limiterRetryDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, options ...dal.TransactionOption) error {
	retry := errors.New("owned transaction retry")
	for attempt := 0; attempt < 2; attempt++ {
		err := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			db.calls++
			if err := work(ctx, tx); err != nil {
				return err
			}
			if attempt == 0 {
				return retry
			}
			return nil
		}, options...)
		if !errors.Is(err, retry) {
			return err
		}
	}
	return retry
}
func TestDALLimiterRetriedMissingCountersUseFreshTargets(t *testing.T) {
	raw := protectedLimiterDB(t)
	db := &limiterRetryDB{DB: raw}
	limiter, err := NewDALLimiter(db, DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 8, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key := "email:owned-retry"
	allowed, err := limiter.Allow(t.Context(), key)
	if err != nil || !allowed || db.calls != 2 {
		t.Fatalf("retried admission allowed=%v error=%v callbacks=%d", allowed, err, db.calls)
	}
	for _, id := range []string{"global", hashLimiterKey(key)} {
		counter, err := readCounter(t.Context(), limiterReadOnlyCounterTx{DB: raw}, newLimiterRecord(id))
		if err != nil || counter.Count != 1 {
			t.Fatalf("counter %s count=%d err=%v", id, counter.Count, err)
		}
	}
}

// ReadCounter only uses Get; keep the real protected DB for committed verification.
type limiterReadOnlyCounterTx struct {
	dal.ReadwriteTransaction
	DB dal.DB
}

func (tx limiterReadOnlyCounterTx) Get(ctx context.Context, r record.Record) error {
	return tx.DB.Get(ctx, r)
}

func TestDALLimiterRealBatchCooldownKeepsGlobalBudget(t *testing.T) {
	db := protectedLimiterDB(t)
	limiter, err := NewDALLimiter(db, DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 64, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key := "email:owned-real-batch-cooldown"
	if allowed, err := limiter.Allow(t.Context(), key); err != nil || !allowed {
		t.Fatalf("first actual batch allowed=%v err=%v", allowed, err)
	}
	if allowed, err := limiter.Allow(t.Context(), key); err != nil || allowed {
		t.Fatalf("populated actual batch allowed=%v err=%v", allowed, err)
	}
	for _, id := range []string{"global", hashLimiterKey(key)} {
		rec := newLimiterRecord(id)
		if err := db.Get(t.Context(), rec); err != nil {
			t.Fatal(err)
		}
		if count := rec.Data().(*limiterCounter).Count; count != 1 {
			t.Fatalf("denied request changed %s count to%d", id, count)
		}
	}
}

func TestDALLimiterCounterEnvelopePreservesConditionalDenial(t *testing.T) {
	raw := protectedLimiterDB(t)
	policy := access.MustPolicy("owned-healthy-counter", access.Root(access.Allow(access.Get, "zero-only").Where(dal.WhereField("count", dal.Equal, 0)), access.Allow(access.Write, "write")))
	db, err := access.SecureDB(raw, access.WithDatabasePolicies(policy))
	if err != nil {
		t.Fatal(err)
	}
	limiter, err := NewDALLimiter(db, DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 64, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key := "email:owned-conditional-healthy"
	if allowed, err := limiter.Allow(t.Context(), key); err != nil || !allowed {
		t.Fatalf("missing counters admission=%v err=%v", allowed, err)
	}
	if allowed, err := limiter.Allow(t.Context(), key); err == nil || allowed {
		t.Fatalf("conditional counter policy bypassed admission=%v err=%v", allowed, err)
	}
	rec := newLimiterRecord("global")
	if err := raw.Get(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if count := rec.Data().(*limiterCounter).Count; count != 1 {
		t.Fatalf("denied conditional read changed counter to%d", count)
	}
}
