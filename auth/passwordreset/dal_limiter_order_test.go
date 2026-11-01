package passwordreset

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

type limiterOrderDB struct {
	dal.DB
	reads, writes []string
	failRead      string
	afterRead     func(string)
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
			if !reflect.DeepEqual(db.reads, wantReads) || !reflect.DeepEqual(db.writes, wantWrites) {
				t.Fatalf("first admission reads=%v writes=%v", db.reads, db.writes)
			}
			db.reads, db.writes = nil, nil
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
			if allowed, err := limiter.Allow(context.Background(), "email:unread-owned-fixture"); allowed || err != nil {
				t.Fatalf("global cap allowed=%v err=%v", allowed, err)
			}
			if !reflect.DeepEqual(db.reads, []string{"global"}) || len(db.writes) != 0 {
				t.Fatalf("global cap acquired per-key I/O: reads=%v writes=%v", db.reads, db.writes)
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
