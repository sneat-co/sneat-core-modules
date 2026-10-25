// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

var qNow = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

// countKeyOf is where the tests keep an account's count: a nested key, as a host
// that keeps it under the account's own space would build it.
func countKeyOf(account, period string) *record.Key {
	return record.NewKeyWithParentAndID(dbo4aicloud.InfrastructureKey("testAccounts", account), "usage", period)
}

// admitReq is an admission with generous limits; tests change what they test.
func admitReq(user, key string) aicloud.AdmitRequest {
	return aicloud.AdmitRequest{
		Product: "p", UserID: user, Key: key, Kind: aicloud.CallChat,
		AccountID: "a1", CountKey: countKeyOf("a1", "2026-10"), PeriodID: "2026-10",
		CountKeyForPeriod: func(period string) *record.Key { return countKeyOf("a1", period) },
		ResetsAt:          time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		Limit:             100, DailyLimit: 100, Weight: 1,
		MaxChatCalls: 3, MaxDecisionCalls: 2, Window: 10 * time.Minute,
		Enforce: true, Now: qNow,
	}
}

func TestQuestionStore_laterHeavierCallCountsOnlyTheDifference(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.Kind = aicloud.CallDecision
	f.admit(first)
	later := admitReq("u1", "k1")
	later.Weight = 4
	res := f.admit(later)
	if !res.Admitted || res.Counted || !res.UsedKnown || res.Used != 4 {
		t.Fatalf("heavier call = %+v", res)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 4 || c.Questions != 1 || c.ByMember["u1"] != 4 {
		t.Errorf("count = %+v", c)
	}
	if q, _ := f.question("u1", "k1"); q.Weight != 4 || q.ChatCalls != 1 || q.DecisionCalls != 1 {
		t.Errorf("question = %+v", q)
	}
	lighter := admitReq("u1", "k1")
	if res = f.admit(lighter); !res.Admitted || res.Counted || res.Used != 4 {
		t.Errorf("lighter call = %+v", res)
	}
}

func TestQuestionStore_laterHeavierCallRefusedWhenDifferenceExceedsWhatIsLeft(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.Kind, first.Limit = aicloud.CallDecision, 2
	f.admit(first)
	later := admitReq("u1", "k1")
	later.Weight, later.Limit = 4, 2
	res := f.admit(later)
	if res.Admitted || res.Refusal != aicloud.ReasonMonthly || res.Used != 1 || res.Limit != 2 {
		t.Fatalf("heavier call = %+v", res)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.Questions != 1 {
		t.Errorf("count changed on refusal: %+v", c)
	}
	if q, _ := f.question("u1", "k1"); q.Weight != 1 || q.ChatCalls != 0 {
		t.Errorf("question changed on refusal: %+v", q)
	}
	if res = f.admit(admitReq("u1", "k1")); !res.Admitted {
		t.Errorf("a lighter model remains available: %+v", res)
	}
}

func TestQuestionStore_laterHeavierCallChargesAdmissionMonth(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.Kind = aicloud.CallDecision
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(first)
	later := inNovember(admitReq("u1", "k1"))
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	later.Weight = 4
	if res := f.admit(later); !res.Admitted || res.Counted || res.Used != 3 || res.AdmissionPeriodID != "2026-11" {
		t.Fatalf("heavier across month = %+v", res)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.Questions != 1 {
		t.Errorf("original month = %+v", c)
	}
	if c, found := f.count("a1", "2026-11"); !found || c.Used != 3 || c.Questions != 0 {
		t.Errorf("the admission month gets only the delta: %+v", c)
	}
}

func TestQuestionStore_crossMonthHeavierRefusesAgainstAdmissionMonth(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.Kind = aicloud.CallDecision
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(first)
	later := inNovember(admitReq("u1", "k1"))
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	later.Weight, later.Limit = 4, 3
	f.seed(later.CountKey, &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: later.PeriodID, Used: 1, Questions: 1, ResetsAt: later.ResetsAt})
	if got := f.admit(later); got.Admitted || got.Refusal != aicloud.ReasonMonthly || got.Used != 1 || got.Limit != 3 {
		t.Fatalf("refusal must use November: %+v", got)
	}
	if oct, _ := f.count("a1", "2026-10"); oct.Used != 1 || oct.Questions != 1 {
		t.Fatalf("October changed: %+v", oct)
	}
	if nov, _ := f.count("a1", "2026-11"); nov.Used != 1 || nov.Questions != 1 {
		t.Fatalf("November changed: %+v", nov)
	}
	if q, _ := f.question("u1", "k1"); q.Weight != 1 || q.ChatCalls != 0 {
		t.Fatalf("question changed: %+v", q)
	}
}

func TestQuestionStore_crossMonthFreeDeltaUsesLaterAllowance(t *testing.T) {
	f := newFixture(t)
	first := freeReq("u1", "k1", 5, 2)
	first.Kind = aicloud.CallDecision
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(first)
	later := inNovember(freeReq("u1", "k1", 5, 2))
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	later.Weight = 3 // positive difference 2 fits the later allowance
	if got := f.admit(later); !got.Admitted || got.Limit != 2 || got.Used != 2 {
		t.Fatalf("later allowance = %+v", got)
	}
	if oct, _ := f.count("a1", "2026-10"); oct.Used != 1 || oct.Questions != 1 {
		t.Fatalf("October = %+v", oct)
	}
	if nov, _ := f.count("a1", "2026-11"); nov.Used != 2 || nov.Questions != 0 {
		t.Fatalf("November = %+v", nov)
	}
}

func TestQuestionStore_laterHeavierCallFailsClosedIfAdmissionCountCannotBeRead(t *testing.T) {
	boom := errors.New("read failed")
	for name, mutate := range map[string]func(*fixture, *aicloud.AdmitRequest){
		"count for another period": func(f *fixture, r *aicloud.AdmitRequest) {
			f.seed(r.CountKey, &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-09", Used: 1, Questions: 1, ResetsAt: r.ResetsAt})
		},
		"read error": func(f *fixture, _ *aicloud.AdmitRequest) {
			f.faulty(func(k *record.Key) error {
				if k.Collection() == "usage" && k.ID == "2026-11" {
					return boom
				}
				return nil
			}, func(*record.Key) error { return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			first := admitReq("u1", "k1")
			first.Kind = aicloud.CallDecision
			first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
			f.admit(first)
			later := inNovember(admitReq("u1", "k1"))
			later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
			later.Weight = 4
			mutate(f, &later)
			if res, err := f.s.Admit(f.ctx, later); err == nil || res.Admitted {
				t.Fatalf("an unreadable admission count must fail closed: %+v, %v", res, err)
			}
			if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
				t.Errorf("original count changed: %+v", c)
			}
		})
	}
}

func TestQuestionStore_laterHeavierCallFailsClosedOnStoreOrOverflow(t *testing.T) {
	boom := errors.New("write failed")
	for _, collection := range []string{dbo4aicloud.QuestionCollection, "usage"} {
		t.Run("writing "+collection, func(t *testing.T) {
			f := newFixture(t)
			f.admit(admitReq("u1", "k1"))
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == collection {
					return boom
				}
				return nil
			})
			later := admitReq("u1", "k1")
			later.Weight = 4
			if _, err := f.s.Admit(f.ctx, later); !errors.Is(err, boom) {
				t.Fatalf("write error = %v", err)
			}
			if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
				t.Errorf("count changed: %+v", c)
			}
		})
	}
	t.Run("overflow is rejected", func(t *testing.T) {
		f := newFixture(t)
		first := admitReq("u1", "k1")
		first.Enforce = false
		f.admit(first)
		another := admitReq("u1", "k2")
		another.Enforce = false
		f.admit(another)
		later := first
		later.Weight = math.MaxInt64
		if _, err := f.s.Admit(f.ctx, later); err == nil {
			t.Fatal("a weighted count must not overflow")
		}
		if c, _ := f.count("a1", "2026-10"); c.Used != 2 {
			t.Errorf("overflow changed the count: %+v", c)
		}
	})
}

func TestQuestionStore_laterHeavierFreeCallNeedsAReadableFirstMonth(t *testing.T) {
	f := newFixture(t)
	first := freeReq("u1", "k1", 5, 2)
	f.admit(first)
	boom := errors.New("person read failed")
	f.faulty(func(k *record.Key) error {
		if k.Collection() == dbo4aicloud.QuestionPersonCollection {
			return boom
		}
		return nil
	}, func(*record.Key) error { return nil })
	later := first
	later.Weight = 4
	if _, err := f.s.Admit(f.ctx, later); !errors.Is(err, boom) {
		t.Fatalf("first-month read error = %v", err)
	}
}

func TestQuestionStore_laterHeavierFreeCallUsesTheFirstMonthAndRepairsAbsentMemberMap(t *testing.T) {
	f := newFixture(t)
	first := freeReq("u1", "k1", 5, 2)
	first.Kind = aicloud.CallDecision
	f.admit(first)
	// Older valid counts can lack byMember. Charging the difference must create it.
	f.seed(first.CountKey, &dbo4aicloud.QuestionCountDbo{
		V: dbo4aicloud.CountVersion, PeriodID: first.PeriodID, Used: 1, Questions: 1, ResetsAt: first.ResetsAt,
	})
	later := freeReq("u1", "k1", 5, 2)
	later.Weight = 4
	if res := f.admit(later); !res.Admitted || res.Limit != 5 || res.Used != 4 {
		t.Fatalf("heavier free call = %+v", res)
	}
	if c, _ := f.count("a1", "2026-10"); c.Questions != 1 || c.ByMember["u1"] != 4 {
		t.Errorf("count = %+v", c)
	}
}

func giveBackReq(r aicloud.AdmitRequest, res aicloud.AdmitResult) aicloud.GiveBackRequest {
	return aicloud.GiveBackRequest{
		CallID:  res.CallID,
		Product: r.Product, UserID: r.UserID, Key: r.Key, AccountID: r.AccountID, CountKey: r.CountKey,
		PeriodID: r.PeriodID, ResetsAt: r.ResetsAt, Generation: res.Generation, Now: r.Now,
	}
}

type fixture struct {
	t   *testing.T
	ctx context.Context
	db  dal.DB
	s   *QuestionStore
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	return &fixture{t: t, ctx: ctx, db: db, s: NewQuestionStore(nil)}
}

func (f *fixture) admit(r aicloud.AdmitRequest) aicloud.AdmitResult {
	f.t.Helper()
	res, err := f.s.Admit(f.ctx, r)
	if err != nil {
		f.t.Fatalf("Admit: %v", err)
	}
	return res
}

func (f *fixture) count(account, period string) (*dbo4aicloud.QuestionCountDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionCountDbo{}
	return d, f.get(countKeyOf(account, period), d)
}

func (f *fixture) question(user, key string) (*dbo4aicloud.QuestionDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionDbo{}
	return d, f.get(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", user, key)), d)
}

func (f *fixture) call(id string) (*dbo4aicloud.QuestionCallDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionCallDbo{}
	return d, f.get(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCallCollection, id), d)
}

func TestQuestionStore_UUIDBindingAndGenerationReuse(t *testing.T) {
	f := newFixture(t)
	key := "i-11111111-1111-4111-8111-111111111111"
	first := admitReq("u1", key)
	firstResult := f.admit(first)
	changed := first
	changed.Product, changed.AccountID, changed.CountKey = "other", "a2", countKeyOf("a2", first.PeriodID)
	if got := f.admit(changed); got.Admitted || got.Refusal != aicloud.ReasonQuestionContextChanged {
		t.Fatalf("live UUID rebound: %+v", got)
	}
	if _, found := f.count("a2", first.PeriodID); found {
		t.Fatal("changed context charged another payer")
	}
	if q, _ := f.question("u1", key); q.Product != "p" || q.AccountID != "a1" {
		t.Fatalf("binding changed: %+v", q)
	}
	otherUser := admitReq("u2", key)
	if got := f.admit(otherUser); !got.Admitted || !got.Counted {
		t.Fatalf("another user must have an independent key: %+v", got)
	}
	changed.Now = first.Now.Add(first.Window + time.Microsecond)
	if got := f.admit(changed); !got.Admitted || !got.Counted || got.Generation != 2 || got.GenerationID == firstResult.GenerationID {
		t.Fatalf("bounded generation did not rebind after expiry: %+v", got)
	}
	if prior, found := f.call(firstResult.CallID); !found || prior.GenerationID != firstResult.GenerationID || prior.AccountID != "a1" {
		t.Fatalf("old admission mutated: %+v", prior)
	}
}

func TestQuestionStore_crossMonthAdmissionReferencesSurviveReuseAndLateRelease(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "i-11111111-1111-4111-8111-111111111112")
	first.Now = time.Date(2026, 10, 31, 23, 59, 59, 0, time.UTC)
	old := f.admit(first)
	newReq := inNovember(first)
	newReq.Now = time.Date(2026, 11, 1, 0, 11, 0, 0, time.UTC)
	newGen := f.admit(newReq)
	if newGen.Generation != 2 || newGen.GenerationID == old.GenerationID {
		t.Fatalf("generation = %+v", newGen)
	}
	call, found := f.call(old.CallID)
	if !found || call.AdmissionPeriodID != "2026-10" || call.QuestionAdded != true || call.CountCounter[len(call.CountCounter)-1].ID != "2026-10" || len(call.DayCounter) == 0 {
		t.Fatalf("old call admission reference = %+v", call)
	}
	late := giveBackReq(first, old)
	late.CountKey, late.PeriodID, late.ResetsAt = newReq.CountKey, first.PeriodID, newReq.ResetsAt // untrusted completion-time refs cannot redirect release
	late.Now = newReq.Now
	if err := f.s.GiveBack(f.ctx, late); err != nil {
		t.Fatal(err)
	}
	if err := f.s.GiveBack(f.ctx, late); err != nil {
		t.Fatal(err)
	}
	if oct, _ := f.count("a1", "2026-10"); oct.Used != 0 || oct.Questions != 0 {
		t.Fatalf("old count = %+v", oct)
	}
	if nov, _ := f.count("a1", "2026-11"); nov.Used != 1 || nov.Questions != 1 {
		t.Fatalf("new count changed = %+v", nov)
	}
	if q, _ := f.question("u1", first.Key); q.Generation != 2 || q.GivenBack {
		t.Fatalf("new generation changed = %+v", q)
	}
}

func TestQuestionStore_callIDIsIdempotentAndCannotCrossIdentity(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.CallID = "stable-call"
	r.MoneyCounterKeys = []*record.Key{countKeyOf("money", r.PeriodID)}
	first := f.admit(r)
	if again := f.admit(r); !again.Admitted || again.CallID != first.CallID || again.Generation != first.Generation || !again.UsedKnown || again.Used != 1 || again.DayUsed != 1 {
		t.Fatalf("call replay = %+v", again)
	}
	if c, _ := f.count("a1", r.PeriodID); c.Used != 1 || c.Questions != 1 {
		t.Fatalf("replay counted twice: %+v", c)
	}
	if call, found := f.call(r.CallID); !found || len(call.MoneyCounters) != 1 || call.MoneyCounters[0].Segments[len(call.MoneyCounters[0].Segments)-1].ID != r.PeriodID {
		t.Fatalf("money reference = %+v", call)
	}
	other := r
	other.UserID = "u2"
	if _, err := f.s.Admit(f.ctx, other); err == nil {
		t.Fatal("cross-user call ID collision admitted")
	}
	if err := f.s.GiveBack(f.ctx, giveBackReq(r, first)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("released call ID was readmitted")
	}
}

func TestQuestionStore_callIDRejectsAlteredAdmissionIntent(t *testing.T) {
	base := admitReq("u1", "k1")
	base.CallID = "stable-intent"
	base.MoneyCounterKeys = []*record.Key{countKeyOf("money", base.PeriodID)}
	for _, tc := range []struct {
		name   string
		change func(*aicloud.AdmitRequest)
	}{
		{"kind", func(r *aicloud.AdmitRequest) { r.Kind = aicloud.CallDecision }},
		{"weight", func(r *aicloud.AdmitRequest) { r.Weight = 4 }},
		{"count path", func(r *aicloud.AdmitRequest) { r.CountKey = countKeyOf("other", r.PeriodID) }},
		{"money path", func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys = []*record.Key{countKeyOf("another", r.PeriodID)} }},
		{"money paths omitted", func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys = nil }},
		{"missing count path", func(r *aicloud.AdmitRequest) { r.CountKey = nil }},
		{"missing money path", func(r *aicloud.AdmitRequest) { r.MoneyCounterKeys = []*record.Key{nil} }},
		{"limit", func(r *aicloud.AdmitRequest) { r.Limit = 1 }},
		{"call bound", func(r *aicloud.AdmitRequest) { r.MaxChatCalls++ }},
		{"admission instant", func(r *aicloud.AdmitRequest) { r.Now = r.Now.Add(time.Minute) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			first := f.admit(base)
			if same := f.admit(base); !same.Admitted || same.CallID != first.CallID || same.GenerationID != first.GenerationID {
				t.Fatalf("identical replay = %+v", same)
			}
			changed := base
			tc.change(&changed)
			if res, err := f.s.Admit(f.ctx, changed); err == nil || res.Admitted {
				t.Fatalf("altered replay = %+v, %v", res, err)
			}
			if c, _ := f.count("a1", base.PeriodID); c.Used != 1 || c.Questions != 1 {
				t.Fatalf("altered replay changed count: %+v", c)
			}
			if call, _ := f.call(base.CallID); call.GenerationID != first.GenerationID || call.Intent.Weight != 1 || len(call.MoneyCounters) != 1 {
				t.Fatalf("altered replay changed call: %+v", call)
			}
		})
	}
}

func TestQuestionStore_callIDCannotReplayAcrossGeneration(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.CallID, first.MaxChatCalls = "old-call", 1
	f.admit(first)
	next := first
	next.CallID = "new-call"
	if res := f.admit(next); !res.Counted || res.Generation != 2 {
		t.Fatalf("second generation = %+v", res)
	}
	if res, err := f.s.Admit(f.ctx, first); err == nil || res.Admitted {
		t.Fatalf("old call replay after new generation = %+v, %v", res, err)
	}
	if c, _ := f.count("a1", first.PeriodID); c.Used != 2 || c.Questions != 2 {
		t.Fatalf("generation replay changed count: %+v", c)
	}
}

func TestQuestionStore_callIDReplayNeedsReadableGeneration(t *testing.T) {
	f := newFixture(t)
	req := admitReq("u1", "k1")
	req.CallID = "stable-call"
	f.admit(req)
	boom := errors.New("question history unreadable")
	f.faulty(func(k *record.Key) error {
		if k.Collection() == dbo4aicloud.QuestionCollection {
			return boom
		}
		return nil
	}, func(*record.Key) error { return nil })
	if res, err := f.s.Admit(f.ctx, req); res.Admitted || !errors.Is(err, boom) {
		t.Fatalf("replay with unreadable generation = %+v, %v", res, err)
	}
}

func TestQuestionStore_contextCheckRespectsLiveGeneration(t *testing.T) {
	f := newFixture(t)
	req := admitReq("u1", "k1")
	changed := req
	changed.AccountID = "team-1"
	check := func(r aicloud.AdmitRequest, want bool) {
		t.Helper()
		got, err := f.s.ContextChanged(f.ctx, r)
		if err != nil || got != want {
			t.Fatalf("ContextChanged = %v, %v; want %v", got, err, want)
		}
	}
	check(changed, false) // no generation yet
	f.admit(req)
	check(req, false)
	check(changed, true)
	product := req
	product.Key = "i-123e4567-e89b-12d3-a456-426614174000"
	firstUUID := req
	firstUUID.Key = product.Key
	f.admit(firstUUID)
	product.Product = "another"
	check(product, true)
	changed.MaxChatCalls = 1 // the admitted chat has used this generation's cap
	check(changed, false)
	changed = req
	changed.AccountID = "team-1"
	changed.Now = req.Now.Add(req.Window + time.Second)
	check(changed, false)
}

func TestQuestionStore_contextCheckFailsClosedOnUnreadableOrInvalidHistory(t *testing.T) {
	boom := errors.New("question read failed")
	f := newFixture(t)
	req := admitReq("u1", "k1")
	f.s.read = func(context.Context, record.Record) error { return boom }
	if changed, err := f.s.ContextChanged(f.ctx, req); changed || !errors.Is(err, boom) {
		t.Fatalf("unreadable question = %v, %v", changed, err)
	}
	f = newFixture(t)
	f.s.read = func(_ context.Context, rec record.Record) error {
		*rec.Data().(*dbo4aicloud.QuestionDbo) = dbo4aicloud.QuestionDbo{V: 0}
		return nil
	}
	if changed, err := f.s.ContextChanged(f.ctx, req); changed || err == nil {
		t.Fatalf("invalid question = %v, %v", changed, err)
	}
}

func TestQuestionStore_missingOrUnreadableCallHistoryFailsClosed(t *testing.T) {
	boom := errors.New("call record unavailable")
	for _, heavier := range []bool{false, true} {
		t.Run(fmt.Sprint("heavier=", heavier), func(t *testing.T) {
			f := newFixture(t)
			first := admitReq("u1", "k1")
			admitted := f.admit(first)
			later := admitReq("u1", "k1")
			if heavier {
				later.Weight = 2
			}
			f.faulty(func(k *record.Key) error {
				if k.Collection() == dbo4aicloud.QuestionCallCollection && k.ID == admitted.CallID {
					return boom
				}
				return nil
			}, func(*record.Key) error { return nil })
			if _, err := f.s.Admit(f.ctx, later); !errors.Is(err, boom) {
				t.Fatalf("history read error = %v", err)
			}
			if c, _ := f.count("a1", first.PeriodID); c.Used != 1 {
				t.Fatalf("call admitted without history: %+v", c)
			}
		})
	}
	missing := newFixture(t)
	r := admitReq("u1", "k1")
	first := missing.admit(r)
	if err := missing.db.RunReadwriteTransaction(missing.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCallCollection, first.CallID))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := missing.s.Admit(missing.ctx, r); err == nil {
		t.Fatal("missing first call record allowed a later call")
	}
	historical := newFixture(t)
	historical.admit(r)
	q, _ := historical.question("u1", "k1")
	q.FirstCallID = "" // old valid question records did not have call references
	historical.seed(newQuestionRecord(r.Product, r.UserID, r.Key).Key(), q)
	if got := historical.admit(r); !got.Admitted || got.Counted {
		t.Fatalf("historical live question = %+v", got)
	}
}

func TestQuestionStore_unpersistableAdmissionReferenceFailsClosed(t *testing.T) {
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprint("later=", later), func(t *testing.T) {
			f := newFixture(t)
			r := admitReq("u1", "k1")
			if later {
				f.admit(r)
			}
			r.MoneyCounterKeys = []*record.Key{nil}
			if got, err := f.s.Admit(f.ctx, r); err == nil || got.Admitted {
				t.Fatalf("unpersistable money reference = %+v, %v", got, err)
			}
			if c, found := f.count("a1", r.PeriodID); later && (!found || c.Used != 1) || !later && found {
				t.Fatalf("count changed: %+v", c)
			}
		})
	}
}

func TestQuestionStore_rejectsCompletionMonthAsAdmissionMonth(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.Now = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("October counter accepted for a November admission")
	}
	if _, found := f.count("a1", "2026-10"); found {
		t.Fatal("mismatched period charged")
	}
}

func TestQuestionStore_callRecordWriteFailureRollsBackAdmission(t *testing.T) {
	boom := errors.New("call write failed")
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprint("later=", later), func(t *testing.T) {
			f := newFixture(t)
			r := admitReq("u1", "k1")
			firstCallID := ""
			if later {
				firstCallID = f.admit(r).CallID
			}
			f.faulty(func(*record.Key) error { return nil }, func(k *record.Key) error {
				if k.Collection() == dbo4aicloud.QuestionCallCollection && k.ID != firstCallID {
					return boom
				}
				return nil
			})
			if _, err := f.s.Admit(f.ctx, r); !errors.Is(err, boom) {
				t.Fatalf("call write error = %v", err)
			}
			if c, found := f.count("a1", r.PeriodID); later && (!found || c.Used != 1) || !later && found {
				t.Fatalf("rolled-back count = %+v", c)
			}
		})
	}
}

func (f *fixture) day(user, day string) (*dbo4aicloud.QuestionDayDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionDayDbo{}
	return d, f.get(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionDayCollection, dbo4aicloud.DocID("p", user, day)), d)
}

func (f *fixture) get(key *record.Key, data any) (found bool) {
	f.t.Helper()
	rec := record.NewRecordWithData(key, data)
	err := f.db.Get(f.ctx, rec)
	if record.IsNotFound(err) {
		return false
	}
	if err != nil {
		f.t.Fatalf("get %v: %v", key, err)
	}
	return true
}

func (f *fixture) person(user string) (*dbo4aicloud.QuestionPersonDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionPersonDbo{}
	return d, f.get(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionPersonCollection, dbo4aicloud.PersonDocID("p", user)), d)
}

// freeReq is an admission of a free person, whose limit is the first or the later number.
func freeReq(user, key string, first, later int64) aicloud.AdmitRequest {
	r := admitReq(user, key)
	r.Free = &aicloud.FreeAllowances{FirstMonth: first, LaterMonths: later}
	r.Limit = 1000 // not used for a free person: a test that used it would not see the free numbers
	return r
}

// inNovember moves an admission to the next calendar month.
func inNovember(r aicloud.AdmitRequest) aicloud.AdmitRequest {
	r.PeriodID, r.CountKey = "2026-11", countKeyOf(r.AccountID, "2026-11")
	r.ResetsAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r.Now = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	return r
}

// Damaged records cannot be written through the dbo types (their Validate refuses
// them), so a test that needs one writes the same fields through a type that does
// not validate.
type rawRecord struct {
	V         int       `json:"v" firestore:"v"`
	Product   string    `json:"product,omitempty" firestore:"product,omitempty"`
	UserID    string    `json:"userID,omitempty" firestore:"userID,omitempty"`
	Day       string    `json:"day,omitempty" firestore:"day,omitempty"`
	PeriodID  string    `json:"periodId,omitempty" firestore:"periodId,omitempty"`
	Used      int64     `json:"used" firestore:"used"`
	Questions int64     `json:"questions" firestore:"questions"`
	UpdatedAt time.Time `json:"updatedAt" firestore:"updatedAt"`
}

func (f *fixture) seed(key *record.Key, data any) {
	f.t.Helper()
	err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, data))
	})
	if err != nil {
		f.t.Fatalf("seed %v: %v", key, err)
	}
}

func TestQuestionStore_firstCallCountsTheQuestion(t *testing.T) {
	f := newFixture(t)
	res := f.admit(admitReq("u1", "k1"))
	if !res.Admitted || !res.Counted || res.Refusal != "" || res.Generation != 1 || !res.UsedKnown || res.Used != 1 || res.DayUsed != 1 {
		t.Fatalf("result = %+v", res)
	}
	c, ok := f.count("a1", "2026-10")
	if !ok || c.V != 1 || c.PeriodID != "2026-10" || c.Used != 1 || c.Questions != 1 || c.ByMember["u1"] != 1 || c.Capped ||
		!c.ResetsAt.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !c.UpdatedAt.Equal(qNow) {
		t.Errorf("count = %+v", c)
	}
	q, ok := f.question("u1", "k1")
	if !ok || q.V != 1 || q.Product != "p" || q.UserID != "u1" || q.AccountID != "a1" || q.PeriodID != "2026-10" || q.Weight != 1 ||
		q.Generation != 1 || q.ChatCalls != 1 || q.DecisionCalls != 0 || q.OpenCalls != 1 || q.GivenBack || !q.FirstAt.Equal(qNow) || !q.LastAt.Equal(qNow) {
		t.Errorf("question = %+v", q)
	}
	d, ok := f.day("u1", "2026-10-05")
	if !ok || d.Questions != 1 || d.Product != "p" || d.UserID != "u1" {
		t.Errorf("day = %+v", d)
	}
}

func TestQuestionStore_laterCallsOfAQuestionWriteOnlyTheQuestion(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	// Another person's question moves the account's count on, so a later call's
	// answer must report the count as it is now, not as it was.
	f.admit(admitReq("u2", "k9"))

	later := admitReq("u1", "k1")
	later.Now = qNow.Add(time.Minute)
	res := f.admit(later)
	if !res.Admitted || res.Counted || !res.UsedKnown || res.Used != 2 || res.Generation != 1 {
		t.Fatalf("result = %+v", res)
	}
	c, _ := f.count("a1", "2026-10")
	if c.Used != 2 || c.Questions != 2 {
		t.Errorf("a later call must not count: %+v", c)
	}
	if d, _ := f.day("u1", "2026-10-05"); d.Questions != 1 {
		t.Errorf("a later call must not count on the day: %+v", d)
	}
	q, _ := f.question("u1", "k1")
	if q.ChatCalls != 2 || q.OpenCalls != 2 || !q.LastAt.Equal(later.Now) || !q.FirstAt.Equal(qNow) {
		t.Errorf("question = %+v", q)
	}

	dec := admitReq("u1", "k1")
	dec.Kind = aicloud.CallDecision
	if res := f.admit(dec); !res.Admitted || res.Counted {
		t.Fatalf("a decision call of the same question: %+v", res)
	}
	if q, _ := f.question("u1", "k1"); q.ChatCalls != 2 || q.DecisionCalls != 1 || q.OpenCalls != 3 {
		t.Errorf("question = %+v", q)
	}
}

func TestQuestionStore_weightCountsEachQuestionForMore(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.Weight = 4
	if res := f.admit(r); res.Used != 4 {
		t.Fatalf("result = %+v", res)
	}
	c, _ := f.count("a1", "2026-10")
	if c.Used != 4 || c.Questions != 1 || c.ByMember["u1"] != 4 {
		t.Errorf("count = %+v", c)
	}
	// Four more would be 8 against a limit of 7: refused, and the count stands.
	r2 := admitReq("u1", "k2")
	r2.Weight, r2.Limit = 4, 7
	if res := f.admit(r2); res.Admitted || res.Refusal != aicloud.ReasonMonthly {
		t.Fatalf("result = %+v", res)
	}
}

func TestQuestionStore_aKeyStandsForABoundedNumberOfCalls(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	for i := 0; i < 3; i++ { // the cap is 3 chat calls
		if res := f.admit(r); res.Counted != (i == 0) {
			t.Fatalf("call %d: %+v", i+1, res)
		}
	}
	// The fourth call under the key starts, and counts, a new question.
	res := f.admit(r)
	if !res.Counted || res.Generation != 2 || res.Used != 2 {
		t.Fatalf("fourth call: %+v", res)
	}
	q, _ := f.question("u1", "k1")
	if q.Generation != 2 || q.ChatCalls != 1 || q.OpenCalls != 1 || !q.FirstAt.Equal(qNow) {
		t.Errorf("question = %+v", q)
	}

	// The decision cap is its own: two decision calls, the third starts a new question.
	d := admitReq("u1", "k2")
	d.Kind = aicloud.CallDecision
	counted := []bool{}
	for i := 0; i < 3; i++ {
		counted = append(counted, f.admit(d).Counted)
	}
	if fmt.Sprint(counted) != "[true false true]" {
		t.Errorf("decision calls counted: %v", counted)
	}
}

func TestQuestionStore_aKeyStandsForAShortTime(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	f.admit(r)
	r.Now = qNow.Add(10 * time.Minute) // exactly the window: still the same question
	if res := f.admit(r); res.Counted {
		t.Fatalf("at the end of the window: %+v", res)
	}
	r.Now = qNow.Add(10*time.Minute + time.Microsecond)
	if res := f.admit(r); !res.Counted || res.Generation != 2 {
		t.Fatalf("after the window: %+v", res)
	}
	if q, _ := f.question("u1", "k1"); !q.FirstAt.Equal(r.Now) {
		t.Errorf("the new question starts now: %+v", q)
	}
}

func TestQuestionStore_admissionTimeMatchesFirestorePrecision(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.CallID = "stable-call"
	r.Now = qNow.Add(123456789 * time.Nanosecond)
	if res := f.admit(r); !res.Admitted || res.Replayed {
		t.Fatalf("first admission: %+v", res)
	}
	call, found := f.call(r.CallID)
	if !found || !call.AdmittedAt.Equal(qNow.Add(123456*time.Microsecond)) {
		t.Fatalf("stored admission instant: %+v", call)
	}
	if res := f.admit(r); !res.Replayed {
		t.Fatalf("same request was not replayed: %+v", res)
	}
	r.Now = r.Now.Add(time.Microsecond)
	if _, err := f.s.Admit(f.ctx, r); err == nil {
		t.Fatal("changed admitted microsecond was replayed")
	}
}

func TestQuestionStore_aQuestionBelongsToTheAccountThatPaidForIt(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	other := admitReq("u1", "k1")
	other.AccountID, other.CountKey = "a2", countKeyOf("a2", "2026-10")
	if res := f.admit(other); res.Admitted || res.Refusal != aicloud.ReasonQuestionContextChanged {
		t.Fatalf("the live question refuses another account: %+v", res)
	}
	if c, ok := f.count("a2", "2026-10"); ok || c.Used != 0 {
		t.Errorf("a2 count = %+v", c)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Errorf("a1 count must stand: %+v", c)
	}
}

func TestQuestionStore_aNewMonthIsANewCount(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	res := f.admit(inNovember(admitReq("u1", "k2")))
	if !res.Counted || res.Used != 1 {
		t.Fatalf("result = %+v", res)
	}
	if c, ok := f.count("a1", "2026-11"); !ok || c.Used != 1 || c.PeriodID != "2026-11" {
		t.Errorf("new month's count = %+v", c)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Errorf("last month's count must stand: %+v", c)
	}
}

// A question in progress when the month turns is counted once, in the month it began in:
// its later calls, whatever the month, only add calls.
func TestQuestionStore_aQuestionInProgressAtTheTurnOfTheMonthIsCountedOnce(t *testing.T) {
	f := newFixture(t)
	first := admitReq("u1", "k1")
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(first)

	later := inNovember(admitReq("u1", "k1"))
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	res := f.admit(later)
	if !res.Admitted || res.Counted || res.Generation != 1 {
		t.Fatalf("a later call across the turn of the month: %+v", res)
	}
	if _, ok := f.count("a1", "2026-11"); ok {
		t.Error("the question must not be counted again in the new month")
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.Questions != 1 {
		t.Errorf("october count = %+v", c)
	}
	if d, ok := f.day("u1", "2026-11-01"); ok {
		t.Errorf("nor on the new day: %+v", d)
	}
	if q, _ := f.question("u1", "k1"); q.ChatCalls != 2 || q.PeriodID != "2026-10" || q.Generation != 1 {
		t.Errorf("question = %+v", q)
	}
	// The answer to the later call reports the count of the month the call is made in.
	if !res.UsedKnown || res.Used != 0 {
		t.Errorf("answer = %+v", res)
	}

	// Past its time, the same key is a new question, counted in the new month.
	after := inNovember(admitReq("u1", "k1"))
	after.Now = time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC)
	if res := f.admit(after); !res.Counted || res.Generation != 2 || res.Used != 1 {
		t.Fatalf("after the window: %+v", res)
	}
}

func TestQuestionStore_limitsRefuseAndWriteNothing(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.Limit = 1
	f.admit(r)

	r2 := admitReq("u1", "k2")
	r2.Limit = 1
	res := f.admit(r2)
	if res.Admitted || res.Counted || res.Refusal != aicloud.ReasonMonthly || res.Capped || !res.UsedKnown || res.Used != 1 || res.DayUsed != 1 {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := f.question("u1", "k2"); ok {
		t.Error("a refused call must not leave a question record")
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.Questions != 1 {
		t.Errorf("a refusal must not count: %+v", c)
	}
	if d, _ := f.day("u1", "2026-10-05"); d.Questions != 1 {
		t.Errorf("a refusal must not count on the day: %+v", d)
	}

	// The day's ceiling, whichever account pays.
	r3 := admitReq("u1", "k3")
	r3.DailyLimit = 1
	if res := f.admit(r3); res.Admitted || res.Refusal != aicloud.ReasonDaily || res.DayUsed != 1 {
		t.Fatalf("daily: %+v", res)
	}
	// Both reached: the month is what the person is told.
	r4 := admitReq("u1", "k4")
	r4.DailyLimit, r4.Limit = 1, 1
	if res := f.admit(r4); res.Refusal != aicloud.ReasonMonthly {
		t.Fatalf("both: %+v", res)
	}
}

func TestQuestionStore_aLimitOfZeroAdmitsNothing(t *testing.T) {
	for name, mutate := range map[string]func(*aicloud.AdmitRequest){
		"month":    func(r *aicloud.AdmitRequest) { r.Limit = 0 },
		"negative": func(r *aicloud.AdmitRequest) { r.Limit = -5 },
		"day":      func(r *aicloud.AdmitRequest) { r.DailyLimit = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			r := admitReq("u1", "k1")
			mutate(&r)
			res := f.admit(r)
			if res.Admitted {
				t.Fatalf("admitted: %+v", res)
			}
			if _, ok := f.count("a1", "2026-10"); ok {
				t.Error("nothing is written for a refusal")
			}
		})
	}
}

func TestQuestionStore_aCappedAccountIsRefusedWhateverIsLeft(t *testing.T) {
	f := newFixture(t)
	f.seed(countKeyOf("a1", "2026-10"), &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-10", Used: 2, Questions: 2, Capped: true})
	res := f.admit(admitReq("u1", "k1"))
	if res.Admitted || res.Refusal != aicloud.ReasonMonthly || !res.Capped || res.Used != 2 {
		t.Fatalf("result = %+v", res)
	}
}

func TestQuestionStore_observingCountsAndRefusesNothing(t *testing.T) {
	f := newFixture(t)
	f.seed(countKeyOf("a1", "2026-10"), &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-10", Used: 5, Questions: 5, Capped: true})
	r := admitReq("u1", "k1")
	r.Enforce, r.Limit, r.DailyLimit = false, 0, 0
	res := f.admit(r)
	if !res.Admitted || !res.Counted || res.Used != 6 || !res.Capped {
		t.Fatalf("result = %+v", res)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 6 || c.Questions != 6 || !c.Capped {
		t.Errorf("count = %+v", c)
	}
}

// ---- a free person's first month ----

func TestQuestionStore_theFirstMonthIsRecordedOnceWithTheFirstQuestion(t *testing.T) {
	f := newFixture(t)
	if _, ok := f.person("u1"); ok {
		t.Fatal("nothing is recorded before a question")
	}
	f.admit(freeReq("u1", "k1", 5, 2))
	p, ok := f.person("u1")
	if !ok || p.V != 1 || p.Product != "p" || p.UserID != "u1" || p.FirstPeriodID != "2026-10" || !p.FirstAt.Equal(qNow) {
		t.Fatalf("person = %+v", p)
	}

	// Later questions, in this month and in later ones, never rewrite it.
	f.admit(freeReq("u1", "k2", 5, 2))
	f.admit(inNovember(freeReq("u1", "k3", 5, 2)))
	if again, _ := f.person("u1"); *again != *p {
		t.Errorf("the first month is written once: %+v then %+v", p, again)
	}
	// It belongs to the person: another person has none.
	if _, ok := f.person("u2"); ok {
		t.Error("another person has no first month")
	}
}

func TestQuestionStore_aPayingPersonsFirstQuestionAlsoRecordsTheirFirstMonth(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	if p, ok := f.person("u1"); !ok || p.FirstPeriodID != "2026-10" {
		t.Fatalf("person = %+v", p)
	}
	// Dropping to a free plan later, that person is in a later month, not in a first one.
	r := inNovember(freeReq("u1", "k2", 5, 2))
	if res := f.admit(r); res.Limit != 2 {
		t.Errorf("limit = %d, want the later number", res.Limit)
	}
}

func TestQuestionStore_theFirstMonthIsNotRecordedByARefusalOrWhileObserving(t *testing.T) {
	f := newFixture(t)
	if res := f.admit(freeReq("u1", "k1", 0, 2)); res.Admitted {
		t.Fatalf("zero admits nothing: %+v", res)
	}
	if _, ok := f.person("u1"); ok {
		t.Error("a refused question records nothing")
	}
	obs := freeReq("u2", "k2", 5, 2)
	obs.Enforce = false
	if res := f.admit(obs); !res.Admitted {
		t.Fatalf("observing: %+v", res)
	}
	if _, ok := f.person("u2"); ok {
		t.Error("an observed question is not an admitted one: the first month starts with the first that is")
	}
	// The first question admitted under enforcing starts it.
	enforced := freeReq("u2", "k3", 5, 2)
	enforced.Now = qNow.Add(48 * time.Hour)
	f.admit(enforced)
	if p, ok := f.person("u2"); !ok || !p.FirstAt.Equal(enforced.Now) {
		t.Errorf("person = %+v", p)
	}
}

func TestQuestionStore_aFreePersonHasOneAllowanceForTheFirstMonthAndAnotherAfterIt(t *testing.T) {
	f := newFixture(t)
	// Three in the first month, whichever question: the 4th is refused with the first number.
	for i := 0; i < 3; i++ {
		if res := f.admit(freeReq("u1", fmt.Sprintf("a%d", i), 3, 2)); !res.Admitted || res.Limit != 3 {
			t.Fatalf("first month, question %d: %+v", i+1, res)
		}
	}
	res := f.admit(freeReq("u1", "a3", 3, 2))
	if res.Admitted || res.Refusal != aicloud.ReasonMonthly || res.Limit != 3 || res.Used != 3 {
		t.Fatalf("the fourth: %+v", res)
	}
	// The next month has the later number: two, then refused.
	for i := 0; i < 2; i++ {
		if res := f.admit(inNovember(freeReq("u1", fmt.Sprintf("b%d", i), 3, 2))); !res.Admitted || res.Limit != 2 {
			t.Fatalf("later month, question %d: %+v", i+1, res)
		}
	}
	res = f.admit(inNovember(freeReq("u1", "b2", 3, 2)))
	if res.Admitted || res.Refusal != aicloud.ReasonMonthly || res.Limit != 2 || res.Used != 2 {
		t.Fatalf("the third of the later month: %+v", res)
	}
	// Another person's first month is their own.
	if res := f.admit(inNovember(freeReq("u2", "c0", 3, 2))); !res.Admitted || res.Limit != 3 {
		t.Errorf("a person whose first month is this one: %+v", res)
	}
}

func TestQuestionStore_theFreeNumbersAreNeverANoCeiling(t *testing.T) {
	for name, tc := range map[string]struct {
		first, later int64
		november     bool
	}{
		"first month zero":  {0, 5, false},
		"later month zero":  {5, 0, true},
		"first, negative":   {-1, 5, false},
		"later, negative":   {5, -1, true},
		"both unset (zero)": {0, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if tc.november {
				f.admit(freeReq("u1", "k0", 5, 5)) // the first month is October
			}
			r := freeReq("u1", "k1", tc.first, tc.later)
			if tc.november {
				r = inNovember(r)
			}
			if res := f.admit(r); res.Admitted || res.Refusal != aicloud.ReasonMonthly {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}

// A payer that is not free is held to its own limit, and its first month changes nothing.
func TestQuestionStore_aPayingAccountUsesItsOwnLimit(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	r.Limit = 2
	if res := f.admit(r); res.Limit != 2 {
		t.Fatalf("result = %+v", res)
	}
	r2 := admitReq("u1", "k2")
	r2.Limit = 2
	f.admit(r2)
	r3 := admitReq("u1", "k3")
	r3.Limit = 2
	if res := f.admit(r3); res.Admitted || res.Limit != 2 {
		t.Fatalf("the third: %+v", res)
	}
}

func TestQuestionStore_aLaterCallReportsTheLimitThatApplies(t *testing.T) {
	f := newFixture(t)
	first := freeReq("u1", "k1", 5, 2)
	first.Now = time.Date(2026, 10, 31, 23, 59, 50, 0, time.UTC)
	f.admit(first)
	res := f.admit(first)
	if !res.Admitted || res.Counted || !res.UsedKnown || res.Limit != 5 || res.Used != 1 {
		t.Fatalf("a later call in the first month: %+v", res)
	}
	second := freeReq("u1", "k2", 5, 2)
	second.Now = first.Now
	f.admit(second)
	// A call of the first question again in a later month (inside its window) is told that
	// month's limit.
	later := inNovember(freeReq("u1", "k1", 5, 2))
	later.Now = time.Date(2026, 11, 1, 0, 0, 5, 0, time.UTC)
	if res := f.admit(later); res.Counted || res.Limit != 2 {
		t.Fatalf("a later call in a later month: %+v", res)
	}
	// A paying account's later call reports its own limit.
	f.admit(admitReq("u3", "k9"))
	if res := f.admit(admitReq("u3", "k9")); res.Limit != 100 || !res.UsedKnown {
		t.Fatalf("paying: %+v", res)
	}
	// With the first month unreadable the answer carries no figure, and still serves.
	f.s.read = func(_ context.Context, rec record.Record) error {
		if _, ok := rec.Data().(*dbo4aicloud.QuestionPersonDbo); ok {
			return errors.New("down")
		}
		return f.db.Get(f.ctx, rec)
	}
	dec := freeReq("u1", "k1", 5, 2)
	dec.Kind = aicloud.CallDecision
	if res, err := f.s.Admit(f.ctx, dec); err != nil || !res.Admitted || res.Counted || res.UsedKnown {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestQuestionStore_FirstPeriod(t *testing.T) {
	f := newFixture(t)
	if got, err := f.s.FirstPeriod(f.ctx, "p", "u1"); err != nil || got != "" {
		t.Fatalf("none recorded: %q, %v", got, err)
	}
	f.admit(admitReq("u1", "k1"))
	if got, err := f.s.FirstPeriod(f.ctx, "p", "u1"); err != nil || got != "2026-10" {
		t.Fatalf("recorded: %q, %v", got, err)
	}
	f.seed(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionPersonCollection, dbo4aicloud.PersonDocID("p", "bad")), &rawRecord{V: 9, Product: "p", UserID: "bad"})
	if _, err := f.s.FirstPeriod(f.ctx, "p", "bad"); err == nil {
		t.Error("a record that cannot be trusted is unreadable")
	}
	f.s.read = func(context.Context, record.Record) error { return errors.New("down") }
	if _, err := f.s.FirstPeriod(f.ctx, "p", "u1"); err == nil {
		t.Error("a read error is an error")
	}
}

func TestQuestionStore_giveBack(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	res := f.admit(r)
	withoutReference := giveBackReq(r, res)
	withoutReference.CallID = ""
	if err := f.s.GiveBack(f.ctx, withoutReference); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Fatalf("unreferenced give-back released count: %+v", c)
	}
	gb := giveBackReq(r, res)
	if err := f.s.GiveBack(f.ctx, gb); err != nil {
		t.Fatal(err)
	}
	c, _ := f.count("a1", "2026-10")
	if c.Used != 0 || c.Questions != 0 || len(c.ByMember) != 0 {
		t.Errorf("count after a give-back = %+v", c)
	}
	if d, _ := f.day("u1", "2026-10-05"); d.Questions != 1 {
		t.Errorf("the day's count keeps the given-back admission: %+v", d)
	}
	if q, _ := f.question("u1", "k1"); !q.GivenBack || q.OpenCalls != 0 {
		t.Errorf("question = %+v", q)
	}
	// The person's first month was admitted, and stays.
	if p, ok := f.person("u1"); !ok || p.FirstPeriodID != "2026-10" {
		t.Errorf("a give-back leaves the first month: %+v", p)
	}

	// A second give-back changes nothing.
	if err := f.s.GiveBack(f.ctx, gb); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 0 {
		t.Errorf("count after a second give-back = %+v", c)
	}

	// A call admitted after a give-back counts the question again, and the day too.
	again := f.admit(r)
	if !again.Counted || again.Generation != 2 || again.Used != 1 || again.DayUsed != 2 {
		t.Fatalf("after a give-back: %+v", again)
	}
	if q, _ := f.question("u1", "k1"); q.GivenBack || q.OpenCalls != 1 || q.ChatCalls != 1 {
		t.Errorf("question = %+v", q)
	}
}

func TestQuestionStore_giveBackNeverTakesAQuestionToZeroWhenAnotherCallWasAdmitted(t *testing.T) {
	f := newFixture(t)
	chat := admitReq("u1", "k1")
	dec := chat
	dec.Kind = aicloud.CallDecision
	decRes := f.admit(dec)
	chatRes := f.admit(chat)
	// The decision call fails while the chat call of the same question is admitted.
	if err := f.s.GiveBack(f.ctx, giveBackReq(dec, decRes)); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Fatalf("the question ends at 1, never at 0: %+v", c)
	}
	// Nor does the chat call's own failure take it back: another call was admitted.
	if err := f.s.GiveBack(f.ctx, giveBackReq(chat, chatRes)); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Fatalf("count = %+v", c)
	}
}

func TestQuestionStore_giveBackOfSomethingElseChangesNothing(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	res := f.admit(r)
	base := giveBackReq(r, res)

	for name, mutate := range map[string]func(*aicloud.GiveBackRequest){
		"no such question":   func(g *aicloud.GiveBackRequest) { g.Key = "nope" },
		"another account":    func(g *aicloud.GiveBackRequest) { g.AccountID = "a2" },
		"another period":     func(g *aicloud.GiveBackRequest) { g.PeriodID = "2026-11" },
		"another generation": func(g *aicloud.GiveBackRequest) { g.Generation = 7 },
	} {
		t.Run(name, func(t *testing.T) {
			g := base
			mutate(&g)
			if err := f.s.GiveBack(f.ctx, g); err != nil {
				t.Fatal(err)
			}
			if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.Questions != 1 {
				t.Errorf("count = %+v", c)
			}
		})
	}
}

func TestQuestionStore_giveBackLeavesOtherMembersUse(t *testing.T) {
	f := newFixture(t)
	a := admitReq("u1", "k1")
	b := admitReq("u2", "k2")
	f.admit(a)
	resB := f.admit(b)
	if err := f.s.GiveBack(f.ctx, giveBackReq(b, resB)); err != nil {
		t.Fatal(err)
	}
	c, _ := f.count("a1", "2026-10")
	if c.Used != 1 || c.Questions != 1 || c.ByMember["u1"] != 1 {
		t.Errorf("count = %+v", c)
	}
	if _, ok := c.ByMember["u2"]; ok {
		t.Errorf("a member with nothing left is dropped: %+v", c.ByMember)
	}
}

func TestQuestionStore_giveBackKeepsWhatTheMemberAskedBefore(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	second := admitReq("u1", "k2")
	res := f.admit(second)
	if err := f.s.GiveBack(f.ctx, giveBackReq(second, res)); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 || c.ByMember["u1"] != 1 {
		t.Errorf("count = %+v", c)
	}
}

func TestQuestionStore_giveBackWhenTheCountIsGone(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	res := f.admit(r)
	if err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, r.CountKey)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.GiveBack(f.ctx, giveBackReq(r, res)); err == nil {
		t.Fatal("missing admission count must fail closed")
	}
	if _, ok := f.count("a1", "2026-10"); ok {
		t.Error("missing count must not be recreated")
	}
}

func TestQuestionStore_Count(t *testing.T) {
	f := newFixture(t)
	got, err := f.s.Count(f.ctx, countKeyOf("a1", "2026-10"))
	if err != nil || got != (aicloud.QuestionCount{}) {
		t.Fatalf("a count never written is zero: %+v %v", got, err)
	}
	f.admit(admitReq("u1", "k1"))
	f.seed(countKeyOf("a2", "2026-10"), &dbo4aicloud.QuestionCountDbo{V: 1, PeriodID: "2026-10", Used: 9, Questions: 3, Capped: true})
	if got, _ := f.s.Count(f.ctx, countKeyOf("a1", "2026-10")); got != (aicloud.QuestionCount{Used: 1, Questions: 1}) {
		t.Errorf("count = %+v", got)
	}
	if got, _ := f.s.Count(f.ctx, countKeyOf("a2", "2026-10")); got != (aicloud.QuestionCount{Used: 9, Questions: 3, Capped: true}) {
		t.Errorf("count = %+v", got)
	}
	f.seed(countKeyOf("bad", "2026-10"), &rawRecord{V: 9, PeriodID: "2026-10"})
	if _, err := f.s.Count(f.ctx, countKeyOf("bad", "2026-10")); err == nil {
		t.Error("a count of an unknown version is unreadable")
	}
	f.s.read = func(context.Context, record.Record) error { return errors.New("down") }
	if _, err := f.s.Count(f.ctx, countKeyOf("a1", "2026-10")); err == nil {
		t.Error("a read error is an error")
	}
}

func TestQuestionStore_aLaterCallStillServesWhenTheCountCannotBeRead(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	f.s.read = func(context.Context, record.Record) error { return errors.New("down") }
	res, err := f.s.Admit(f.ctx, admitReq("u1", "k1"))
	if err != nil || !res.Admitted || res.Counted || res.UsedKnown {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestQuestionStore_unreadableOrCorruptRecordsFailClosed(t *testing.T) {
	good := admitReq("u1", "k1")
	for name, seed := range map[string]func(*fixture){
		"question": func(f *fixture) {
			f.seed(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", "u1", "k1")), &rawRecord{V: 9})
		},
		"count": func(f *fixture) {
			f.seed(good.CountKey, &rawRecord{V: 1, PeriodID: "2026-10", Used: -1})
		},
		"day": func(f *fixture) {
			f.seed(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionDayCollection, dbo4aicloud.DocID("p", "u1", "2026-10-05")), &rawRecord{Product: "p", UserID: "u1", Day: "2026-10-05", Questions: -1})
		},
		"person": func(f *fixture) {
			f.seed(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionPersonCollection, dbo4aicloud.PersonDocID("p", "u1")), &rawRecord{V: 9, Product: "p", UserID: "u1"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seed(f)
			if res, err := f.s.Admit(f.ctx, good); err == nil {
				t.Fatalf("a record that cannot be trusted must fail the admission, got %+v", res)
			}
		})
	}

	t.Run("give-back reads the same", func(t *testing.T) {
		f := newFixture(t)
		goodRes := f.admit(good)
		f.seed(good.CountKey, &rawRecord{V: 9, PeriodID: "2026-10"})
		if err := f.s.GiveBack(f.ctx, giveBackReq(good, goodRes)); err == nil {
			t.Error("expected an error")
		}
		f.seed(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", "u1", "k1")), &rawRecord{V: 9})
		if err := f.s.GiveBack(f.ctx, giveBackReq(good, goodRes)); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestQuestionStore_aRecordThatCannotBeWrittenIsAnError(t *testing.T) {
	f := newFixture(t)
	bad := admitReq("u1", "k1")
	bad.Product = " " // the records would have no product
	if _, err := f.s.Admit(f.ctx, bad); err == nil {
		t.Error("expected the write to be refused")
	}
	if _, ok := f.count("a1", "2026-10"); ok {
		t.Error("a refused write must leave no count")
	}
}

// faultyTx fails the reads and writes of chosen records of a real transaction.
type faultyTx struct {
	dal.ReadwriteTransaction
	getErr func(*record.Key) error
	setErr func(*record.Key) error
}

func (f faultyTx) Get(ctx context.Context, rec record.Record) error {
	if err := f.getErr(rec.Key()); err != nil {
		return err
	}
	return f.ReadwriteTransaction.Get(ctx, rec)
}

func (f faultyTx) Set(ctx context.Context, rec record.Record) error {
	if err := f.setErr(rec.Key()); err != nil {
		return err
	}
	return f.ReadwriteTransaction.Set(ctx, rec)
}

func (f *fixture) faulty(getErr, setErr func(*record.Key) error) {
	f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
		db, err := facade.GetSneatDB(ctx)
		if err != nil {
			return err
		}
		return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return worker(ctx, faultyTx{tx, getErr, setErr})
		})
	}
}

func TestQuestionStore_aDataStoreErrorIsAnErrorAndNothingIsCounted(t *testing.T) {
	boom := errors.New("data store down")
	only := func(collection string) func(*record.Key) error {
		return func(k *record.Key) error {
			if k.Collection() == collection {
				return boom
			}
			return nil
		}
	}
	none := func(*record.Key) error { return nil }

	for name, tc := range map[string]struct{ get, set func(*record.Key) error }{
		"reading the call":     {only(dbo4aicloud.QuestionCallCollection), none},
		"reading the question": {only(dbo4aicloud.QuestionCollection), none},
		"reading the count":    {only("usage"), none},
		"reading the day":      {only(dbo4aicloud.QuestionDayCollection), none},
		"reading the person":   {only(dbo4aicloud.QuestionPersonCollection), none},
		"writing the question": {none, only(dbo4aicloud.QuestionCollection)},
		"writing the count":    {none, only("usage")},
		"writing the day":      {none, only(dbo4aicloud.QuestionDayCollection)},
		"writing the person":   {none, only(dbo4aicloud.QuestionPersonCollection)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.faulty(tc.get, tc.set)
			if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, boom) {
				t.Fatalf("err = %v", err)
			}
			if _, ok := f.count("a1", "2026-10"); ok {
				t.Error("a failed admission must leave no count")
			}
		})
	}

	t.Run("a later call's question record", func(t *testing.T) {
		f := newFixture(t)
		f.admit(admitReq("u1", "k1"))
		f.faulty(none, only(dbo4aicloud.QuestionCollection))
		if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})

	for name, tc := range map[string]struct{ get, set func(*record.Key) error }{
		"give-back reading the call":     {only(dbo4aicloud.QuestionCallCollection), none},
		"give-back writing the call":     {none, only(dbo4aicloud.QuestionCallCollection)},
		"give-back reading the question": {only(dbo4aicloud.QuestionCollection), none},
		"give-back reading the count":    {only("usage"), none},
		"give-back writing the question": {none, only(dbo4aicloud.QuestionCollection)},
		"give-back writing the count":    {none, only("usage")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			r := admitReq("u1", "k1")
			res := f.admit(r)
			f.faulty(tc.get, tc.set)
			if err := f.s.GiveBack(f.ctx, giveBackReq(r, res)); !errors.Is(err, boom) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestQuestionStore_noDatabaseIsAnError(t *testing.T) {
	boom := errors.New("no db")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, boom })
	s := NewQuestionStore(nil)
	if _, err := s.Admit(ctx, admitReq("u1", "k1")); !errors.Is(err, boom) {
		t.Errorf("Admit: %v", err)
	}
	if err := s.GiveBack(ctx, giveBackReq(admitReq("u1", "k1"), aicloud.AdmitResult{Generation: 1, CallID: "test-call"})); !errors.Is(err, boom) {
		t.Errorf("GiveBack: %v", err)
	}
	if _, err := s.Count(ctx, countKeyOf("a1", "2026-10")); !errors.Is(err, boom) {
		t.Errorf("Count: %v", err)
	}
}

func TestQuestionStore_aLostRaceIsContention(t *testing.T) {
	conflict := dalgo2memory.ErrTransactionConflict
	f := newFixture(t)
	f.s.run = func(context.Context, dal.RWTxWorker) error { return conflict }

	// With no way to recognise the backend's lost-race error (the host passed none), it is an
	// ordinary error.
	if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, conflict) || errors.Is(err, aicloud.ErrContended) {
		t.Errorf("unrecognised: %v", err)
	}
	// The host that knows its backend says which error is a lost race, when it builds the store.
	f.s = NewQuestionStore(dalgo2memory.IsTransactionConflict)
	f.s.run = func(context.Context, dal.RWTxWorker) error { return conflict }
	if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, aicloud.ErrContended) {
		t.Errorf("Admit: %v", err)
	}
	if err := f.s.GiveBack(f.ctx, giveBackReq(admitReq("u1", "k1"), aicloud.AdmitResult{Generation: 1, CallID: "test-call"})); !errors.Is(err, aicloud.ErrContended) {
		t.Errorf("GiveBack: %v", err)
	}
	// An adapter that already says so is believed without a test.
	f.s = NewQuestionStore(nil)
	f.s.run = func(context.Context, dal.RWTxWorker) error { return aicloud.ErrContended }
	if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, aicloud.ErrContended) {
		t.Errorf("already contended: %v", err)
	}
}

// 200 people ask at once against an account with 150 questions left, through a
// transactional seam that runs one transaction at a time (as the backend serialises
// transactions that touch the same document): exactly 150 are admitted, 50 refused, and
// the count says 150.
func TestQuestionStore_counterConcurrency(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
		mu.Lock()
		defer mu.Unlock()
		return facade.RunReadwriteTransaction(ctx, worker)
	}
	var admitted, refused int
	var outcomes sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := admitReq(fmt.Sprintf("u%d", i), fmt.Sprintf("k%d", i))
			r.Limit = 150
			res, err := f.s.Admit(f.ctx, r)
			outcomes.Lock()
			defer outcomes.Unlock()
			switch {
			case err != nil:
				t.Errorf("admit %d: %v", i, err)
			case res.Admitted:
				admitted++
			case res.Refusal == aicloud.ReasonMonthly:
				refused++
			default:
				t.Errorf("admit %d: %+v", i, res)
			}
		}()
	}
	wg.Wait()
	if admitted != 150 || refused != 50 {
		t.Errorf("admitted %d, refused %d; want 150 and 50", admitted, refused)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 150 || c.Questions != 150 {
		t.Errorf("count = %+v, want 150", c)
	}
}

// Whatever the backend does with a burst, the count is never above the limit and
// is exactly what was admitted: a call that lost its race is told so, and is never
// answered uncounted.
func TestQuestionStore_aBurstNeverOvershoots(t *testing.T) {
	f := newFixture(t)
	f.s = NewQuestionStore(dalgo2memory.IsTransactionConflict)
	const limit = 25
	var admitted, refused, contended int
	var outcomes sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := admitReq(fmt.Sprintf("u%d", i), fmt.Sprintf("k%d", i))
			r.Limit = limit
			res, err := f.s.Admit(f.ctx, r)
			outcomes.Lock()
			defer outcomes.Unlock()
			switch {
			case errors.Is(err, aicloud.ErrContended):
				contended++
			case err != nil:
				t.Errorf("admit %d: %v", i, err)
			case res.Admitted:
				admitted++
			default:
				refused++
			}
		}()
	}
	wg.Wait()
	c, _ := f.count("a1", "2026-10")
	if admitted > limit || c.Used != int64(admitted) || c.Questions != int64(admitted) || admitted+refused+contended != 100 {
		t.Errorf("admitted %d, refused %d, contended %d, count %+v", admitted, refused, contended, c)
	}
}
