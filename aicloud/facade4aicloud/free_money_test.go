package facade4aicloud

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

type noReadAfterWriteTx struct {
	dal.ReadwriteTransaction
	wrote bool
}

type lowerFirstAttemptBoundTx struct{ dal.ReadwriteTransaction }

type globalReadBarrier struct {
	reads, attempts atomic.Int32
	reached         chan struct{}
	release         chan struct{}
}

type barredGlobalTx struct {
	dal.ReadwriteTransaction
	barrier *globalReadBarrier
}

func (t barredGlobalTx) Get(ctx context.Context, rec record.Record) error {
	err := t.ReadwriteTransaction.Get(ctx, rec)
	if rec.Key().Collection() == "fakeFreeGlobal" && t.barrier.reads.Add(1) <= 2 {
		t.barrier.reached <- struct{}{}
		select {
		case <-t.barrier.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (t lowerFirstAttemptBoundTx) Get(ctx context.Context, rec record.Record) error {
	if err := t.ReadwriteTransaction.Get(ctx, rec); err != nil {
		return err
	}
	if rec.Key().Collection() == dbo4aicloud.QuestionCallCollection {
		rec.Data().(*dbo4aicloud.QuestionCallDbo).FreeMoney.MaxMicroEUR = 20
	}
	return nil
}

func (t *noReadAfterWriteTx) Get(ctx context.Context, rec record.Record) error {
	if t.wrote {
		return errors.New("read after transaction write")
	}
	return t.ReadwriteTransaction.Get(ctx, rec)
}

func (t *noReadAfterWriteTx) Set(ctx context.Context, rec record.Record) error {
	t.wrote = true
	return t.ReadwriteTransaction.Set(ctx, rec)
}

func freeSettingsKey() *record.Key { return dbo4aicloud.InfrastructureKey("fakeFreeSettings", "p") }
func freePersonKey(user, period string) *record.Key {
	return record.NewKeyWithParentAndID(dbo4aicloud.InfrastructureKey("fakeFreePeople", user), "months", period)
}
func freeGlobalKey(period string) *record.Key {
	return dbo4aicloud.InfrastructureKey("fakeFreeGlobal", period)
}

func freeMoneyRequest(user, question, call string, maximum int64) aicloud.AdmitRequest {
	r := admitReq(user, question)
	r.CallID, r.RequireMoney = call, true
	prepared := fakePreparedRef("fake-model")
	r.Prepared = &prepared
	r.FreeMoney = &aicloud.FreeMoneyRequest{
		Product: r.Product, UserID: user, AccountID: r.AccountID, PeriodID: r.PeriodID,
		ModelID: "fake-model", BoundID: "fake-bound", MaxMicroEUR: maximum, Proven: true, Prepared: prepared,
		SettingsKey: freeSettingsKey(), PersonCounterKey: freePersonKey(user, r.PeriodID), GlobalCounterKey: freeGlobalKey(r.PeriodID),
	}
	r.MoneyCounterKeys = []*record.Key{r.FreeMoney.PersonCounterKey, r.FreeMoney.GlobalCounterKey}
	return r
}

func seedFreeSettings(f *fixture, first, later, global int64) {
	f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{V: 1, Product: "p", Revision: 1, FirstMicroEUR: first, LaterMicroEUR: later, GlobalMicroEUR: global})
}

func freeMonth(f *fixture, key *record.Key) *dbo4aicloud.FreeMoneyMonthDbo {
	f.t.Helper()
	v := &dbo4aicloud.FreeMoneyMonthDbo{}
	if !f.get(key, v) {
		f.t.Fatal("free month missing")
	}
	return v
}

func TestFreeMoneyTwoCounterRaceAndReplay(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 70)
	reqs := []aicloud.AdmitRequest{freeMoneyRequest("u1", "q1", "call1", 50), freeMoneyRequest("u2", "q2", "call2", 50)}
	reqs[1].AccountID, reqs[1].FreeMoney.AccountID = "a2", "a2"
	reqs[1].CountKey = countKeyOf("a2", "2026-10")
	barrier := &globalReadBarrier{reached: make(chan struct{}, 2), release: make(chan struct{})}
	f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
		return f.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			barrier.attempts.Add(1)
			return worker(ctx, barredGlobalTx{ReadwriteTransaction: tx, barrier: barrier})
		}, dal.TxWithAttempts(questionTxAttempts))
	}
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]aicloud.AdmitResult, 2)
	errs := make([]error, 2)
	for i, req := range reqs {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results[i], errs[i] = f.s.Admit(ctx, req) }()
	}
	close(start)
	for range 2 {
		select {
		case <-barrier.reached:
		case <-ctx.Done():
			t.Fatal("both first attempts did not read the same global counter")
		}
	}
	close(barrier.release)
	wg.Wait()
	if barrier.attempts.Load() < 3 {
		t.Fatalf("missing conflict retry: %d attempts", barrier.attempts.Load())
	}
	winner, admitted := -1, 0
	for i, r := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if r.Admitted {
			admitted++
			winner = i
		} else if r.Refusal != aicloud.ReasonMonthly {
			t.Fatalf("refusal: %+v", r)
		}
	}
	if admitted != 1 || freeMonth(f, freeGlobalKey("2026-10")).OutstandingMicroEUR != 50 {
		t.Fatalf("not atomic: %+v", results)
	}
	if again := f.admit(reqs[winner]); !again.Replayed || !again.MoneyReserved {
		t.Fatalf("replay: %+v", again)
	}
	loser := 1 - winner
	if _, exists := f.call(reqs[loser].CallID); exists {
		t.Fatal("refused call persisted")
	}
	if count, found := f.count(reqs[loser].AccountID, "2026-10"); found || count.Used != 0 {
		t.Fatalf("loser count changed: %+v", count)
	}
	if first, _ := f.s.FirstPeriod(f.ctx, "p", reqs[loser].UserID); first != "" {
		t.Fatalf("loser marker: %s", first)
	}
	if f.get(reqs[loser].FreeMoney.PersonCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{}) {
		t.Fatal("loser reserved personal money")
	}
	changed := reqs[winner]
	copyMoney := *changed.FreeMoney
	copyMoney.MaxMicroEUR++
	changed.FreeMoney = &copyMoney
	if _, err := f.s.Admit(f.ctx, changed); err == nil {
		t.Fatal("altered replay accepted")
	}
}

func TestFreeMoneySettlementAndFirstPeriod(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 30, 200)
	first := freeMoneyRequest("u1", "q", "first", 60)
	first.Enforce = false // question limits observe, monetary limits still enforce
	res := f.admit(first)
	if !res.MoneyReserved || res.AdmissionPeriodID != "2026-10" {
		t.Fatalf("first admission: %+v", res)
	}
	period, err := f.s.FirstPeriod(f.ctx, "p", "u1")
	if err != nil || period != "2026-10" {
		t.Fatalf("first period: %q, %v", period, err)
	}
	second := freeMoneyRequest("u1", "q", "later", 40)
	second.Enforce = false
	if later := f.admit(second); !later.Admitted || later.Counted {
		t.Fatalf("zero-delta call: %+v", later)
	}
	if got := freeMonth(f, freePersonKey("u1", "2026-10")); got.OutstandingMicroEUR != 100 {
		t.Fatalf("personal reservation: %+v", got)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "first", FinalKnown: false}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.GiveBack(f.ctx, giveBackReq(first, res)); err != nil {
		t.Fatal(err)
	}
	if got := freeMonth(f, freeGlobalKey("2026-10")); got.OutstandingMicroEUR != 100 {
		t.Fatalf("unknown billing released liability: %+v", got)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 20}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 20}); err != nil {
		t.Fatal(err)
	}
	if got := freeMonth(f, freeGlobalKey("2026-10")); got.OutstandingMicroEUR != 40 || got.SettledMicroEUR != 20 {
		t.Fatalf("settled global: %+v", got)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "later", FinalKnown: true, FinalCostMicroEUR: 50}); !errors.Is(err, aicloud.ErrFreeMoneyBreached) {
		t.Fatalf("breach: %v", err)
	}
	for _, key := range []*record.Key{freePersonKey("u1", "2026-10"), freeGlobalKey("2026-10")} {
		if got := freeMonth(f, key); !got.Frozen || got.OutstandingMicroEUR != 0 || got.SettledMicroEUR != 70 {
			t.Fatalf("breached counter: %+v", got)
		}
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "later", FinalKnown: true, FinalCostMicroEUR: 50}); !errors.Is(err, aicloud.ErrFreeMoneyBreached) {
		t.Fatalf("breach replay: %v", err)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 21}); err == nil {
		t.Fatal("conflicting settlement accepted")
	}
	nov := freeMoneyRequest("u1", "q-new", "nov", 30)
	nov.Now = time.Date(2026, 11, 1, 0, 0, 1, 0, time.UTC)
	nov.PeriodID, nov.ResetsAt = "2026-11", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	nov.CountKey = countKeyOf("a1", nov.PeriodID)
	nov.FreeMoney.PeriodID = nov.PeriodID
	nov.FreeMoney.PersonCounterKey = freePersonKey("u1", nov.PeriodID)
	nov.FreeMoney.GlobalCounterKey = freeGlobalKey(nov.PeriodID)
	nov.MoneyCounterKeys = []*record.Key{nov.FreeMoney.PersonCounterKey, nov.FreeMoney.GlobalCounterKey}
	if got := f.admit(nov); !got.Admitted {
		t.Fatalf("later month refused: %+v", got)
	}
}

func TestFreeMoneyFaultsStayReserved(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 100, 100)
	req := freeMoneyRequest("u1", "q", "call", 50)
	f.admit(req)
	boom := errors.New("fake write fault")
	f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
		if k.Collection() == "fakeFreeGlobal" {
			return boom
		}
		return nil
	})
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 30}); err == nil {
		t.Fatal("write fault acknowledged")
	}
	if got := freeMonth(f, freePersonKey("u1", "2026-10")); got.OutstandingMicroEUR != 50 || got.SettledMicroEUR != 0 {
		t.Fatalf("partial settlement: %+v", got)
	}
	f.faulty(func(*record.Key) error { return nil }, func(*record.Key) error { return nil })
	f.seed(freeGlobalKey("2026-10"), &dbo4aicloud.FreeMoneyMonthDbo{V: 1, Scope: "global", Product: "p", PeriodID: "2026-10", OutstandingMicroEUR: 50, SettledMicroEUR: math.MaxInt64})
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 1}); err == nil {
		t.Fatal("overflow settled")
	}
	if got := freeMonth(f, freePersonKey("u1", "2026-10")); got.OutstandingMicroEUR != 50 || got.SettledMicroEUR != 0 {
		t.Fatalf("overflow released personal reservation: %+v", got)
	}
}

func TestFreeMoneyOverflowInEitherCounterRollsBackBoth(t *testing.T) {
	for name, corruptKey := range map[string]func() *record.Key{
		"person": func() *record.Key { return freePersonKey("u1", "2026-10") },
		"global": func() *record.Key { return freeGlobalKey("2026-10") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			f.admit(freeMoneyRequest("u1", "q", "call", 50))
			month := freeMonth(f, corruptKey())
			month.SettledMicroEUR = math.MaxInt64
			f.seed(corruptKey(), month)
			if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 1}); !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) {
				t.Fatalf("overflow admitted: %v", err)
			}
			for _, key := range []*record.Key{freePersonKey("u1", "2026-10"), freeGlobalKey("2026-10")} {
				if got := freeMonth(f, key); got.OutstandingMicroEUR != 50 {
					t.Fatalf("overflow released liability: %+v", got)
				}
			}
			if call, _ := f.call("call"); call.FreeMoney.State != "reserved" {
				t.Fatalf("overflow settled call: %+v", call)
			}
		})
	}
}

func TestGuardedFollowupToLegacyObservedQuestionReadsBeforeWrites(t *testing.T) {
	for _, weight := range []int64{1, 4} {
		t.Run("weight-"+string(rune('0'+weight)), func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			legacy := admitReq("u1", "same")
			legacy.CallID, legacy.Enforce, legacy.Kind = "old", false, aicloud.CallDecision
			f.admit(legacy)
			if first, _ := f.s.FirstPeriod(f.ctx, "p", "u1"); first != "" {
				t.Fatal("legacy observation started guarded month")
			}
			f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
				return f.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return worker(ctx, &noReadAfterWriteTx{ReadwriteTransaction: tx})
				})
			}
			guarded := freeMoneyRequest("u1", "same", "new", 20)
			guarded.Enforce, guarded.Weight = false, weight
			if result := f.admit(guarded); !result.Admitted {
				t.Fatalf("followup: %+v", result)
			}
			if first, _ := f.s.FirstPeriod(f.ctx, "p", "u1"); first != "2026-10" {
				t.Fatalf("missing guarded first period: %s", first)
			}
		})
	}
}

func TestGuardedFirstPeriodRejectsForeignOrFutureMarker(t *testing.T) {
	for name, marker := range map[string]dbo4aicloud.QuestionPersonDbo{
		"foreign":           {V: 1, Product: "p", UserID: "another", FirstPeriodID: "2026-10", FirstAt: qNow},
		"future":            {V: 1, Product: "p", UserID: "u1", FirstPeriodID: "2026-11", FirstAt: qNow.AddDate(0, 1, 0)},
		"mismatched period": {V: 1, Product: "p", UserID: "u1", FirstPeriodID: "2026-09", FirstAt: qNow},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			f.seed(newPersonRecord("p", "u1").Key(), &marker)
			req := freeMoneyRequest("u1", "q", "call", 20)
			if got, err := f.s.Admit(f.ctx, req); !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) || got.Admitted {
				t.Fatalf("invalid marker admitted: %+v %v", got, err)
			}
			if f.get(req.FreeMoney.PersonCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{}) {
				t.Fatal("invalid marker reserved money")
			}
		})
	}
}

func TestFreeMoneyAdmissionFailsClosedOnSettingsAndCounterFaults(t *testing.T) {
	for name, prepare := range map[string]func(*fixture, *aicloud.AdmitRequest){
		"missing settings": func(*fixture, *aicloud.AdmitRequest) {},
		"foreign settings": func(f *fixture, _ *aicloud.AdmitRequest) {
			f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{V: 1, Product: "other", Revision: 1, FirstMicroEUR: 100, LaterMicroEUR: 50, GlobalMicroEUR: 100})
		},
		"zero personal": func(f *fixture, _ *aicloud.AdmitRequest) { seedFreeSettings(f, 0, 50, 100) },
		"zero global":   func(f *fixture, _ *aicloud.AdmitRequest) { seedFreeSettings(f, 100, 50, 0) },
		"foreign person counter": func(f *fixture, r *aicloud.AdmitRequest) {
			seedFreeSettings(f, 100, 50, 100)
			f.seed(r.FreeMoney.PersonCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{V: 1, Scope: "person", Product: "p", UserID: "other", PeriodID: r.PeriodID})
		},
		"foreign global counter": func(f *fixture, r *aicloud.AdmitRequest) {
			seedFreeSettings(f, 100, 50, 100)
			f.seed(r.FreeMoney.GlobalCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{V: 1, Scope: "global", Product: "other", PeriodID: r.PeriodID})
		},
		"settings read fault": func(f *fixture, _ *aicloud.AdmitRequest) {
			seedFreeSettings(f, 100, 50, 100)
			f.faulty(func(k *record.Key) error {
				if k.Collection() == "fakeFreeSettings" {
					return errors.New("read fault")
				}
				return nil
			}, func(*record.Key) error { return nil })
		},
		"person read fault": func(f *fixture, _ *aicloud.AdmitRequest) {
			seedFreeSettings(f, 100, 50, 100)
			f.faulty(func(k *record.Key) error {
				if k.Collection() == "months" {
					return errors.New("read fault")
				}
				return nil
			}, func(*record.Key) error { return nil })
		},
		"global read fault": func(f *fixture, _ *aicloud.AdmitRequest) {
			seedFreeSettings(f, 100, 50, 100)
			f.faulty(func(k *record.Key) error {
				if k.Collection() == "fakeFreeGlobal" {
					return errors.New("read fault")
				}
				return nil
			}, func(*record.Key) error { return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			r := freeMoneyRequest("u1", "q", "call", 20)
			prepare(f, &r)
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("fault admitted: %+v %v", got, err)
			}
			if _, found := f.call("call"); found {
				t.Fatal("refused call persisted")
			}
		})
	}
}

func TestFreeMoneyRequestRejectsAlteredIdentityAndReferences(t *testing.T) {
	bad := record.NewKeyWithID("bad", 42)
	for name, mutate := range map[string]func(*aicloud.AdmitRequest){
		"unproven":                 func(r *aicloud.AdmitRequest) { r.FreeMoney.Proven = false },
		"foreign user":             func(r *aicloud.AdmitRequest) { r.FreeMoney.UserID = "other" },
		"foreign account":          func(r *aicloud.AdmitRequest) { r.FreeMoney.AccountID = "other" },
		"foreign period":           func(r *aicloud.AdmitRequest) { r.FreeMoney.PeriodID = "other" },
		"zero bound":               func(r *aicloud.AdmitRequest) { r.FreeMoney.MaxMicroEUR = 0 },
		"missing settings":         func(r *aicloud.AdmitRequest) { r.FreeMoney.SettingsKey = nil },
		"bad settings key":         func(r *aicloud.AdmitRequest) { r.FreeMoney.SettingsKey = bad },
		"bad person key":           func(r *aicloud.AdmitRequest) { r.FreeMoney.PersonCounterKey = bad },
		"bad global key":           func(r *aicloud.AdmitRequest) { r.FreeMoney.GlobalCounterKey = bad },
		"same counters":            func(r *aicloud.AdmitRequest) { r.FreeMoney.GlobalCounterKey = r.FreeMoney.PersonCounterKey },
		"settings same as counter": func(r *aicloud.AdmitRequest) { r.FreeMoney.SettingsKey = r.FreeMoney.PersonCounterKey },
		"bad reference":            func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[1] = bad },
		"different reference":      func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[1] = freeGlobalKey("2026-11") },
		"two intents":              func(r *aicloud.AdmitRequest) { r.PaidMoney = &aicloud.PaidMoneyRequest{} },
		"not required":             func(r *aicloud.AdmitRequest) { r.RequireMoney = false },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			r := freeMoneyRequest("u1", "q", "call", 20)
			mutate(&r)
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("invalid intent: %+v %v", got, err)
			}
			if _, found := f.call("call"); found {
				t.Fatal("invalid call persisted")
			}
		})
	}
}

func TestFreeMoneyCurrentSettingsDecreaseAndIndependentCaps(t *testing.T) {
	for name, limits := range map[string][2]int64{
		"personal": {30, 100},
		"global":   {100, 30},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, limits[0], 20, limits[1])
			f.admit(freeMoneyRequest("u1", "q1", "old", 30))
			// A setting change cannot erase the old reservation. The next
			// admission reads the new version inside its own transaction.
			f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{
				V: 1, Product: "p", Revision: 2, FirstMicroEUR: 10, LaterMicroEUR: 10, GlobalMicroEUR: 10,
			})
			next := freeMoneyRequest("u2", "q2", "new", 1)
			if name == "personal" {
				next = freeMoneyRequest("u1", "q2", "new", 1)
			}
			if got, err := f.s.Admit(f.ctx, next); err != nil || got.Admitted || got.Refusal != aicloud.ReasonMonthly {
				t.Fatalf("lower limit admitted: %+v %v", got, err)
			}
			if old := freeMonth(f, freeGlobalKey("2026-10")); old.OutstandingMicroEUR != 30 {
				t.Fatalf("setting decrease erased liability: %+v", old)
			}
		})
	}
}

func TestFreeMoneySettlementFaultAtEveryWriteRetainsBothReservations(t *testing.T) {
	for _, collection := range []string{dbo4aicloud.QuestionCallCollection, "months", "fakeFreeGlobal"} {
		t.Run(collection, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			f.admit(freeMoneyRequest("u1", "q", "call", 50))
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == collection {
					return errors.New("write fault")
				}
				return nil
			})
			if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 20}); !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) {
				t.Fatalf("write fault: %v", err)
			}
			for _, key := range []*record.Key{freePersonKey("u1", "2026-10"), freeGlobalKey("2026-10")} {
				if month := freeMonth(f, key); month.OutstandingMicroEUR != 50 || month.SettledMicroEUR != 0 {
					t.Fatalf("partial write: %+v", month)
				}
			}
			if call, _ := f.call("call"); call.FreeMoney.State != "reserved" {
				t.Fatalf("call changed: %+v", call)
			}
		})
	}
}

func TestFreeMoneyAdmissionWriteFaultRollsBackBothCountersAndCount(t *testing.T) {
	for _, collection := range []string{"months", "fakeFreeGlobal"} {
		t.Run(collection, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == collection {
					return errors.New("write fault")
				}
				return nil
			})
			r := freeMoneyRequest("u1", "q", "call", 30)
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("fault admitted: %+v %v", got, err)
			}
			if f.get(r.FreeMoney.PersonCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{}) || f.get(r.FreeMoney.GlobalCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{}) {
				t.Fatal("half reservation")
			}
			if _, found := f.count("a1", "2026-10"); found {
				t.Fatal("count committed")
			}
		})
	}
}

func TestFreeMoneyReplayAndSettlementRejectInvalidCallState(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	plain := admitReq("u1", "q")
	plain.CallID = "plain"
	f.admit(plain)
	changed := freeMoneyRequest("u1", "q", "plain", 10)
	if got, err := f.s.Admit(f.ctx, changed); err == nil || got.Admitted {
		t.Fatalf("unguarded call reused with money: %+v %v", got, err)
	}
	invalid := freeMoneyRequest("u1", "q", "another", 10)
	invalid.FreeMoney.SettingsKey = record.NewKeyWithID("bad", 42)
	if same, err := sameFreeIntent(&dbo4aicloud.QuestionCallDbo{FreeMoney: &dbo4aicloud.CallFreeMoney{}}, invalid); err == nil || same {
		t.Fatalf("invalid replay settings reference: %t %v", same, err)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "", FinalKnown: true}); err == nil {
		t.Fatal("empty call ID settled")
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "missing", FinalKnown: true}); err == nil {
		t.Fatal("missing call settled")
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "plain", FinalKnown: true}); err == nil {
		t.Fatal("non-money call settled")
	}
}

func TestFreeMoneySettlementCounterReadFaultKeepsReservation(t *testing.T) {
	for _, collection := range []string{freePersonKey("u1", "2026-10").Collection(), freeGlobalKey("2026-10").Collection()} {
		t.Run(collection, func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			f.admit(freeMoneyRequest("u1", "q", "call", 50))
			f.faulty(func(k *record.Key) error {
				if k.Collection() == collection {
					return errors.New("fake read fault")
				}
				return nil
			}, func(*record.Key) error { return nil })
			err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 20})
			if !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) || !strings.Contains(err.Error(), "fake read fault") {
				t.Fatalf("settlement error = %v, want the unresolved error naming the read fault", err)
			}
			f.faulty(func(*record.Key) error { return nil }, func(*record.Key) error { return nil })
			for _, key := range []*record.Key{freePersonKey("u1", "2026-10"), freeGlobalKey("2026-10")} {
				if got := freeMonth(f, key); got.OutstandingMicroEUR != 50 || got.SettledMicroEUR != 0 {
					t.Fatalf("read fault released liability: %+v", got)
				}
			}
			if call, _ := f.call("call"); call.FreeMoney.State != "reserved" {
				t.Fatalf("read fault settled call: %+v", call)
			}
		})
	}
}

func TestFreeMoneySettlementRefusesInconsistentOutstanding(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	f.admit(freeMoneyRequest("u1", "q", "call", 50))
	f.seed(freeGlobalKey("2026-10"), &dbo4aicloud.FreeMoneyMonthDbo{V: 1, Scope: "global", Product: "p", PeriodID: "2026-10", OutstandingMicroEUR: 49})
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 20}); err == nil {
		t.Fatal("inconsistent counter settled")
	}
	if got := freeMonth(f, freePersonKey("u1", "2026-10")); got.OutstandingMicroEUR != 50 {
		t.Fatalf("counter released: %+v", got)
	}
}

func TestFreeCallStateRejectsCorruption(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	f.admit(freeMoneyRequest("u1", "q", "call", 20))
	for name, mutate := range map[string]func(*dbo4aicloud.QuestionCallDbo){
		"two intents":       func(c *dbo4aicloud.QuestionCallDbo) { c.PaidMoney = &dbo4aicloud.CallPaidMoney{} },
		"bad free state":    func(c *dbo4aicloud.QuestionCallDbo) { c.FreeMoney.SettingsRevision = 0 },
		"bad settings path": func(c *dbo4aicloud.QuestionCallDbo) { c.FreeMoney.Settings[0].ID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			call, _ := f.call("call")
			mutate(call)
			if err := call.Validate(); err == nil {
				t.Fatal("corrupt call accepted")
			}
		})
	}
}

func TestFreeMoneyDirectHelpersRejectMalformedReplayAndMissingSettingsVersion(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	r := freeMoneyRequest("u1", "q", "call", 20)
	f.admit(r)
	call, _ := f.call("call")
	bad := freeMoneyRequest("u1", "q", "call", 20)
	bad.FreeMoney.SettingsKey = record.NewKeyWithID("bad", 42)
	if same, err := sameAdmissionIntent(call, bad); err == nil || same {
		t.Fatalf("malformed replay: %t %v", same, err)
	}
	q := newQuestionRecord("p", "u1", "q")
	if _, err := admissionCall(bad, q, 1, r.CountKey, newDayRecord("p", "u1", dayKey(qNow)).Key(), 1, true, &freeAdmission{settings: &dbo4aicloud.FreeMoneySettingsDbo{Revision: 1}}); err == nil {
		t.Fatal("malformed settings ref accepted")
	}
	if _, err := admissionCall(r, q, 1, r.CountKey, newDayRecord("p", "u1", dayKey(qNow)).Key(), 1, true); !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) {
		t.Fatalf("missing settings version: %v", err)
	}
}

func TestGuardedPersonReadAndWriteFaultsRollback(t *testing.T) {
	for _, weight := range []int64{1, 4} {
		t.Run("followup", func(t *testing.T) {
			f := newFixture(t)
			seedFreeSettings(f, 100, 50, 100)
			legacy := admitReq("u1", "q")
			legacy.Enforce, legacy.Kind, legacy.CallID = false, aicloud.CallDecision, "old"
			f.admit(legacy)
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == dbo4aicloud.QuestionPersonCollection {
					return errors.New("person marker write fault")
				}
				return nil
			})
			r := freeMoneyRequest("u1", "q", "new", 20)
			r.Enforce, r.Weight = false, weight
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("write fault admitted: %+v %v", got, err)
			}
			if f.get(r.FreeMoney.GlobalCounterKey, &dbo4aicloud.FreeMoneyMonthDbo{}) {
				t.Fatal("money committed after marker failure")
			}
		})
	}
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	f.faulty(func(k *record.Key) error {
		if k.Collection() == dbo4aicloud.QuestionPersonCollection {
			return errors.New("person read fault")
		}
		return nil
	}, func(*record.Key) error { return nil })
	if got, err := f.s.Admit(f.ctx, freeMoneyRequest("u1", "q", "call", 20)); err == nil || got.Admitted {
		t.Fatalf("read fault admitted: %+v %v", got, err)
	}
}

func TestPaidFirstGuardedObserveCallAlsoStartsFirstPeriod(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	r := paidRequest("u1", "q", "paid-guarded", 50)
	r.Enforce = false
	if got := f.admit(r); !got.MoneyReserved {
		t.Fatalf("paid guard missing: %+v", got)
	}
	if first, err := f.s.FirstPeriod(f.ctx, "p", "u1"); err != nil || first != "2026-10" {
		t.Fatalf("paid first period %s %v", first, err)
	}
}

func TestFreeMoneyCrossMonthGenerationAndLateSettlement(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 40, 200)
	old := freeMoneyRequest("u1", "same", "old-call", 30)
	old.Kind, old.MaxChatCalls = aicloud.CallDecision, 1
	old.Prepared = nil
	old.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	oldRes := f.admit(old)
	newReq := freeMoneyRequest("u1", "same", "new-call", 40)
	newReq.MaxChatCalls = 1
	newReq.Now = time.Date(2026, 11, 1, 0, 11, 0, 0, time.UTC)
	newReq.PeriodID, newReq.ResetsAt = "2026-11", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	newReq.CountKey = countKeyOf("a1", "2026-11")
	newReq.FreeMoney.PeriodID = "2026-11"
	newReq.FreeMoney.PersonCounterKey = freePersonKey("u1", "2026-11")
	newReq.FreeMoney.GlobalCounterKey = freeGlobalKey("2026-11")
	newReq.MoneyCounterKeys = []*record.Key{newReq.FreeMoney.PersonCounterKey, newReq.FreeMoney.GlobalCounterKey}
	newRes := f.admit(newReq)
	if !newRes.Counted || newRes.GenerationID == oldRes.GenerationID {
		t.Fatalf("new generation %+v %+v", oldRes, newRes)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: oldRes.CallID, FinalKnown: true, FinalCostMicroEUR: 20}); err != nil {
		t.Fatal(err)
	}
	if got := freeMonth(f, freeGlobalKey("2026-10")); got.SettledMicroEUR != 20 || got.OutstandingMicroEUR != 0 {
		t.Fatalf("old counter %+v", got)
	}
	if got := freeMonth(f, freeGlobalKey("2026-11")); got.SettledMicroEUR != 0 || got.OutstandingMicroEUR != 40 {
		t.Fatalf("new counter %+v", got)
	}
	if first, _ := f.s.FirstPeriod(f.ctx, "p", "u1"); first != "2026-10" {
		t.Fatalf("first month changed: %s", first)
	}
}

func TestFreeMoneyHeavierFollowupNextMonthReservesFullCallCost(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 40, 200)
	old := freeMoneyRequest("u1", "same", "first", 30)
	old.Kind = aicloud.CallDecision
	old.Prepared = nil
	old.Free = &aicloud.FreeAllowances{FirstMonth: 10, LaterMonths: 5}
	old.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(old)
	later := freeMoneyRequest("u1", "same", "heavier", 40)
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	later.PeriodID, later.ResetsAt = "2026-11", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	later.CountKey = countKeyOf("a1", "2026-11")
	later.FreeMoney.PeriodID = "2026-11"
	later.FreeMoney.PersonCounterKey = freePersonKey("u1", "2026-11")
	later.FreeMoney.GlobalCounterKey = freeGlobalKey("2026-11")
	later.MoneyCounterKeys = []*record.Key{later.FreeMoney.PersonCounterKey, later.FreeMoney.GlobalCounterKey}
	later.Free = old.Free
	later.Weight = 4
	if got := f.admit(later); !got.Admitted || got.Counted || got.Used != 3 || got.Limit != 5 {
		t.Fatalf("heavier followup: %+v", got)
	}
	if month := freeMonth(f, freePersonKey("u1", "2026-11")); month.OutstandingMicroEUR != 40 {
		t.Fatalf("whole call not reserved: %+v", month)
	}
	if count, _ := f.count("a1", "2026-11"); count.Used != 3 || count.Questions != 0 {
		t.Fatalf("delta count: %+v", count)
	}
}

func TestFreeMoneySettlementRetryUsesOnlyCommittedBreachResult(t *testing.T) {
	f := newFixture(t)
	seedFreeSettings(f, 100, 50, 100)
	f.admit(freeMoneyRequest("u1", "q", "call", 50))
	baseRun := f.s.run
	attempts := 0
	f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
		attempts++
		if attempts == 1 {
			abort := errors.New("synthetic retry")
			err := f.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if err := worker(ctx, lowerFirstAttemptBoundTx{ReadwriteTransaction: tx}); err != nil {
					return err
				}
				return abort // writes and captured breach are rolled back
			})
			if !errors.Is(err, abort) {
				return err
			}
			return baseRun(ctx, worker)
		}
		return baseRun(ctx, worker)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: "call", FinalKnown: true, FinalCostMicroEUR: 30}); err != nil {
		t.Fatalf("aborted breach leaked through retry: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("unexpected run count %d", attempts)
	}
	for _, key := range []*record.Key{freePersonKey("u1", "2026-10"), freeGlobalKey("2026-10")} {
		if month := freeMonth(f, key); month.Frozen || month.SettledMicroEUR != 30 || month.OutstandingMicroEUR != 0 {
			t.Fatalf("committed result %+v", month)
		}
	}
}
