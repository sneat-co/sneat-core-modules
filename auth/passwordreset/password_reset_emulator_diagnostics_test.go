//go:build integration

package passwordreset

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// This test-owned wrapper sees the SDK result before the production limiter
// deliberately redacts it. Only closed categories/counts are retained: never
// the error, message, document key, endpoint, transaction ID or request body.
type limiterDiagnosticDB struct {
	dal.DB
	transactions atomic.Int32
	callbacks    atomic.Int32
	sdk          [5]atomic.Int32
	contexts     [3]atomic.Int32
}

func (d *limiterDiagnosticDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, options ...dal.TransactionOption) error {
	d.transactions.Add(1)
	err := d.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		d.callbacks.Add(1)
		return work(txCtx, tx)
	}, options...)
	if err != nil {
		d.sdk[limiterSDKCategory(err)].Add(1)
		d.contexts[limiterContextCategory(ctx)].Add(1)
	}
	return err
}

func limiterSDKCategory(err error) int {
	switch status.Code(err) {
	case codes.DeadlineExceeded:
		return 0
	case codes.Aborted:
		return 1
	case codes.Canceled:
		return 2
	case codes.Unavailable:
		return 3
	default:
		return 4
	}
}

func limiterContextCategory(ctx context.Context) int {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 0
	case errors.Is(ctx.Err(), context.Canceled):
		return 1
	default:
		return 2
	}
}

func (d *limiterDiagnosticDB) summary(ctx context.Context) string {
	return fmt.Sprintf("transactions=%d callbacks=%d sdk_deadline=%d sdk_aborted=%d sdk_canceled=%d sdk_unavailable=%d sdk_other=%d failed_context_deadline=%d failed_context_canceled=%d failed_context_active=%d final_context=%s",
		d.transactions.Load(), d.callbacks.Load(), d.sdk[0].Load(), d.sdk[1].Load(), d.sdk[2].Load(), d.sdk[3].Load(), d.sdk[4].Load(),
		d.contexts[0].Load(), d.contexts[1].Load(), d.contexts[2].Load(), [3]string{"deadline", "canceled", "active"}[limiterContextCategory(ctx)])
}

type diagnosticFixtureDB struct {
	dal.DB
	ctx      context.Context
	err      error
	options  int
	attempts int
}

func (d *diagnosticFixtureDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, options ...dal.TransactionOption) error {
	d.ctx, d.options = ctx, len(options)
	d.attempts = dal.NewTransactionOptions(options...).Attempts()
	if err := work(ctx, nil); err != nil {
		return err
	}
	return d.err
}

func TestLimiterEmulatorDiagnosticClosedCategories(t *testing.T) {
	const privateCause = "owned-fixture-sensitive-key-and-endpoint"
	for i, code := range []codes.Code{codes.DeadlineExceeded, codes.Aborted, codes.Canceled, codes.Unavailable, codes.Internal} {
		for contextCategory := 0; contextCategory < 3; contextCategory++ {
			t.Run(fmt.Sprintf("sdk-%s-context-%d", code, contextCategory), func(t *testing.T) {
				ctx := context.Background()
				switch contextCategory {
				case 0:
					bounded, cancel := context.WithDeadline(ctx, time.Unix(1, 0))
					defer cancel()
					ctx = bounded
				case 1:
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					ctx = canceled
				}
				failure := status.Error(code, privateCause)
				native := &diagnosticFixtureDB{err: failure}
				db := &limiterDiagnosticDB{DB: native}
				callback := false
				err := db.RunReadwriteTransaction(ctx, func(actual context.Context, _ dal.ReadwriteTransaction) error {
					callback = true
					if actual != ctx {
						t.Fatal("diagnostics changed callback context")
					}
					return nil
				}, dal.TxWithAttempts(3))
				if err != failure || !callback || native.ctx != ctx || native.options != 1 || native.attempts != 3 {
					t.Fatal("diagnostics changed transaction result or inputs")
				}
				if db.transactions.Load() != 1 || db.callbacks.Load() != 1 || db.sdk[i].Load() != 1 || db.contexts[contextCategory].Load() != 1 {
					t.Fatal("diagnostic classification mismatch")
				}
				if strings.Contains(db.summary(ctx), privateCause) {
					t.Fatal("diagnostics retained a raw SDK message")
				}
			})
		}
	}
	plain := errors.New(privateCause)
	if limiterSDKCategory(plain) != 4 {
		t.Fatal("untyped errors must have a closed other category")
	}
	native := &diagnosticFixtureDB{}
	db := &limiterDiagnosticDB{DB: native}
	if db.RunReadwriteTransaction(context.Background(), func(context.Context, dal.ReadwriteTransaction) error { return nil }) != nil {
		t.Fatal("diagnostics changed successful transaction")
	}
	for i := range db.sdk {
		if db.sdk[i].Load() != 0 {
			t.Fatal("successful transaction counted as failure")
		}
	}
}
