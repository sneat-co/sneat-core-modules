package facade4notificator

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

var pruneNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func finishedAt(status const4notificator.NotificationStatus, notBefore, createdAt time.Time) *models4notificator.NotificationEvent {
	e := &models4notificator.NotificationEvent{Status: status, CreatedOn: "bot@telegram", NotBefore: notBefore}
	e.CreatedAt = createdAt
	return e
}

func extensionsOf(events map[string]*models4notificator.NotificationEvent) map[string]models4notificator.SubjectsByType {
	return map[string]models4notificator.SubjectsByType{
		"ext1": {"task": {"subj1": events}},
	}
}

func prunedIDs(paths []eventPath) []string {
	ids := make([]string, 0, len(paths))
	for _, p := range paths {
		ids = append(ids, p.eventID)
	}
	sort.Strings(ids)
	return ids
}

func TestSelectEventsToPrune_AgeBoundary(t *testing.T) {
	t.Parallel()
	events := map[string]*models4notificator.NotificationEvent{
		"kept-34d23h":   finishedAt(const4notificator.NotificationStatusSent, pruneNow.Add(-34*24*time.Hour-23*time.Hour), pruneNow),
		"kept-exact35d": finishedAt(const4notificator.NotificationStatusSent, pruneNow.Add(-35*24*time.Hour), pruneNow),
		"pruned-35d1s":  finishedAt(const4notificator.NotificationStatusSent, pruneNow.Add(-35*24*time.Hour-time.Second), pruneNow),
	}
	got := prunedIDs(selectEventsToPrune(extensionsOf(events), pruneNow))
	if strings.Join(got, ",") != "pruned-35d1s" {
		t.Fatalf("pruned = %v", got)
	}
}

func TestSelectEventsToPrune_StatusesAndFallback(t *testing.T) {
	t.Parallel()
	old := pruneNow.Add(-40 * 24 * time.Hour)
	events := map[string]*models4notificator.NotificationEvent{
		"sent":    finishedAt(const4notificator.NotificationStatusSent, old, pruneNow),
		"muted":   finishedAt(const4notificator.NotificationStatusMuted, old, pruneNow),
		"error":   finishedAt(const4notificator.NotificationStatusError, old, pruneNow),
		"delayed": finishedAt(const4notificator.NotificationStatusDelayed, old, old),
		"queued":  finishedAt(const4notificator.NotificationStatusQueued, old, old),
		"sending": finishedAt(const4notificator.NotificationStatusSending, old, old),
		// missing notBefore falls back to createdAt
		"created-old": finishedAt(const4notificator.NotificationStatusSent, time.Time{}, old),
		"created-new": finishedAt(const4notificator.NotificationStatusSent, time.Time{}, pruneNow.Add(-time.Hour)),
		// notBefore wins over an old createdAt
		"notbefore-new": finishedAt(const4notificator.NotificationStatusSent, pruneNow.Add(-time.Hour), old),
		// unknown age: kept
		"no-time": finishedAt(const4notificator.NotificationStatusSent, time.Time{}, time.Time{}),
		"nil":     nil,
	}
	got := prunedIDs(selectEventsToPrune(extensionsOf(events), pruneNow))
	want := "created-old,error,muted,sent"
	if strings.Join(got, ",") != want {
		t.Fatalf("pruned = %v, want %s", got, want)
	}
}

func TestSelectEventsToPrune_Cap(t *testing.T) {
	t.Parallel()
	build := func(n int) map[string]*models4notificator.NotificationEvent {
		events := make(map[string]*models4notificator.NotificationEvent, n)
		for i := 0; i < n; i++ {
			// i=0 is the oldest, all well inside 35 days
			at := pruneNow.Add(-time.Duration(n-i) * time.Minute)
			events[fmt.Sprintf("e%03d", i)] = finishedAt(const4notificator.NotificationStatusSent, at, at)
		}
		return events
	}
	if got := selectEventsToPrune(extensionsOf(build(300)), pruneNow); len(got) != 0 {
		t.Fatalf("300 finished events: pruned %d, want 0", len(got))
	}
	got := selectEventsToPrune(extensionsOf(build(301)), pruneNow)
	if len(got) != 1 || got[0].eventID != "e000" {
		t.Fatalf("301 finished events: pruned %v, want only the oldest e000", got)
	}
}

func TestSelectEventsToPrune_CapAcrossSubjectsWithTiesAndUnknownAge(t *testing.T) {
	t.Parallel()
	ext := map[string]models4notificator.SubjectsByType{}
	at := pruneNow.Add(-time.Hour)
	for i := 0; i < 150; i++ {
		ext["extA"] = models4notificator.SubjectsByType{"t": {"s": {}}}
	}
	for i := 0; i < 151; i++ {
		ext["extA"]["t"]["s"][fmt.Sprintf("a%03d", i)] = finishedAt(const4notificator.NotificationStatusSent, at, at)
	}
	ext["extB"] = models4notificator.SubjectsByType{"t": {"s": {}}}
	for i := 0; i < 149; i++ {
		ext["extB"]["t"]["s"][fmt.Sprintf("b%03d", i)] = finishedAt(const4notificator.NotificationStatusSent, at, at)
	}
	// unknown age counts as oldest: total 301 -> exactly this one goes
	ext["extB"]["t"]["s"]["unknown"] = finishedAt(const4notificator.NotificationStatusError, time.Time{}, time.Time{})
	got := selectEventsToPrune(ext, pruneNow)
	if len(got) != 1 || got[0].eventID != "unknown" {
		t.Fatalf("pruned = %v, want only unknown-age event", got)
	}
	// all equal timestamps: tie broken by path, so the smallest path goes
	delete(ext["extB"]["t"]["s"], "unknown")
	ext["extB"]["t"]["s"]["extra"] = finishedAt(const4notificator.NotificationStatusSent, at, at)
	got = selectEventsToPrune(ext, pruneNow)
	if len(got) != 1 || got[0] != (eventPath{"extA", "t", "s", "a000"}) {
		t.Fatalf("pruned = %v, want extA/t/s/a000", got)
	}
}

func TestSelectEventsToPrune_AgeAndCapTogether(t *testing.T) {
	t.Parallel()
	events := map[string]*models4notificator.NotificationEvent{}
	old := pruneNow.Add(-36 * 24 * time.Hour)
	for i := 0; i < 5; i++ {
		events[fmt.Sprintf("old%d", i)] = finishedAt(const4notificator.NotificationStatusSent, old, old)
	}
	// 301 recent finished: aged ones must not count against the cap
	for i := 0; i < 301; i++ {
		at := pruneNow.Add(-time.Duration(400-i) * time.Minute)
		events[fmt.Sprintf("new%03d", i)] = finishedAt(const4notificator.NotificationStatusMuted, at, at)
	}
	// unfinished events are neither pruned nor counted
	for i := 0; i < 50; i++ {
		events[fmt.Sprintf("open%d", i)] = finishedAt(const4notificator.NotificationStatusQueued, old, old)
	}
	got := prunedIDs(selectEventsToPrune(extensionsOf(events), pruneNow))
	want := []string{"new000", "old0", "old1", "old2", "old3", "old4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pruned = %v, want %v", got, want)
	}
}

func deletePaths(updates []update.Update) []string {
	var out []string
	for _, u := range updates {
		if u.Value() != update.DeleteField {
			out = append(out, "NOT-A-DELETE:"+strings.Join(u.FieldPath(), "."))
			continue
		}
		out = append(out, strings.Join(u.FieldPath(), "."))
	}
	sort.Strings(out)
	return out
}

func TestPruneFinishedEvents_DeleteLevels(t *testing.T) {
	t.Parallel()
	old := pruneNow.Add(-40 * 24 * time.Hour)
	fresh := pruneNow.Add(-time.Hour)
	mk := func(status const4notificator.NotificationStatus, at time.Time) *models4notificator.NotificationEvent {
		return finishedAt(status, at, at)
	}
	ext := map[string]models4notificator.SubjectsByType{
		// whole extension emptied -> one delete at extension level
		"extGone": {"t1": {"s1": {"a": mk("sent", old), "b": mk("sent", old)}}, "t2": {"s2": {"c": mk("sent", old)}}},
		// one whole type emptied, another kept -> type-level delete
		"extType": {
			"typeGone": {"s1": {"a": mk("error", old)}, "s2": {"b": mk("muted", old)}},
			"typeKept": {"s1": {"keep": mk("sent", fresh)}},
		},
		// one whole subject emptied, another kept -> subject-level delete
		"extSubj": {"t": {"subjGone": {"a": mk("sent", old)}, "subjKept": {"keep": mk("queued", old)}}},
		// partially emptied subject -> event-level deletes only
		"extEvt": {"t": {"s": {"a": mk("sent", old), "b": mk("sent", old), "keep": mk("sent", fresh)}}},
	}
	updates := pruneFinishedEvents(ext, pruneNow)
	got := strings.Join(deletePaths(updates), "|")
	want := strings.Join([]string{
		"extensions.extEvt.t.s.a",
		"extensions.extEvt.t.s.b",
		"extensions.extGone",
		"extensions.extSubj.t.subjGone",
		"extensions.extType.typeGone",
	}, "|")
	if got != want {
		t.Fatalf("deletes:\n got %s\nwant %s", got, want)
	}
	// no delete path is a prefix of another (Firestore field-path rule)
	paths := deletePaths(updates)
	for i, a := range paths {
		for j, b := range paths {
			if i != j && strings.HasPrefix(b, a+".") {
				t.Fatalf("%s is a prefix of %s", a, b)
			}
		}
	}
	// in-memory data matches what was deleted
	if _, ok := ext["extGone"]; ok {
		t.Fatal("extGone not removed from memory")
	}
	if _, ok := ext["extType"]["typeGone"]; ok {
		t.Fatal("typeGone not removed from memory")
	}
	if _, ok := ext["extSubj"]["t"]["subjGone"]; ok {
		t.Fatal("subjGone not removed from memory")
	}
	if len(ext["extEvt"]["t"]["s"]) != 1 || ext["extSubj"]["t"]["subjKept"]["keep"] == nil {
		t.Fatalf("kept events were touched: %+v", ext)
	}
}

func TestPruneFinishedEvents_NothingToPrune(t *testing.T) {
	t.Parallel()
	events := map[string]*models4notificator.NotificationEvent{
		"a": finishedAt(const4notificator.NotificationStatusSent, pruneNow.Add(-time.Hour), pruneNow),
	}
	if updates := pruneFinishedEvents(extensionsOf(events), pruneNow); updates != nil {
		t.Fatalf("updates = %v, want nil", updates)
	}
	if updates := pruneFinishedEvents(nil, pruneNow); updates != nil {
		t.Fatalf("updates = %v, want nil", updates)
	}
}

// ---- in-transaction behaviour ----

type opCounts struct{ gets, updates, others int }

type countingDB struct {
	dal.DB
	counts *opCounts
	// updates records every update.Update written
	written *[]update.Update
}

func (d countingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, countingTx{ReadwriteTransaction: tx, counts: d.counts, written: d.written})
	}, options...)
}

type countingTx struct {
	dal.ReadwriteTransaction
	counts  *opCounts
	written *[]update.Update
}

func (t countingTx) Get(ctx context.Context, rec record.Record) error {
	t.counts.gets++
	return t.ReadwriteTransaction.Get(ctx, rec)
}

func (t countingTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.counts.updates++
	*t.written = append(*t.written, updates...)
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (t countingTx) Set(ctx context.Context, rec record.Record) error {
	t.counts.others++
	return t.ReadwriteTransaction.Set(ctx, rec)
}

func (t countingTx) Insert(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
	t.counts.others++
	return t.ReadwriteTransaction.Insert(ctx, rec, opts...)
}

func (t countingTx) Delete(ctx context.Context, key *record.Key) error {
	t.counts.others++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

func seedUser(t *testing.T, ctx context.Context, db dal.DB, userID string, events map[string]*models4notificator.NotificationEvent) {
	t.Helper()
	entry := entries4notificator.NewNotificatorUserEntry(userID)
	entry.Data.Extensions = extensionsOf(events)
	entry.Data.EarliestSendAt = time.Time{}
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func TestSendUserNotifications_PrunesInSameTransactionWithoutExtraOps(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)

	now := time.Now()
	old := now.Add(-36 * 24 * time.Hour)
	fresh := now.Add(-time.Hour)
	seedUser(t, ctx, db, "prune-user", map[string]*models4notificator.NotificationEvent{
		"old-sent":  finishedAt(const4notificator.NotificationStatusSent, old, old),
		"old-muted": finishedAt(const4notificator.NotificationStatusMuted, time.Time{}, old),
		"old-err":   finishedAt(const4notificator.NotificationStatusError, old, old),
		"fresh":     finishedAt(const4notificator.NotificationStatusSent, fresh, fresh),
		"old-open":  finishedAt(const4notificator.NotificationStatusDelayed, old, old),
	})

	var counts opCounts
	var written []update.Update
	service := NewService(countingDB{DB: db, counts: &counts, written: &written})
	if _, err := service.SendUserNotifications(ctx, "prune-user"); err != nil {
		t.Fatalf("SendUserNotifications: %v", err)
	}
	if counts.gets != 1 || counts.updates != 1 || counts.others != 0 {
		t.Fatalf("ops = %+v, want exactly 1 get, 1 update and nothing else", counts)
	}
	var deletes []update.Update
	for _, u := range written {
		if u.Value() == update.DeleteField {
			deletes = append(deletes, u)
		}
	}
	if got := strings.Join(deletePaths(deletes), ","); got !=
		"extensions.ext1.task.subj1.old-err,extensions.ext1.task.subj1.old-muted,extensions.ext1.task.subj1.old-sent" {
		t.Fatalf("deletes = %s", got)
	}

	entry := entries4notificator.NewNotificatorUserEntry("prune-user")
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatal(err)
	}
	stored := entry.Data.Extensions["ext1"]["task"]["subj1"]
	if len(stored) != 2 || stored["fresh"] == nil || stored["old-open"] == nil {
		t.Fatalf("stored events = %v, want fresh and old-open only", stored)
	}
	// the unfinished event was queued by the same transaction, not pruned
	if stored["old-open"].Status != const4notificator.NotificationStatusQueued {
		t.Fatalf("old-open status = %s", stored["old-open"].Status)
	}
}

func TestSendUserNotifications_NothingToPruneWritesNoDeletes(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	fresh := time.Now().Add(-time.Hour)
	seedUser(t, ctx, db, "no-prune-user", map[string]*models4notificator.NotificationEvent{
		"fresh": finishedAt(const4notificator.NotificationStatusSent, fresh, fresh),
	})
	var counts opCounts
	var written []update.Update
	service := NewService(countingDB{DB: db, counts: &counts, written: &written})
	if _, err := service.SendUserNotifications(ctx, "no-prune-user"); err != nil {
		t.Fatal(err)
	}
	for _, u := range written {
		if u.Value() == update.DeleteField {
			t.Fatalf("unexpected delete %v", u.FieldPath())
		}
	}
	if counts.gets != 1 || counts.updates != 1 || counts.others != 0 {
		t.Fatalf("ops = %+v", counts)
	}
}

func TestSendUserNotifications_PrunesWholeDocumentContents(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)
	old := time.Now().Add(-40 * 24 * time.Hour)
	seedUser(t, ctx, db, "all-old-user", map[string]*models4notificator.NotificationEvent{
		"a": finishedAt(const4notificator.NotificationStatusSent, old, old),
	})
	if _, err := SendUserNotifications(ctx, "all-old-user"); err != nil {
		t.Fatal(err)
	}
	entry := entries4notificator.NewNotificatorUserEntry("all-old-user")
	if err := db.Get(ctx, entry.Record); err != nil && !record.IsNotFound(err) {
		t.Fatal(err)
	}
	if len(entry.Data.Extensions) != 0 {
		t.Fatalf("extensions = %v, want empty", entry.Data.Extensions)
	}
}
