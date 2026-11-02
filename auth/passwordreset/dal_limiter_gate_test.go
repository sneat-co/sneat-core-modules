package passwordreset

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
)

// The wrapper can hold the DB call after the real callback and transaction
// complete: the email slot must also cover native commit/backoff/return time.
type emailGateDB struct {
	dal.DB
	run func(context.Context, dal.RWTxWorker, ...dal.TransactionOption) error
}

func (d *emailGateDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.run(ctx, work, opts...)
}

// Observe entry to the cancellation-aware wait without a production test hook.
type emailGateWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *emailGateWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

type emailGateResult struct {
	allowed bool
	err     error
}

func TestDALLimiterEmailGateHoldsThroughDBReturnAndCopy(t *testing.T) {
	for _, copied := range []bool{false, true} {
		t.Run(map[bool]string{false: "original", true: "value copy"}[copied], func(t *testing.T) {
			raw := protectedLimiterDB(t)
			afterCallback, finish, secondEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var release sync.Once
			defer release.Do(func() { close(finish) })
			var entries atomic.Int32
			db := &emailGateDB{DB: raw}
			db.run = func(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
				first := entries.Add(1) == 1
				if !first {
					close(secondEntered)
				}
				err := raw.RunReadwriteTransaction(ctx, work, opts...)
				if first {
					close(afterCallback)
					<-finish
				}
				return err
			}
			limiter, err := NewDALLimiter(db, DALLimiterConfig{})
			if err != nil {
				t.Fatal(err)
			}
			firstResult := make(chan emailGateResult, 1)
			go func() {
				allowed, err := limiter.Allow(t.Context(), "email:held-return")
				firstResult <- emailGateResult{allowed, err}
			}()
			select {
			case <-afterCallback:
			case <-time.After(time.Second):
				t.Fatal("first DB callback did not finish")
			}
			waitingLimiter := limiter
			if copied {
				value := *limiter
				waitingLimiter = &value
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waiting := &emailGateWaitContext{Context: ctx, waiting: make(chan struct{})}
			secondResult := make(chan emailGateResult, 1)
			go func() {
				allowed, err := waitingLimiter.Allow(waiting, "email:queued-return")
				secondResult <- emailGateResult{allowed, err}
			}()
			select {
			case <-waiting.waiting:
			case <-secondEntered:
				t.Fatal("queued email entered DB before the prior DB call returned")
			case <-time.After(time.Second):
				t.Fatal("queued email did not reach its context-aware wait")
			}
			cancel()
			select {
			case got := <-secondResult:
				if got.allowed || got.err == nil || got.err.Error() != "passwordreset: distributed limiter transaction failed" {
					t.Fatalf("queued cancellation allowed=%v err=%v", got.allowed, got.err)
				}
			case <-time.After(time.Second):
				t.Fatal("queued email ignored cancellation")
			}
			if entries.Load() != 1 {
				t.Fatalf("canceled waiter entered DB: entries=%d", entries.Load())
			}
			release.Do(func() { close(finish) })
			got := <-firstResult
			if !got.allowed || got.err != nil {
				t.Fatalf("held admission allowed=%v err=%v", got.allowed, got.err)
			}
		})
	}
}

func TestDALLimiterEmailGateLeavesIPAndOtherInstancesIndependent(t *testing.T) {
	for _, key := range []string{"ip:independent", "email:other-instance"} {
		t.Run(key, func(t *testing.T) {
			raw := protectedLimiterDB(t)
			held, finish := make(chan struct{}), make(chan struct{})
			var release sync.Once
			defer release.Do(func() { close(finish) })
			var entries atomic.Int32
			db := &emailGateDB{DB: raw}
			db.run = func(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
				first := entries.Add(1) == 1
				err := raw.RunReadwriteTransaction(ctx, work, opts...)
				if first {
					close(held)
					<-finish
				}
				return err
			}
			first, err := NewDALLimiter(db, DALLimiterConfig{})
			if err != nil {
				t.Fatal(err)
			}
			other := first
			if key == "email:other-instance" {
				other, err = NewDALLimiter(db, DALLimiterConfig{})
				if err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan emailGateResult, 1)
			go func() {
				allowed, err := first.Allow(t.Context(), "email:independence-holder")
				done <- emailGateResult{allowed, err}
			}()
			select {
			case <-held:
			case <-time.After(time.Second):
				t.Fatal("first DB call did not reach held return")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if allowed, err := other.Allow(ctx, key); !allowed || err != nil || entries.Load() != 2 {
				t.Fatalf("independent request allowed=%v err=%v entries=%d", allowed, err, entries.Load())
			}
			release.Do(func() { close(finish) })
			if got := <-done; !got.allowed || got.err != nil {
				t.Fatalf("holder allowed=%v err=%v", got.allowed, got.err)
			}
		})
	}
}

func TestDALLimiterEmailGateReleasesAfterErrorAndPanic(t *testing.T) {
	for _, panicAfterCallback := range []bool{false, true} {
		t.Run(map[bool]string{false: "error", true: "panic"}[panicAfterCallback], func(t *testing.T) {
			raw := protectedLimiterDB(t)
			failure := errors.New("owned DB terminal failure")
			calls := 0
			db := &emailGateDB{DB: raw}
			db.run = func(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
				calls++
				if err := raw.RunReadwriteTransaction(ctx, work, opts...); err != nil {
					return err
				}
				if calls == 1 {
					if panicAfterCallback {
						panic(failure)
					}
					return failure
				}
				return nil
			}
			limiter, err := NewDALLimiter(db, DALLimiterConfig{})
			if err != nil {
				t.Fatal(err)
			}
			func() {
				defer func() {
					if got := recover(); (got == failure) != panicAfterCallback || got != nil && got != failure {
						t.Fatalf("changed DB panic: %v", got)
					}
				}()
				allowed, err := limiter.Allow(t.Context(), "email:terminal-holder")
				if panicAfterCallback || allowed || err == nil || err.Error() != "passwordreset: distributed limiter transaction failed" {
					t.Fatalf("terminal DB result allowed=%v err=%v", allowed, err)
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if allowed, err := limiter.Allow(ctx, "email:after-terminal"); !allowed || err != nil || calls != 2 {
				t.Fatalf("slot retained after terminal DB return: allowed=%v err=%v calls=%d", allowed, err, calls)
			}
		})
	}
}

// Cancel the real underlying context at the post-acquisition status check.
// Its first check remains live, so this cannot pass through the precheck alone.
type emailGateAcquireContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *emailGateAcquireContext) Err() error {
	c.checks++
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestDALLimiterEmailGateCancellationAfterAcquireBeforeDB(t *testing.T) {
	raw := protectedLimiterDB(t)
	calls := 0
	db := &emailGateDB{DB: raw, run: func(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
		calls++
		return raw.RunReadwriteTransaction(ctx, work, opts...)
	}}
	limiter, err := NewDALLimiter(db, DALLimiterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	acquiring := &emailGateAcquireContext{Context: ctx, cancel: cancel}
	if allowed, err := limiter.Allow(acquiring, "email:post-acquisition"); allowed || err == nil || err.Error() != "passwordreset: distributed limiter transaction failed" || calls != 0 || acquiring.checks != 2 || ctx.Err() != context.Canceled {
		t.Fatalf("post-acquisition cancellation allowed=%v err=%v entries=%d checks=%d", allowed, err, calls, acquiring.checks)
	}
	if allowed, err := limiter.Allow(t.Context(), "email:after-acquisition"); !allowed || err != nil || calls != 1 {
		t.Fatalf("post-acquisition refusal retained slot: allowed=%v err=%v entries=%d", allowed, err, calls)
	}
}

func TestDALLimiterEmailGateCancellationAtDBEntry(t *testing.T) {
	raw := protectedLimiterDB(t)
	orders := &limiterOrderDB{DB: raw}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	db := &emailGateDB{DB: raw, run: func(actual context.Context, work dal.RWTxWorker, _ ...dal.TransactionOption) error {
		calls++
		cancel()
		return work(actual, limiterOrderTx{db: orders})
	}}
	limiter, err := NewDALLimiter(db, DALLimiterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := limiter.Allow(ctx, "email:DB-entry-cancellation"); allowed || err == nil || err.Error() != "passwordreset: distributed limiter transaction failed" || calls != 1 || len(orders.reads) != 1 || orders.reads[0] != "global" || len(orders.writes) != 0 {
		t.Fatalf("callback cancellation allowed=%v err=%v entries=%d reads=%v writes=%v", allowed, err, calls, orders.reads, orders.writes)
	}
	db.run = raw.RunReadwriteTransaction
	if allowed, err := limiter.Allow(t.Context(), "email:after-DB-entry"); !allowed || err != nil {
		t.Fatalf("callback cancellation retained slot: allowed=%v err=%v", allowed, err)
	}
}

func TestDALLimiterEmailGateMissingConfiguration(t *testing.T) {
	partial := &DALLimiter{db: protectedLimiterDB(t)}
	if allowed, err := partial.Allow(t.Context(), "email:partial"); allowed || err == nil || err.Error() != "passwordreset: distributed limiter is not configured" {
		t.Fatalf("nil email gate allowed=%v err=%v", allowed, err)
	}
	if allowed, err := partial.Allow(t.Context(), "unrecognized"); allowed || err == nil || err.Error() != "passwordreset: unsupported limiter key" {
		t.Fatalf("key validation moved after gate: allowed=%v err=%v", allowed, err)
	}
}
