package facade4aicloud

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

func moneyFenceKey() *record.Key { return record.NewKeyWithID("testMoneyFences", "a1") }
func moneyMonthKey(period string) *record.Key {
	return record.NewKeyWithParentAndID(moneyFenceKey(), "months", period)
}

func paidRequest(user, key, callID string, maximum int64) aicloud.AdmitRequest {
	r := admitReq(user, key)
	r.CallID, r.RequireMoney = callID, true
	r.MoneyCounterKeys = []*record.Key{moneyMonthKey(r.PeriodID)}
	r.PaidMoney = &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: "model", BoundID: "bound-v1", FenceKey: moneyFenceKey(), CounterKey: moneyMonthKey(r.PeriodID), BasisRevision: 1, MaxMicroEUR: maximum, Proven: true}
	return r
}

func seedPaidMonth(f *fixture, period string, basis, settled, outstanding int64) {
	f.seed(moneyFenceKey(), &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "a1", IngestEpoch: 1, ReconciledEpoch: 1})
	f.seed(moneyMonthKey(period), &dbo4aicloud.PaidMoneyMonthDbo{V: 1, Mode: "fake", AccountID: "a1", PeriodID: period, BasisRevision: 1, BasisMicroEUR: basis, SettledMicroEUR: settled, OutstandingMicroEUR: outstanding})
}

func paidMonth(f *fixture, period string) *dbo4aicloud.PaidMoneyMonthDbo {
	f.t.Helper()
	v := &dbo4aicloud.PaidMoneyMonthDbo{}
	if !f.get(moneyMonthKey(period), v) {
		f.t.Fatal("paid month missing")
	}
	return v
}

// fakeReconcile models the later trusted adapter's two-stage source fence. It
// proves the DAL transaction shape without selecting a production collection.
func fakeReconcile(f *fixture, epoch, revision, basis int64) error {
	return f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		fenceRec := record.NewRecordWithData(moneyFenceKey(), &dbo4aicloud.PaidMoneyFenceDbo{})
		fence := fenceRec.Data().(*dbo4aicloud.PaidMoneyFenceDbo)
		if err := tx.Get(ctx, fenceRec); err != nil {
			return err
		}
		monthRec := record.NewRecordWithData(moneyMonthKey("2026-10"), &dbo4aicloud.PaidMoneyMonthDbo{})
		month := monthRec.Data().(*dbo4aicloud.PaidMoneyMonthDbo)
		if err := tx.Get(ctx, monthRec); err != nil {
			return err
		}
		if epoch != fence.IngestEpoch || epoch <= fence.ReconciledEpoch || revision <= month.BasisRevision {
			return errors.New("stale source snapshot")
		}
		month.BasisRevision, month.BasisMicroEUR = revision, basis
		fence.ReconciledEpoch, fence.Unresolved = epoch, false
		if err := tx.Set(ctx, monthRec); err != nil {
			return err
		}
		return tx.Set(ctx, fenceRec)
	})
}

func TestPaidAdmissionExactEdgeAtomicAndReplay(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0) // 100 micro-EUR of admission room
	a := paidRequest("u1", "k1", "call-1", 100)
	b := paidRequest("u2", "k2", "call-2", 100)
	var wg sync.WaitGroup
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	results := make([]aicloud.AdmitResult, 2)
	errs := make([]error, 2)
	for i, req := range []aicloud.AdmitRequest{a, b} {
		wg.Add(1)
		go func(i int, req aicloud.AdmitRequest) {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			results[i], errs[i] = f.s.Admit(f.ctx, req)
		}(i, req)
	}
	<-ready
	<-ready
	close(start)
	wg.Wait()
	admitted := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("admit %d: %v", i, errs[i])
		}
		if results[i].Admitted {
			admitted++
		} else if results[i].Refusal != aicloud.ReasonMonthly {
			t.Fatalf("refusal %d: %+v", i, results[i])
		}
	}
	if admitted != 1 || paidMonth(f, "2026-10").OutstandingMicroEUR != 100 {
		t.Fatalf("edge results %+v, month %+v", results, paidMonth(f, "2026-10"))
	}
	if count, _ := f.count("a1", "2026-10"); count.Used != 1 || count.Questions != 1 {
		t.Fatalf("question count changed on refusal: %+v", count)
	}
	winner := a
	if results[1].Admitted {
		winner = b
	}
	if replay := f.admit(winner); !replay.Replayed || !replay.Admitted {
		t.Fatalf("stable replay = %+v", replay)
	}
	if paidMonth(f, "2026-10").OutstandingMicroEUR != 100 {
		t.Fatal("replay reserved twice")
	}
	winner.PaidMoney.MaxMicroEUR--
	if _, err := f.s.Admit(f.ctx, winner); err == nil {
		t.Fatal("altered maximum replay accepted")
	}
}

func TestPaidAdmissionLighterHeavierAndOriginalMonthSettlement(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 1000, 0, 0)
	seedPaidMonth(f, "2026-11", 1000, 0, 0)
	first := paidRequest("u1", "k1", "first", 100)
	first.Kind = aicloud.CallDecision
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	if got := f.admit(first); !got.Admitted {
		t.Fatalf("first = %+v", got)
	}
	lighter := paidRequest("u1", "k1", "lighter", 100)
	lighter.Now = first.Now.Add(time.Second)
	if got := f.admit(lighter); !got.Admitted || got.Counted {
		t.Fatalf("lighter = %+v", got)
	}
	heavier := paidRequest("u1", "k1", "heavier", 100)
	heavier = inNovember(heavier)
	heavier.MoneyCounterKeys = []*record.Key{moneyMonthKey("2026-11")}
	heavier.PaidMoney.CounterKey = moneyMonthKey("2026-11")
	heavier.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	heavier.Weight = 4
	if got := f.admit(heavier); !got.Admitted || got.Counted || got.AdmissionPeriodID != "2026-11" {
		t.Fatalf("heavier = %+v", got)
	}
	if paidMonth(f, "2026-10").OutstandingMicroEUR != 200 || paidMonth(f, "2026-11").OutstandingMicroEUR != 100 {
		t.Fatal("each call must reserve in its own month")
	}
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: false}); err != nil {
		t.Fatal(err)
	}
	if paidMonth(f, "2026-10").OutstandingMicroEUR != 200 {
		t.Fatal("unknown bill released a reservation")
	}
	settlement := aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 60}
	if err := f.s.SettlePaidMoney(f.ctx, settlement); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SettlePaidMoney(f.ctx, settlement); err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if old := paidMonth(f, "2026-10"); old.OutstandingMicroEUR != 100 || old.SettledMicroEUR != 60 {
		t.Fatalf("October settlement %+v", old)
	}
	if now := paidMonth(f, "2026-11"); now.OutstandingMicroEUR != 100 || now.SettledMicroEUR != 0 {
		t.Fatalf("November altered %+v", now)
	}
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 61}); err == nil {
		t.Fatal("conflicting settlement accepted")
	}
}

func TestPaidAdmissionDirtyBasisRefundAndOverbound(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	first := paidRequest("u1", "k1", "first", 80)
	f.admit(first)
	// Reconciliation may reduce the cash basis; old cost remains booked.
	f.seed(moneyFenceKey(), &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "a1", IngestEpoch: 2, ReconciledEpoch: 1, Unresolved: true})
	second := paidRequest("u2", "k2", "second", 10)
	second.PaidMoney.BasisRevision = 2
	if got, err := f.s.Admit(f.ctx, second); !errors.Is(err, aicloud.ErrPaidBasisUnresolved) || got.Admitted {
		t.Fatalf("pending refund = %+v, %v", got, err)
	}
	if err := fakeReconcile(f, 2, 2, 100); err != nil {
		t.Fatal(err)
	}
	if err := fakeReconcile(f, 1, 3, 200); err == nil {
		t.Fatal("late older snapshot restored basis")
	}
	if err := fakeReconcile(f, 2, 2, 200); err == nil {
		t.Fatal("duplicate snapshot changed basis")
	}
	if got := f.admit(second); got.Admitted || got.Refusal != aicloud.ReasonMonthly {
		t.Fatalf("refund threshold = %+v", got)
	}
	if paidMonth(f, "2026-10").OutstandingMicroEUR != 80 {
		t.Fatal("refund erased liability")
	}
	f.seed(moneyFenceKey(), &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "a1", IngestEpoch: 3, ReconciledEpoch: 2})
	if got, err := f.s.Admit(f.ctx, second); !errors.Is(err, aicloud.ErrPaidBasisUnresolved) || got.Admitted {
		t.Fatalf("dirty source = %+v, %v", got, err)
	}
	f.seed(moneyFenceKey(), &dbo4aicloud.PaidMoneyFenceDbo{V: 1, Mode: "fake", AccountID: "a1", IngestEpoch: 3, ReconciledEpoch: 3})
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 120}); err != nil {
		t.Fatal(err)
	}
	if month := paidMonth(f, "2026-10"); !month.Frozen || month.SettledMicroEUR != 120 || month.OutstandingMicroEUR != 0 {
		t.Fatalf("breached bound = %+v", month)
	}
	if got := f.admit(second); got.Admitted {
		t.Fatalf("frozen money still admitted: %+v", got)
	}
}

func TestPaidAdmissionRequiresProvenGuardAndCurrentBasis(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	for name, mutate := range map[string]func(*aicloud.AdmitRequest){
		"missing guard":   func(r *aicloud.AdmitRequest) { r.PaidMoney = nil },
		"unproven bound":  func(r *aicloud.AdmitRequest) { r.PaidMoney.Proven = false },
		"stale revision":  func(r *aicloud.AdmitRequest) { r.PaidMoney.BasisRevision = 2 },
		"wrong month key": func(r *aicloud.AdmitRequest) { r.PaidMoney.CounterKey = moneyMonthKey("2026-11") },
	} {
		t.Run(name, func(t *testing.T) {
			r := paidRequest("u1", "k1", "bad-call", 20)
			mutate(&r)
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("admitted without proof: %+v, %v", got, err)
			}
			if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 0 {
				t.Fatalf("money changed: %+v", month)
			}
			if _, found := f.count("a1", "2026-10"); found {
				t.Fatal("question count changed")
			}
		})
	}
}

func TestPaidAdmissionMoneyWriteFaultRollsBackQuestion(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	boom := errors.New("money counter write failed")
	f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
		if k.Collection() == "months" {
			return boom
		}
		return nil
	})
	if got, err := f.s.Admit(f.ctx, paidRequest("u1", "k1", "faulty-call", 20)); !errors.Is(err, boom) || got.Admitted {
		t.Fatalf("fault admission: %+v, %v", got, err)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 0 {
		t.Fatalf("money changed: %+v", month)
	}
	if _, found := f.count("a1", "2026-10"); found {
		t.Fatal("question count committed without money")
	}
	if _, found := f.call("faulty-call"); found {
		t.Fatal("call committed without money")
	}
}
