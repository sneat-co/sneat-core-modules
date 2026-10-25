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

func moneyFenceKey() *record.Key { return dbo4aicloud.InfrastructureKey("testMoneyFences", "a1") }
func moneyMonthKey(period string) *record.Key {
	return record.NewKeyWithParentAndID(moneyFenceKey(), "months", period)
}

func fakePreparedRef(model string) aicloud.PreparedCallRef {
	return aicloud.PreparedCallRef{
		Version: 1, ProviderID: "fake", ModelID: model, Protocol: "chat-completions",
		BodySHA256:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OutputTokenField: "max_tokens", MaxOutputTokens: 100, WireRevision: 1,
	}
}

func paidRequest(user, key, callID string, maximum int64) aicloud.AdmitRequest {
	r := admitReq(user, key)
	r.CallID, r.RequireMoney = callID, true
	prepared := fakePreparedRef("model")
	r.Prepared = &prepared
	r.MoneyCounterKeys = []*record.Key{moneyMonthKey(r.PeriodID)}
	r.PaidMoney = &aicloud.PaidMoneyRequest{Mode: "fake", ModelID: "model", BoundID: "bound-v1", FenceKey: moneyFenceKey(), CounterKey: moneyMonthKey(r.PeriodID), BasisRevision: 1, MaxMicroEUR: maximum, Proven: true, Prepared: prepared}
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
	first.Prepared = nil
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

func TestPaidOldGenerationSettlesToOriginalMonthAfterUUIDReuse(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 1000, 0, 0)
	seedPaidMonth(f, "2026-11", 1000, 0, 0)
	old := paidRequest("u1", "same-uuid", "old-paid-call", 100)
	old.MaxChatCalls = 1
	old.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	oldResult := f.admit(old)
	newCall := inNovember(paidRequest("u1", "same-uuid", "new-paid-call", 100))
	newCall.MaxChatCalls = 1
	newCall.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	newCall.MoneyCounterKeys = []*record.Key{moneyMonthKey("2026-11")}
	newCall.PaidMoney.CounterKey = moneyMonthKey("2026-11")
	newResult := f.admit(newCall)
	if !newResult.Counted || oldResult.GenerationID == newResult.GenerationID {
		t.Fatalf("not a new generation: %+v %+v", oldResult, newResult)
	}
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: oldResult.CallID, FinalKnown: true, FinalCostMicroEUR: 60}); err != nil {
		t.Fatal(err)
	}
	if oct := paidMonth(f, "2026-10"); oct.SettledMicroEUR != 60 || oct.OutstandingMicroEUR != 0 {
		t.Fatalf("old liability moved: %+v", oct)
	}
	if nov := paidMonth(f, "2026-11"); nov.SettledMicroEUR != 0 || nov.OutstandingMicroEUR != 100 {
		t.Fatalf("new generation changed: %+v", nov)
	}
	if call, _ := f.call(oldResult.CallID); call.GenerationID != oldResult.GenerationID || call.AdmissionPeriodID != "2026-10" {
		t.Fatalf("old identity changed: %+v", call)
	}
}

func TestPaidGiveBackDoesNotReleaseUnprovenMoney(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	req := paidRequest("u1", "k1", "paid-give-back", 100)
	result := f.admit(req)
	if err := f.s.GiveBack(f.ctx, giveBackReq(req, result)); err != nil {
		t.Fatal(err)
	}
	if count, _ := f.count("a1", "2026-10"); count.Used != 0 || count.Questions != 0 {
		t.Fatalf("count not given back: %+v", count)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 100 || month.SettledMicroEUR != 0 {
		t.Fatalf("money released without bill proof: %+v", month)
	}
	if call, _ := f.call(result.CallID); !call.GivenBack || call.PaidMoney.State != "reserved" {
		t.Fatalf("call changed money state: %+v", call)
	}
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: result.CallID, FinalKnown: true, FinalCostMicroEUR: 40}); err != nil {
		t.Fatal(err)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 0 || month.SettledMicroEUR != 40 {
		t.Fatalf("authoritative later bill not recorded: %+v", month)
	}
}

func TestPaidRequestRejectsMalformedCounterReferences(t *testing.T) {
	bad := record.NewKeyWithID("bad", 42)
	for name, mutate := range map[string]func(*aicloud.AdmitRequest){
		"money without required guard": func(r *aicloud.AdmitRequest) { r.RequireMoney = false },
		"invalid month key":            func(r *aicloud.AdmitRequest) { r.PaidMoney.CounterKey = bad },
		"invalid reference key":        func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[0] = bad },
		"different reference key":      func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys[0] = moneyMonthKey("2026-11") },
		"invalid fence key":            func(r *aicloud.AdmitRequest) { r.PaidMoney.FenceKey = bad },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedPaidMonth(f, "2026-10", 200, 0, 0)
			req := paidRequest("u1", "k1", "malformed", 20)
			mutate(&req)
			if res, err := f.s.Admit(f.ctx, req); err == nil || res.Admitted {
				t.Fatalf("malformed reference admitted: %+v, %v", res, err)
			}
			if got := paidMonth(f, "2026-10"); got.OutstandingMicroEUR != 0 {
				t.Fatalf("malformed reference changed money: %+v", got)
			}
		})
	}
}

func TestPaidBasisReadFaultsLeaveAllCountersUntouched(t *testing.T) {
	boom := errors.New("basis read failed")
	for _, collection := range []string{"testMoneyFences", "months"} {
		t.Run(collection, func(t *testing.T) {
			f := newFixture(t)
			seedPaidMonth(f, "2026-10", 200, 0, 0)
			f.faulty(func(k *record.Key) error {
				if k.Collection() == collection {
					return boom
				}
				return nil
			}, func(*record.Key) error { return nil })
			if res, err := f.s.Admit(f.ctx, paidRequest("u1", "k1", "read-fault", 20)); !errors.Is(err, boom) || res.Admitted {
				t.Fatalf("read failure admitted: %+v, %v", res, err)
			}
			if got := paidMonth(f, "2026-10"); got.OutstandingMicroEUR != 0 {
				t.Fatalf("read fault changed money: %+v", got)
			}
			if _, found := f.count("a1", "2026-10"); found {
				t.Fatal("read fault changed count")
			}
		})
	}
}

func TestPaidSettlementRejectsMissingInconsistentOrUnwritableState(t *testing.T) {
	for name, prepare := range map[string]func(*fixture) aicloud.PaidMoneySettlement{
		"empty call ID": func(*fixture) aicloud.PaidMoneySettlement { return aicloud.PaidMoneySettlement{FinalKnown: true} },
		"negative bill": func(*fixture) aicloud.PaidMoneySettlement {
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: -1}
		},
		"missing call": func(*fixture) aicloud.PaidMoneySettlement {
			return aicloud.PaidMoneySettlement{CallID: "missing", FinalKnown: true}
		},
		"call read fault": func(f *fixture) aicloud.PaidMoneySettlement {
			f.faulty(func(k *record.Key) error {
				if k.Collection() == dbo4aicloud.QuestionCallCollection {
					return errors.New("call read")
				}
				return nil
			}, func(*record.Key) error { return nil })
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true}
		},
		"month read fault": func(f *fixture) aicloud.PaidMoneySettlement {
			f.faulty(func(k *record.Key) error {
				if k.Collection() == "months" {
					return errors.New("month read")
				}
				return nil
			}, func(*record.Key) error { return nil })
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true}
		},
		"month write fault": func(f *fixture) aicloud.PaidMoneySettlement {
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == "months" {
					return errors.New("month write")
				}
				return nil
			})
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 10}
		},
		"call write fault": func(f *fixture) aicloud.PaidMoneySettlement {
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == dbo4aicloud.QuestionCallCollection {
					return errors.New("call write")
				}
				return nil
			})
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true, FinalCostMicroEUR: 10}
		},
		"missing month": func(f *fixture) aicloud.PaidMoneySettlement {
			if err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Delete(ctx, moneyMonthKey("2026-10"))
			}); err != nil {
				f.t.Fatal(err)
			}
			return aicloud.PaidMoneySettlement{CallID: "first", FinalKnown: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedPaidMonth(f, "2026-10", 200, 0, 0)
			f.admit(paidRequest("u1", "k1", "first", 100))
			settle := prepare(f)
			if err := f.s.SettlePaidMoney(f.ctx, settle); err == nil {
				t.Fatal("bad settlement accepted")
			}
			if name != "missing month" {
				if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 100 || month.SettledMicroEUR != 0 {
					t.Fatalf("bad settlement altered money: %+v", month)
				}
			}
		})
	}
}

func TestPaidReplayIntentRejectsLegacyUpgradeAndMalformedFence(t *testing.T) {
	req := paidRequest("u1", "k1", "call", 10)
	legacy := &dbo4aicloud.QuestionCallDbo{}
	if same, err := samePaidIntent(legacy, req); err != nil || same {
		t.Fatalf("legacy call upgraded: %v, %v", same, err)
	}
	stored := &dbo4aicloud.QuestionCallDbo{Intent: dbo4aicloud.AdmissionIntent{MoneyRequired: true}, PaidMoney: &dbo4aicloud.CallPaidMoney{}}
	req.PaidMoney.FenceKey = record.NewKeyWithID("bad", 42)
	if same, err := samePaidIntent(stored, req); err == nil || same {
		t.Fatalf("malformed fence accepted: %v, %v", same, err)
	}
	if same, err := sameAdmissionIntent(stored, req); err == nil || same {
		t.Fatalf("malformed fence passed admission comparison: %v, %v", same, err)
	}
}

func TestPaidCallConstructionAndValidationFailClosed(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	req := paidRequest("u1", "k1", "valid-call", 20)
	q := newQuestionRecord(req.Product, req.UserID, req.Key)
	day := newDayRecord(req.Product, req.UserID, dayKey(req.Now))
	missing := req
	missing.PaidMoney = nil
	if _, err := admissionCall(missing, q, 1, req.CountKey, day.Key(), req.Weight, true); !errors.Is(err, aicloud.ErrPaidBasisUnresolved) {
		t.Fatalf("missing money intent: %v", err)
	}
	badFence := req
	badCopy := *req.PaidMoney
	badCopy.FenceKey = record.NewKeyWithID("bad", 42)
	badFence.PaidMoney = &badCopy
	if _, err := admissionCall(badFence, q, 1, req.CountKey, day.Key(), req.Weight, true); err == nil {
		t.Fatal("invalid fence path accepted")
	}
	f.admit(req)
	stored, found := f.call("valid-call")
	if !found {
		t.Fatal("admission record missing")
	}
	for name, mutate := range map[string]func(*dbo4aicloud.QuestionCallDbo){
		"paid state missing": func(c *dbo4aicloud.QuestionCallDbo) { c.Intent.MoneyRequired = false },
		"fence segment malformed": func(c *dbo4aicloud.QuestionCallDbo) {
			c.PaidMoney.Fence = []dbo4aicloud.CounterSegment{{Collection: "", ID: "payer"}}
		},
		"reservation absent": func(c *dbo4aicloud.QuestionCallDbo) { c.PaidMoney = nil },
	} {
		t.Run(name, func(t *testing.T) {
			copy := *stored
			money := *stored.PaidMoney
			copy.PaidMoney = &money
			mutate(&copy)
			if err := copy.Validate(); err == nil {
				t.Fatal("malformed paid call accepted")
			}
		})
	}
}

func TestPaidLaterCallsCannotBypassExhaustedRoom(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	first := paidRequest("u1", "k1", "first", 100)
	first.Kind = aicloud.CallDecision
	first.Prepared = nil
	f.admit(first)
	for _, tc := range []struct {
		name   string
		weight int64
	}{{"lighter", 1}, {"heavier", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			later := paidRequest("u1", "k1", tc.name, 1)
			later.Weight = tc.weight
			if res := f.admit(later); res.Admitted || res.Refusal != aicloud.ReasonMonthly {
				t.Fatalf("later call escaped money cap: %+v", res)
			}
			if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 100 {
				t.Fatalf("refusal changed money: %+v", month)
			}
			if call, found := f.call(tc.name); found {
				t.Fatalf("refused call persisted: %+v", call)
			}
		})
	}
	if count, _ := f.count("a1", "2026-10"); count.Used != 1 || count.Questions != 1 {
		t.Fatalf("refused calls changed count: %+v", count)
	}
	if question, _ := f.question("u1", "k1"); question.Weight != 1 || question.ChatCalls != 0 {
		t.Fatalf("refused calls changed question: %+v", question)
	}
}

func TestPaidHeavierMoneyWriteFaultRollsBackDelta(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 1000, 0, 0)
	first := paidRequest("u1", "k1", "first", 100)
	first.Kind = aicloud.CallDecision
	first.Prepared = nil
	f.admit(first)
	boom := errors.New("money write failed")
	f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
		if k.Collection() == "months" {
			return boom
		}
		return nil
	})
	later := paidRequest("u1", "k1", "heavier", 100)
	later.Weight = 4
	if res, err := f.s.Admit(f.ctx, later); !errors.Is(err, boom) || res.Admitted {
		t.Fatalf("heavier write fault: %+v, %v", res, err)
	}
	if count, _ := f.count("a1", "2026-10"); count.Used != 1 {
		t.Fatalf("count delta committed: %+v", count)
	}
	if question, _ := f.question("u1", "k1"); question.Weight != 1 || question.ChatCalls != 0 {
		t.Fatalf("question delta committed: %+v", question)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 100 {
		t.Fatalf("money changed: %+v", month)
	}
}
