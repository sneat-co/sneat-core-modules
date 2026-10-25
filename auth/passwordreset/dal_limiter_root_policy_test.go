package passwordreset

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func protectedLimiterDB(t *testing.T) dal.DB {
	t.Helper()
	db, e := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if e != nil {
		t.Fatal(e)
	}
	return db
}

type limiterGlobalFailureDB struct{ dal.DB }

func (db limiterGlobalFailureDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, limiterGlobalFailureTx{tx})
	}, opts...)
}

type limiterGlobalFailureTx struct{ dal.ReadwriteTransaction }

func (tx limiterGlobalFailureTx) Set(ctx context.Context, r record.Record) error {
	if r.Key().ID == "global" {
		return errors.New("injected global write failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}
func TestLimiterProtectedHierarchyTTLAndAtomicRollback(t *testing.T) {
	db := protectedLimiterDB(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	config := DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 1, Window: time.Hour}
	broken, e := NewDALLimiter(limiterGlobalFailureDB{db}, config)
	if e != nil {
		t.Fatal(e)
	}
	broken.now = func() time.Time { return now }
	key := emailKey("person@example.test")
	id := hashLimiterKey(key)
	if allowed, e := broken.Allow(ctx, key); allowed || e == nil {
		t.Fatal("partial admission committed")
	}
	parent := record.NewKeyWithID("ext", "auth")
	scoped := record.NewKeyWithParentAndID(parent, "auth_internal_password_reset_limits", id)
	if e := db.Get(ctx, record.NewRecord(scoped)); !record.IsNotFound(e) {
		t.Fatalf("per-key counter escaped rollback: %v", e)
	}
	limiter, e := NewDALLimiter(db, config)
	if e != nil {
		t.Fatal(e)
	}
	limiter.now = func() time.Time { return now }
	if allowed, e := limiter.Allow(ctx, key); !allowed || e != nil {
		t.Fatal(allowed, e)
	}
	var counter limiterCounter
	if e := db.Get(ctx, record.NewRecordWithData(scoped, &counter)); e != nil {
		t.Fatal(e)
	}
	if counter.Count != 1 || counter.ExpiresAt != now.Add(2*time.Hour) {
		t.Fatalf("TTL/counter changed: %+v", counter)
	}
	if e := db.Get(ctx, record.NewRecord(record.NewKeyWithID(DALLimiterCollectionName, id))); !record.IsNotFound(e) {
		t.Fatalf("obsolete root used: %v", e)
	}
	if allowed, e := limiter.Allow(ctx, emailKey("other@example.test")); allowed || e != nil {
		t.Fatal("global cap lost", allowed, e)
	}
}
