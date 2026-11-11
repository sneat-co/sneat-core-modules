package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

type providerReadFaultDB struct {
	dal.DB
	fail, reads int
}
type providerReadFaultTx struct {
	dal.ReadwriteTransaction
	db *providerReadFaultDB
}

var errProviderReadFault = errors.New("injected native preflight read failure")

func (d *providerReadFaultDB) RunReadwriteTransaction(c context.Context, w dal.RWTxWorker, o ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(c, func(c context.Context, tx dal.ReadwriteTransaction) error { return w(c, &providerReadFaultTx{tx, d}) }, o...)
}
func (t *providerReadFaultTx) Get(c context.Context, r record.Record) error {
	t.db.reads++
	if t.db.reads == t.db.fail {
		return errProviderReadFault
	}
	return t.ReadwriteTransaction.Get(c, r)
}
func (t *providerReadFaultTx) Exists(c context.Context, k *record.Key) (bool, error) {
	t.db.reads++
	if t.db.reads == t.db.fail {
		return false, errProviderReadFault
	}
	return t.ReadwriteTransaction.Exists(c, k)
}

func TestProviderWalletEveryNativeReadFailureAborts(t *testing.T) {
	// Inject at each actual read in new and exact-record replay preflight. The
	// seam is per-call, never a global DAL replacement; all writes are still real
	// native memory DAL transactions, not claimed to be actual SDK retries.
	for _, replay := range []bool{false, true} {
		for fail := 1; fail <= 22; fail++ {
			t.Run(fmt.Sprintf("replay%t-read%d", replay, fail), func(t *testing.T) {
				db, req := providerGuardSetup(t, true)
				full := providerFull(req)
				if replay {
					providerRun(t, db, full, 100, 100)
				}
				before := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
				state := providerPersistedState(t, db, req)
				fault := &providerReadFaultDB{DB: db, fail: fail}
				out, err := ExecuteProviderWallet(invoiceContext(fault, req.Source.CustomerID), full, providerExplicitPlan(t, 100, 100))
				if fault.reads < fail {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if !errors.Is(err, errProviderReadFault) || !reflect.DeepEqual(out, ProviderWalletOutcome{}) {
					t.Fatalf("read fault escaped %+v %v", out, err)
				}
				if got := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency); got != before {
					t.Fatalf("failed read mutated user %+v", got)
				}
				if got := providerPersistedState(t, db, req); got != state {
					t.Fatalf("failed read mutated source %+v", got)
				}
			})
		}
	}
}

func TestProviderWalletRetryReloadsAndReplansFreshNativeFacts(t *testing.T) {
	db, req := providerGuardSetup(t, true)
	full := providerFull(req)
	calls := 0
	seen := []int{}
	fault := &stagedFaultDB{DB: db, failOnCommit: true, retryOnFail: true, betweenAttempts: func(d dal.DB) error {
		_, err := RecordProviderOutflow(invoiceContext(d, req.Source.CustomerID), WalletMoveRequest{Currency: req.Source.Currency, Amount: 150, IdempotencyKey: "intervening-provider", Operation: "dispute_withdrawal"})
		return err
	}}
	p := providerPrepare(func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		calls++
		seen = append(seen, f.Wallet.Balance)
		claw := 100
		if calls == 2 {
			claw = 50
		}
		return providerExplicitPlan(t, 100, claw)(c, r, f)
	})
	out, err := ExecuteProviderWallet(invoiceContext(fault, req.Source.CustomerID), full, p)
	if err != nil || calls != 2 || !reflect.DeepEqual(seen, []int{100, -50}) || out.Event.Clawback != 50 {
		t.Fatalf("retry reused old plan %+v calls%d facts%v %v", out, calls, seen, err)
	}
	w := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
	if w.Balance != 0 || w.CashIn != 200 || w.CashOut != 250 || w.Seq != 5 {
		t.Fatalf("retry stale/partial wallet %+v", w)
	}
}

func TestProviderWalletRegistrationAndCallerSequenceRemainRequired(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	dbo4wallet.ResetScopeRegistry()
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 0))
	registerCommittedMeScope(t)
	spec, _ := dbo4wallet.GetScopeSpec("committedme")
	spec.Operations = []string{"dispute_withdrawal"}
	if err := dbo4wallet.RegisterScope(spec); err != nil {
		t.Fatal(err)
	}
	providerReject(t, db, providerAbsorb(req, 1), providerExplicitPlan(t, 0, 0))
}

func TestProviderWalletAliasReplayReadFailures(t *testing.T) {
	for fail := 1; fail <= 24; fail++ {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			db, req := providerGuardSetup(t, true)
			providerRun(t, db, providerBank(req, 100), 100, 100)
			fault := &providerReadFaultDB{DB: db, fail: fail}
			_, err := ExecuteProviderWallet(invoiceContext(fault, req.Source.CustomerID), providerFull(req), providerExplicitPlan(t, 0, 0))
			if fault.reads >= fail && !errors.Is(err, errProviderReadFault) {
				t.Fatalf("alias read failure: %v", err)
			}
		})
	}
	db, req := providerGuardSetup(t, true)
	bank := providerBank(req, 100)
	providerRun(t, db, bank, 100, 100)
	event := providerEventRecord(t, db, req.Source.CustomerID, bank.EventKey)
	event.Data().(*dbo4wallet.ProviderWalletEvent).Evidence = []byte("conflicting original")
	providerSet(t, db, event)
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 0, 0))
}

func TestProviderWalletOtherActionReadFailures(t *testing.T) {
	for _, absorb := range []bool{false, true} {
		for fail := 1; fail <= 13; fail++ {
			t.Run(fmt.Sprintf("abs%t/%d", absorb, fail), func(t *testing.T) {
				db, req := providerGuardSetup(t, false)
				if absorb {
					req = providerAbsorb(req, 1)
				} else {
					req.Source.OutflowKey = "other-outflow"
					req.Source.OutflowRef = "other-source"
					req.Source.FullReturnKey = "other-return"
					req.Source.CorrectionKey = "other-correction"
					req.EventKey = req.Source.OutflowKey
				}
				fault := &providerReadFaultDB{DB: db, fail: fail}
				_, err := ExecuteProviderWallet(invoiceContext(fault, req.Source.CustomerID), req, providerExplicitPlan(t, 0, 0))
				if fault.reads >= fail && !errors.Is(err, errProviderReadFault) {
					t.Fatalf("native read fault %v", err)
				}
			})
		}
	}
}
