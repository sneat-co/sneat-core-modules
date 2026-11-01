// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

// The real owned memory session remains intact, while the database deliberately
// substitutes the callback context and ignores cancellation during native Get.
// The product boundary must independently retain the original caller's bounds.
type authorityContextDB struct {
	dal.DB
	calls   int
	replace func(context.Context, int) context.Context
	after   func(int, context.Context, record.Record)
}

func (d *authorityContextDB) RunReadonlyTransaction(ctx context.Context, work dal.ROTxWorker, options ...dal.TransactionOption) error {
	d.calls++
	n := d.calls
	if d.replace != nil {
		ctx = d.replace(ctx, n)
	}
	return d.DB.RunReadonlyTransaction(context.Background(), func(_ context.Context, tx dal.ReadTransaction) error {
		return work(ctx, authorityContextTx{ReadTransaction: tx, call: n, after: d.after})
	}, options...)
}

type authorityContextTx struct {
	dal.ReadTransaction
	call  int
	after func(int, context.Context, record.Record)
}

func (t authorityContextTx) Get(ctx context.Context, value record.Record) error {
	err := t.ReadTransaction.Get(context.Background(), value)
	if t.after != nil {
		t.after(t.call, ctx, value)
	}
	return err
}

func TestAuthorityReadOriginalBoundsSurviveDatabaseContextReplacement(t *testing.T) {
	for _, scenario := range []string{
		"original canceled before callback", "original unnotified deadline before callback",
		"database canceled before callback", "database unnotified deadline before callback", "nil database context",
		"original canceled during credential IO", "original canceled inside callback", "database canceled inside callback",
		"original canceled during namespace IO", "original real deadline inside callback", "active detached context",
	} {
		t.Run(scenario, func(t *testing.T) {
			s, raw, native, actor, _, bearer, now := ownedBundleCredential(t)
			contributor(t)
			created, err := s.CreateSpace(context.Background(), actor, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned context fixture", RequestID: "owned-context-space"})
			require.NoError(t, err)
			request, cancelRequest := context.WithCancel(context.Background())
			defer cancelRequest()
			requestContext := request
			deadline := native.AuthTime.Add(time.Minute)
			if scenario == "original unnotified deadline before callback" {
				requestContext = unnotifiedDeadline{Context: request, until: deadline}
			}
			if scenario == "original real deadline inside callback" || scenario == "active detached context" {
				duration := time.Minute
				if scenario == "original real deadline inside callback" {
					duration = 50 * time.Millisecond
				}
				bounded, stop := context.WithTimeout(request, duration)
				defer stop()
				requestContext = bounded
			}
			database, cancelDatabase := context.WithCancel(context.Background())
			defer cancelDatabase()
			probe := &authorityContextDB{DB: raw}
			probe.replace = func(ctx context.Context, call int) context.Context {
				if call != 2 {
					return ctx
				}
				switch scenario {
				case "original canceled before callback":
					cancelRequest()
				case "original unnotified deadline before callback":
					*now = deadline
				case "database canceled before callback":
					cancelDatabase()
				case "database unnotified deadline before callback":
					return unnotifiedDeadline{Context: database, until: native.AuthTime.Add(-time.Second)}
				case "nil database context":
					return nil
				}
				return database
			}
			observedIO := false
			probe.after = func(call int, _ context.Context, value record.Record) {
				if call == 2 && ((scenario == "original canceled during credential IO" && value.Key().Collection() == "productDelegations") ||
					(scenario == "original canceled during namespace IO" && value.Key().Collection() == "spaces")) {
					observedIO = true
					cancelRequest()
				}
			}
			s.config.DB = probe
			product, err := s.NewProductOAuth(ownedOAuthConfig())
			require.NoError(t, err)
			called := false
			var output bytes.Buffer
			err = product.Read(requestContext, bearer, func(ctx context.Context, _ dal.ReadSession, read ReadAuthority) error {
				called = true
				require.Equal(t, actor.AuthorityID(), read.AuthorityID())
				switch scenario {
				case "original canceled inside callback":
					cancelRequest()
				case "database canceled inside callback":
					cancelDatabase()
				case "original real deadline inside callback":
					original, ok := requestContext.Deadline()
					require.True(t, ok)
					actual, ok := ctx.Deadline()
					require.True(t, ok)
					require.Equal(t, original, actual)
					require.Equal(t, original, read.ValidUntil())
					select {
					case <-ctx.Done():
					case <-time.After(time.Second):
						t.Fatal("detached database lost original request deadline")
					}
				}
				if scenario == "active detached context" {
					require.NoError(t, read.VerifySpaceRealm(created.Space.ID))
					original, _ := requestContext.Deadline()
					actual, ok := ctx.Deadline()
					require.True(t, ok)
					require.Equal(t, original, actual)
					return nil
				}
				if scenario == "original canceled during namespace IO" {
					require.Equal(t, ErrDenied, read.VerifySpaceRealm(created.Space.ID))
				} else {
					require.Empty(t, read.AuthorityID(), "original or native transaction cancellation must immediately close evidence")
					require.True(t, read.ValidUntil().IsZero())
					require.Equal(t, ErrDenied, read.VerifySpaceRealm(created.Space.ID))
					select {
					case <-ctx.Done():
					case <-time.After(time.Second):
						t.Fatal("callback context did not observe request/transaction cancellation")
					}
				}
				if read.AuthorityID() != "" {
					_, _ = output.WriteString("owned protected bytes")
				}
				return nil // Ignoring cancellation cannot turn this read into success.
			})
			if scenario == "active detached context" {
				require.NoError(t, err)
			} else {
				require.Equal(t, ErrDenied, err)
			}
			require.Equal(t, scenario == "original canceled inside callback" || scenario == "database canceled inside callback" || scenario == "original canceled during namespace IO" || scenario == "original real deadline inside callback" || scenario == "active detached context", called)
			if scenario == "original canceled during credential IO" || scenario == "original canceled during namespace IO" {
				require.True(t, observedIO, "negative must cross the actual owned native read")
			}
			require.Zero(t, output.Len())
		})
	}
}

func TestAuthorityReadRetainsBothContextBoundsAcrossAllNativeReads(t *testing.T) {
	for _, shorterDatabase := range []bool{false, true} {
		t.Run(map[bool]string{false: "original deadline", true: "shorter database deadline"}[shorterDatabase], func(t *testing.T) {
			s, raw, _, actor, _, bearer, _ := ownedBundleCredential(t)
			contributor(t)
			created, err := s.CreateSpace(context.Background(), actor, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned IO bounds fixture", RequestID: "owned-io-bounds"})
			require.NoError(t, err)
			request, stopRequest := context.WithTimeout(context.Background(), time.Minute)
			defer stopRequest()
			original, _ := request.Deadline()
			until := original
			database := context.Background()
			if shorterDatabase {
				bounded, stopDatabase := context.WithDeadline(database, original.Add(-30*time.Second))
				defer stopDatabase()
				database = bounded
				until, _ = bounded.Deadline()
			}
			probe := &authorityContextDB{DB: raw, replace: func(ctx context.Context, call int) context.Context {
				if call == 2 {
					return database
				}
				return ctx
			}}
			ioCalls := make(map[int]int)
			probe.after = func(call int, ctx context.Context, _ record.Record) {
				ioCalls[call]++
				deadline, ok := ctx.Deadline()
				require.True(t, ok, "every native credential/source/binding/namespace Get must be bounded")
				expected := original
				if call == 2 {
					expected = until
				}
				require.Equal(t, expected, deadline)
			}
			s.config.DB = probe
			product, err := s.NewProductOAuth(ownedOAuthConfig())
			require.NoError(t, err)
			require.NoError(t, product.Read(request, bearer, func(ctx context.Context, _ dal.ReadSession, read ReadAuthority) error {
				require.Equal(t, actor.AuthorityID(), read.AuthorityID())
				require.Equal(t, until, read.ValidUntil())
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.Equal(t, until, deadline)
				return read.VerifySpaceRealm(created.Space.ID)
			}))
			require.Equal(t, 3, probe.calls, "initial/current/fresh post-snapshot reads must all execute")
			for call := 1; call <= 3; call++ {
				require.Positive(t, ioCalls[call])
			}
		})
	}
}
