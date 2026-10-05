// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"fmt"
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
	return record.NewKeyWithParentAndID(record.NewKeyWithID("testAccounts", account), "usage", period)
}

// admitReq is an admission with generous limits; tests change what they test.
func admitReq(user, key string) aicloud.AdmitRequest {
	return aicloud.AdmitRequest{
		Product: "p", UserID: user, Key: key, Kind: aicloud.CallChat,
		AccountID: "a1", CountKey: countKeyOf("a1", "2026-10"), PeriodID: "2026-10",
		ResetsAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		Limit:    100, DailyLimit: 100, Weight: 1,
		MaxChatCalls: 3, MaxDecisionCalls: 2, Window: 10 * time.Minute,
		Enforce: true, Now: qNow,
	}
}

func giveBackReq(r aicloud.AdmitRequest, res aicloud.AdmitResult) aicloud.GiveBackRequest {
	return aicloud.GiveBackRequest{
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
	return &fixture{t: t, ctx: ctx, db: db, s: NewQuestionStore()}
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
	return d, f.get(record.NewKeyWithID(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", user, key)), d)
}

func (f *fixture) day(user, day string) (*dbo4aicloud.QuestionDayDbo, bool) {
	f.t.Helper()
	d := &dbo4aicloud.QuestionDayDbo{}
	return d, f.get(record.NewKeyWithID(dbo4aicloud.QuestionDayCollection, dbo4aicloud.DocID("p", user, day)), d)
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
	r.Now = qNow.Add(10*time.Minute + time.Nanosecond)
	if res := f.admit(r); !res.Counted || res.Generation != 2 {
		t.Fatalf("after the window: %+v", res)
	}
	if q, _ := f.question("u1", "k1"); !q.FirstAt.Equal(r.Now) {
		t.Errorf("the new question starts now: %+v", q)
	}
}

func TestQuestionStore_aQuestionBelongsToTheAccountThatPaidForIt(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	other := admitReq("u1", "k1")
	other.AccountID, other.CountKey = "a2", countKeyOf("a2", "2026-10")
	if res := f.admit(other); !res.Counted || res.Generation != 2 {
		t.Fatalf("the same text for another account is a new question: %+v", res)
	}
	if c, ok := f.count("a2", "2026-10"); !ok || c.Used != 1 {
		t.Errorf("a2 count = %+v", c)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 1 {
		t.Errorf("a1 count must stand: %+v", c)
	}
}

func TestQuestionStore_aNewMonthIsANewQuestionAndANewCount(t *testing.T) {
	f := newFixture(t)
	f.admit(admitReq("u1", "k1"))
	next := admitReq("u1", "k1")
	next.PeriodID, next.CountKey = "2026-11", countKeyOf("a1", "2026-11")
	next.ResetsAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	next.Now = qNow.Add(time.Minute)
	res := f.admit(next)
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

func TestQuestionStore_giveBack(t *testing.T) {
	f := newFixture(t)
	r := admitReq("u1", "k1")
	res := f.admit(r)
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

	// A second give-back changes nothing.
	if err := f.s.GiveBack(f.ctx, gb); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.count("a1", "2026-10"); c.Used != 0 {
		t.Errorf("count after a second give-back = %+v", c)
	}

	// A call admitted after a give-back counts the question again, and the day too.
	again := f.admit(r)
	if !again.Counted || again.Generation != 1 || again.Used != 1 || again.DayUsed != 2 {
		t.Fatalf("after a give-back: %+v", again)
	}
	if q, _ := f.question("u1", "k1"); q.GivenBack || q.OpenCalls != 1 || q.ChatCalls != 2 {
		t.Errorf("question = %+v", q)
	}
}

func TestQuestionStore_giveBackNeverTakesAQuestionToZeroWhenAnotherCallWasAdmitted(t *testing.T) {
	f := newFixture(t)
	chat := admitReq("u1", "k1")
	dec := chat
	dec.Kind = aicloud.CallDecision
	f.admit(dec)
	chatRes := f.admit(chat)
	// The decision call fails while the chat call of the same question is admitted.
	if err := f.s.GiveBack(f.ctx, giveBackReq(dec, aicloud.AdmitResult{Generation: 1})); err != nil {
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
	if err := f.s.GiveBack(f.ctx, giveBackReq(r, res)); err != nil {
		t.Fatal(err)
	}
	if c, ok := f.count("a1", "2026-10"); !ok || c.Used != 0 || c.V != 1 {
		t.Errorf("count = %+v", c)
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
			f.seed(record.NewKeyWithID(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", "u1", "k1")), &rawRecord{V: 9})
		},
		"count": func(f *fixture) {
			f.seed(good.CountKey, &rawRecord{V: 1, PeriodID: "2026-10", Used: -1})
		},
		"day": func(f *fixture) {
			f.seed(record.NewKeyWithID(dbo4aicloud.QuestionDayCollection, dbo4aicloud.DocID("p", "u1", "2026-10-05")), &rawRecord{Product: "p", UserID: "u1", Day: "2026-10-05", Questions: -1})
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
		f.admit(good)
		f.seed(good.CountKey, &rawRecord{V: 9, PeriodID: "2026-10"})
		if err := f.s.GiveBack(f.ctx, giveBackReq(good, aicloud.AdmitResult{Generation: 1})); err == nil {
			t.Error("expected an error")
		}
		f.seed(record.NewKeyWithID(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("p", "u1", "k1")), &rawRecord{V: 9})
		if err := f.s.GiveBack(f.ctx, giveBackReq(good, aicloud.AdmitResult{Generation: 1})); err == nil {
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
		"reading the question": {only(dbo4aicloud.QuestionCollection), none},
		"reading the count":    {only("usage"), none},
		"reading the day":      {only(dbo4aicloud.QuestionDayCollection), none},
		"writing the question": {none, only(dbo4aicloud.QuestionCollection)},
		"writing the count":    {none, only("usage")},
		"writing the day":      {none, only(dbo4aicloud.QuestionDayCollection)},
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
	s := NewQuestionStore()
	if _, err := s.Admit(ctx, admitReq("u1", "k1")); !errors.Is(err, boom) {
		t.Errorf("Admit: %v", err)
	}
	if err := s.GiveBack(ctx, giveBackReq(admitReq("u1", "k1"), aicloud.AdmitResult{Generation: 1})); !errors.Is(err, boom) {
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

	// With no way to recognise the backend's lost-race error, it is an ordinary error.
	if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, conflict) || errors.Is(err, aicloud.ErrContended) {
		t.Errorf("unrecognised: %v", err)
	}
	f.s.Contended = dalgo2memory.IsTransactionConflict
	if _, err := f.s.Admit(f.ctx, admitReq("u1", "k1")); !errors.Is(err, aicloud.ErrContended) {
		t.Errorf("Admit: %v", err)
	}
	if err := f.s.GiveBack(f.ctx, giveBackReq(admitReq("u1", "k1"), aicloud.AdmitResult{Generation: 1})); !errors.Is(err, aicloud.ErrContended) {
		t.Errorf("GiveBack: %v", err)
	}
	// An adapter that already says so is believed without a test.
	f.s.Contended = nil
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
	f.s.Contended = dalgo2memory.IsTransactionConflict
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
