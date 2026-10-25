// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

const firstChangeID = "00000000-0000-4000-8000-000000000001"
const secondChangeID = "00000000-0000-4000-8000-000000000002"
const thirdChangeID = "00000000-0000-4000-8000-000000000003"

type settingsKeyPort struct {
	key   *record.Key
	err   error
	calls atomic.Int32
}

type scopedSettingsKeys struct{}

func (scopedSettingsKeys) FreeSettingsKey(mode, product string) (*record.Key, error) {
	return record.NewKeyWithID("fakeFreeSettings", mode+"-"+product), nil
}

func (p *settingsKeyPort) FreeSettingsKey(_, _ string) (*record.Key, error) {
	p.calls.Add(1)
	return p.key, p.err
}

type settingsAuthPort struct {
	actor string
	err   error
	wait  chan struct{}
	ready chan struct{}
}

func (p settingsAuthPort) AuthorizeFreeSettingsChange(ctx context.Context, _, _ string) (string, error) {
	if p.ready != nil {
		close(p.ready)
		select {
		case <-p.wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return p.actor, p.err
}

type settingsClockPort struct {
	when  time.Time
	calls *atomic.Int32
}

func (p settingsClockPort) Now() time.Time {
	if p.calls != nil {
		p.calls.Add(1)
	}
	return p.when
}

func settingsCommand() FreeSettingsChange {
	return FreeSettingsChange{
		Intent: "create", Mode: "test", Product: "p", OperationID: firstChangeID,
		Amounts: dbo4aicloud.FreeSettingsAmounts{FirstMicroEUR: 100, LaterMicroEUR: 50, GlobalMicroEUR: 200},
	}
}

func newSettingsWriter(f *fixture) (FreeSettingsWriter, *settingsKeyPort) {
	port := &settingsKeyPort{key: freeSettingsKey()}
	return FreeSettingsWriter{
		DB: f.db, Keys: port, Authorizer: settingsAuthPort{actor: "verified-founder"},
		Clock: settingsClockPort{when: time.Date(2026, 10, 6, 8, 9, 10, 123456789, time.FixedZone("test", 3600))},
	}, port
}

func readSettings(t *testing.T, f *fixture) (*dbo4aicloud.FreeMoneySettingsDbo, bool) {
	t.Helper()
	v := &dbo4aicloud.FreeMoneySettingsDbo{}
	return v, f.get(freeSettingsKey(), v)
}

func readAudit(t *testing.T, f *fixture, id string) (*dbo4aicloud.FreeSettingsAuditDbo, bool) {
	t.Helper()
	v := &dbo4aicloud.FreeSettingsAuditDbo{}
	return v, f.get(record.NewKeyWithParentAndID(freeSettingsKey(), dbo4aicloud.FreeSettingsAuditCollection, auditID(id)), v)
}

func TestFreeSettingsWriterCreateReplayUpdateAndDecrease(t *testing.T) {
	f := newFixture(t)
	w, port := newSettingsWriter(f)
	cmd := settingsCommand()
	result, err := w.Change(f.ctx, cmd)
	if err != nil || result.Revision != 1 || result.Replayed || result.At.Location() != time.UTC || result.At.Nanosecond() != 123456000 {
		t.Fatalf("creation = %+v, %v", result, err)
	}
	if port.calls.Load() != 1 {
		t.Fatalf("resolver calls = %d", port.calls.Load())
	}
	settings, found := readSettings(t, f)
	if !found || settings.Product != "p" || settings.Revision != 1 || settings.FirstMicroEUR != 100 || settings.LaterMicroEUR != 50 || settings.GlobalMicroEUR != 200 {
		t.Fatalf("settings = %+v found %t", settings, found)
	}
	audit, found := readAudit(t, f, cmd.OperationID)
	storedDigest := audit.IntegrityDigest()
	if !found || audit.Validate() != nil || audit.At != result.At || audit.Next != cmd.Amounts || audit.Previous != (dbo4aicloud.FreeSettingsAmounts{}) || audit.RecordDigest != storedDigest {
		t.Fatalf("audit = %+v found %t", audit, found)
	}
	w.Clock = settingsClockPort{when: result.At.Add(time.Hour)}
	replay, err := w.Change(f.ctx, cmd)
	if err != nil || !replay.Replayed || replay.Revision != 1 || replay.At != result.At {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	used := freeMoneyRequest("u1", "q1", "call1", 60)
	if got := f.admit(used); !got.Admitted || !got.MoneyReserved {
		t.Fatalf("reserved before decrease = %+v", got)
	}
	update := cmd
	update.Intent, update.OperationID, update.ExpectedRevision = "update", secondChangeID, 1
	update.Amounts = dbo4aicloud.FreeSettingsAmounts{} // zero closes Free admission
	changed, err := w.Change(f.ctx, update)
	if err != nil || changed.Revision != 2 || changed.Replayed {
		t.Fatalf("decrease = %+v, %v", changed, err)
	}
	newCall := freeMoneyRequest("u1", "q2", "call2", 10)
	if _, err := f.s.Admit(f.ctx, newCall); !errors.Is(err, aicloud.ErrFreeMoneyUnresolved) {
		t.Fatalf("zero settings admission error = %v", err)
	}
	person := freeMonth(f, freePersonKey("u1", used.PeriodID))
	global := freeMonth(f, freeGlobalKey(used.PeriodID))
	if person.OutstandingMicroEUR != 60 || global.OutstandingMicroEUR != 60 {
		t.Fatalf("decrease erased liability: person=%+v global=%+v", person, global)
	}
	settings, _ = readSettings(t, f)
	if settings.Revision != 2 || settings.FirstMicroEUR != 0 || settings.LaterMicroEUR != 0 || settings.GlobalMicroEUR != 0 {
		t.Fatalf("zero update not persisted: %+v", settings)
	}
	audit, found = readAudit(t, f, secondChangeID)
	if !found || audit.Previous != cmd.Amounts || audit.Next != update.Amounts || audit.CommittedRevision != 2 {
		t.Fatalf("update audit: %+v found %t", audit, found)
	}
	increase := cmd
	increase.Intent, increase.OperationID, increase.ExpectedRevision = "update", thirdChangeID, 2
	if got, err := w.Change(f.ctx, increase); err != nil || got.Revision != 3 || got.Replayed {
		t.Fatalf("increase = %+v, %v", got, err)
	}
	if got := f.admit(newCall); !got.Admitted || !got.MoneyReserved {
		t.Fatalf("admission after increase = %+v", got)
	}
	audit, found = readAudit(t, f, thirdChangeID)
	if !found || audit.Previous != update.Amounts || audit.Next != cmd.Amounts || audit.CommittedRevision != 3 {
		t.Fatalf("increase audit: %+v found %t", audit, found)
	}
}

func TestFreeSettingsWriterRejectsInvalidAndMissingUpdate(t *testing.T) {
	f := newFixture(t)
	w, port := newSettingsWriter(f)
	good := settingsCommand()
	mutations := map[string]func(*FreeSettingsChange){
		"intent":    func(c *FreeSettingsChange) { c.Intent = "" },
		"mode":      func(c *FreeSettingsChange) { c.Mode = "other" },
		"product":   func(c *FreeSettingsChange) { c.Product = " p " },
		"revision":  func(c *FreeSettingsChange) { c.ExpectedRevision = -1 },
		"amount":    func(c *FreeSettingsChange) { c.Amounts.GlobalMicroEUR = -1 },
		"operation": func(c *FreeSettingsChange) { c.OperationID = "../../bad" },
		"nil UUID":  func(c *FreeSettingsChange) { c.OperationID = "00000000-0000-0000-0000-000000000000" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			cmd := good
			mutate(&cmd)
			if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsInvalid) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	update := good
	update.Intent = "update"
	if _, err := w.Change(f.ctx, update); !errors.Is(err, ErrFreeSettingsConflict) {
		t.Fatalf("missing update = %v", err)
	}
	createWrongRevision := good
	createWrongRevision.ExpectedRevision = 1
	if _, err := w.Change(f.ctx, createWrongRevision); !errors.Is(err, ErrFreeSettingsConflict) {
		t.Fatalf("create wrong revision = %v", err)
	}
	w.Authorizer = nil
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("unbound authorizer = %v", err)
	}
	w.Authorizer = settingsAuthPort{err: errors.New("denied")}
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("denied authorizer = %v", err)
	}
	w.Authorizer = settingsAuthPort{actor: ""}
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("missing actor = %v", err)
	}
	w.Authorizer = settingsAuthPort{actor: " unverified "}
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("uncanonical actor = %v", err)
	}
	w.Authorizer = settingsAuthPort{actor: "verified-founder"}
	w.Keys = nil
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("unbound keys = %v", err)
	}
	w.Keys = port
	w.Clock = nil
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("unbound clock = %v", err)
	}
	w.Clock = settingsClockPort{}
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsInvalid) {
		t.Fatalf("zero clock = %v", err)
	}
	w.Clock = settingsClockPort{when: time.Now()}
	w.DB = nil
	if _, err := w.Change(f.ctx, good); !errors.Is(err, ErrFreeSettingsDenied) {
		t.Fatalf("unbound DB = %v", err)
	}
	if _, found := readSettings(t, f); found {
		t.Fatal("refused command wrote settings")
	}
}

func TestFreeSettingsWriterKeyValidationAndFrozenTarget(t *testing.T) {
	f := newFixture(t)
	w, port := newSettingsWriter(f)
	badKeys := []*record.Key{
		nil, record.NewKeyWithID("bad/path", "id"),
		record.NewKeyWithID("validRoot", 42), record.NewKeyWithID("validRoot", "a/b"),
		record.NewKeyWithID("validRoot", "%2F"),
		record.NewKeyWithParentAndID(record.NewKeyWithID("parent", "p"), "child", "c"),
		record.NewKeyWithParentAndID(record.NewKeyWithID("ext", 42), "child", "c"),
		record.NewKeyWithParentAndID(record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "aicloud"), "nested", "p"), "child", "c"),
	}
	for _, key := range badKeys {
		port.key = key
		if _, err := w.Change(f.ctx, settingsCommand()); !errors.Is(err, ErrFreeSettingsInvalid) {
			t.Fatalf("key %v: %v", key, err)
		}
	}
	port.key = freeSettingsKey()
	port.err = errors.New("key unavailable")
	if _, err := w.Change(f.ctx, settingsCommand()); !errors.Is(err, ErrFreeSettingsInvalid) {
		t.Fatalf("resolver error = %v", err)
	}
	port.err = nil
	ready, release := make(chan struct{}), make(chan struct{})
	w.Authorizer = settingsAuthPort{actor: "verified-founder", ready: ready, wait: release}
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := w.Change(ctx, settingsCommand()); result <- err }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("authorizer barrier not reached")
	}
	port.key.ID = "changed-after-resolution"
	port.key.Parent().ID = "changed-owner-after-resolution"
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, found := readSettings(t, f); !found {
		t.Fatal("target moved after resolver returned")
	}
	if got := port.calls.Load(); got != int32(len(badKeys)+2) {
		t.Fatalf("resolver calls = %d", got)
	}
}

func TestFreeSettingsWriterConflictingAndCorruptReplay(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	cmd := settingsCommand()
	if _, err := w.Change(f.ctx, cmd); err != nil {
		t.Fatal(err)
	}
	changed := cmd
	changed.Amounts.FirstMicroEUR++
	if _, err := w.Change(f.ctx, changed); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("changed replay = %v", err)
	}
	changed = cmd
	changed.Intent = "update"
	if _, err := w.Change(f.ctx, changed); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("changed intent replay = %v", err)
	}
	w.Authorizer = settingsAuthPort{actor: "different-founder"}
	if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("changed actor = %v", err)
	}
	w.Authorizer = settingsAuthPort{actor: "verified-founder"}
	update := cmd
	update.Intent, update.OperationID, update.ExpectedRevision = "update", secondChangeID, 1
	if _, err := w.Change(f.ctx, update); err != nil {
		t.Fatal(err)
	}
	if replay, err := w.Change(f.ctx, cmd); err != nil || !replay.Replayed || replay.Revision != 1 {
		t.Fatalf("old replay after revision advance = %+v, %v", replay, err)
	}
	audit, _ := readAudit(t, f, cmd.OperationID)
	audit.Previous.FirstMicroEUR++ // valid-looking but no longer matches record digest
	type rawAudit dbo4aicloud.FreeSettingsAuditDbo
	f.seed(record.NewKeyWithParentAndID(freeSettingsKey(), dbo4aicloud.FreeSettingsAuditCollection, auditID(cmd.OperationID)), (*rawAudit)(audit))
	if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("corrupt audit = %v", err)
	}
	settings, _ := readSettings(t, f)
	if settings.Revision != 2 {
		t.Fatalf("corrupt replay rewrote settings: %+v", settings)
	}
}

func TestFreeSettingsWriterTrustedModeKeysStaySeparate(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	w.Keys = scopedSettingsKeys{}
	test := settingsCommand()
	if _, err := w.Change(f.ctx, test); err != nil {
		t.Fatal(err)
	}
	live := test
	live.Mode = "live"
	if _, err := w.Change(f.ctx, live); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"test", "live"} {
		key := record.NewKeyWithID("fakeFreeSettings", mode+"-p")
		value := &dbo4aicloud.FreeMoneySettingsDbo{}
		if !f.get(key, value) || value.Revision != 1 {
			t.Fatalf("%s settings = %+v", mode, value)
		}
	}
}

func TestFreeSettingsWriterRevisionOverflowAndStoredMismatch(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	cmd := settingsCommand()
	cmd.Intent, cmd.ExpectedRevision = "update", math.MaxInt64
	f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{V: 1, Product: "p", Revision: 1})
	w.DB = maxRevisionDB{f.db}
	if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsInvalid) {
		t.Fatalf("overflow = %v", err)
	}
	w.DB = f.db
	cmd.ExpectedRevision = 2
	if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsConflict) {
		t.Fatalf("stale revision = %v", err)
	}
	cmd.ExpectedRevision = 1
	f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{V: 1, Product: "other", Revision: 1})
	if _, err := w.Change(f.ctx, cmd); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("stored product = %v", err)
	}
}

// The memory adapter's JSON clone rounds MaxInt64. Inject the boundary after
// its read, where the production decoder would deliver the exact int64.
type maxRevisionDB struct{ dal.DB }
type maxRevisionTx struct{ dal.ReadwriteTransaction }

func (db maxRevisionDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, maxRevisionTx{tx})
	}, opts...)
}

func (tx maxRevisionTx) Get(ctx context.Context, rec record.Record) error {
	err := tx.ReadwriteTransaction.Get(ctx, rec)
	if err == nil && rec.Key().Collection() == "fakeFreeSettings" {
		rec.Data().(*dbo4aicloud.FreeMoneySettingsDbo).Revision = math.MaxInt64
	}
	return err
}

type failAuditDB struct{ dal.DB }
type failAuditTx struct{ dal.ReadwriteTransaction }

func (db failAuditDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, failAuditTx{tx})
	}, opts...)
}

func (tx failAuditTx) Insert(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
	if rec.Key().Collection() == dbo4aicloud.FreeSettingsAuditCollection {
		return errors.New("audit unavailable")
	}
	return tx.ReadwriteTransaction.Insert(ctx, rec, opts...)
}

func TestFreeSettingsWriterAuditFailureRollsBackSettings(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	w.DB = failAuditDB{f.db}
	if _, err := w.Change(f.ctx, settingsCommand()); err == nil {
		t.Fatal("expected audit insert failure")
	}
	if _, found := readSettings(t, f); found {
		t.Fatal("settings committed without audit")
	}
}

type settingsFaultDB struct {
	dal.DB
	readCollection, writeOperation string
}
type settingsFaultTx struct {
	dal.ReadwriteTransaction
	readCollection, writeOperation string
}

func (db settingsFaultDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, settingsFaultTx{tx, db.readCollection, db.writeOperation})
	}, opts...)
}

func (tx settingsFaultTx) Get(ctx context.Context, rec record.Record) error {
	if rec.Key().Collection() == tx.readCollection {
		return errors.New("injected read failure")
	}
	return tx.ReadwriteTransaction.Get(ctx, rec)
}

func (tx settingsFaultTx) Set(ctx context.Context, rec record.Record) error {
	if tx.writeOperation == "set" {
		return errors.New("injected set failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, rec)
}

func (tx settingsFaultTx) Insert(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
	if tx.writeOperation == "insert-settings" && rec.Key().Collection() == "fakeFreeSettings" {
		return errors.New("injected settings insert failure")
	}
	return tx.ReadwriteTransaction.Insert(ctx, rec, opts...)
}

func TestFreeSettingsWriterDALFailuresAndSameRevisionMismatch(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	for _, collection := range []string{dbo4aicloud.FreeSettingsAuditCollection, "fakeFreeSettings"} {
		w.DB = settingsFaultDB{DB: f.db, readCollection: collection}
		if _, err := w.Change(f.ctx, settingsCommand()); err == nil {
			t.Fatalf("read %s should fail", collection)
		}
	}
	w.DB = settingsFaultDB{DB: f.db, writeOperation: "insert-settings"}
	if _, err := w.Change(f.ctx, settingsCommand()); err == nil {
		t.Fatal("settings insert should fail")
	}
	if _, found := readSettings(t, f); found {
		t.Fatal("failed insert wrote settings")
	}
	w.DB = f.db
	if _, err := w.Change(f.ctx, settingsCommand()); err != nil {
		t.Fatal(err)
	}
	update := settingsCommand()
	update.Intent, update.OperationID, update.ExpectedRevision = "update", secondChangeID, 1
	w.DB = settingsFaultDB{DB: f.db, writeOperation: "set"}
	if _, err := w.Change(f.ctx, update); err == nil {
		t.Fatal("settings set should fail")
	}
	if _, found := readAudit(t, f, secondChangeID); found {
		t.Fatal("failed set wrote audit")
	}
	w.DB = f.db
	f.seed(freeSettingsKey(), &dbo4aicloud.FreeMoneySettingsDbo{V: 1, Product: "p", Revision: 1, FirstMicroEUR: 999})
	if _, err := w.Change(f.ctx, settingsCommand()); !errors.Is(err, ErrFreeSettingsCorrupt) {
		t.Fatalf("same-revision altered settings = %v", err)
	}
}

func TestFreeSettingsWriterClockAndCommandSnapshot(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	w.Clock = settingsClockPort{when: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
	if _, err := w.Change(f.ctx, settingsCommand()); !errors.Is(err, ErrFreeSettingsInvalid) {
		t.Fatalf("out-of-range clock = %v", err)
	}
	var calls atomic.Int32
	w.Clock = settingsClockPort{when: time.Date(2026, 10, 6, 1, 2, 3, 987654321, time.UTC), calls: &calls}
	ready, release := make(chan struct{}), make(chan struct{})
	w.Authorizer = settingsAuthPort{actor: "verified-founder", ready: ready, wait: release}
	cmd := settingsCommand()
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := w.Change(ctx, cmd); result <- err }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("snapshot barrier not reached")
	}
	cmd.Intent = "update"
	cmd.Amounts.FirstMicroEUR = 999
	cmd.OperationID = secondChangeID
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("clock calls = %d", calls.Load())
	}
	audit, found := readAudit(t, f, firstChangeID)
	if !found || audit.Next.FirstMicroEUR != 100 || audit.Intent != "create" || audit.At.Nanosecond() != 987654000 {
		t.Fatalf("command was not frozen: %+v found %t", audit, found)
	}
}

type settingsReadBarrier struct {
	reads atomic.Int32
	ready chan struct{}
	goOn  chan struct{}
}
type barrierSettingsDB struct {
	dal.DB
	b *settingsReadBarrier
}
type barrierSettingsTx struct {
	dal.ReadwriteTransaction
	b *settingsReadBarrier
}

func (db barrierSettingsDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, barrierSettingsTx{tx, db.b})
	}, opts...)
}

func (tx barrierSettingsTx) Get(ctx context.Context, rec record.Record) error {
	err := tx.ReadwriteTransaction.Get(ctx, rec)
	if rec.Key().Collection() == "fakeFreeSettings" && tx.b.reads.Add(1) <= 2 {
		tx.b.ready <- struct{}{}
		select {
		case <-tx.b.goOn:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func TestFreeSettingsWriterConcurrentCreateOneWins(t *testing.T) {
	f := newFixture(t)
	w, _ := newSettingsWriter(f)
	b := &settingsReadBarrier{ready: make(chan struct{}, 2), goOn: make(chan struct{})}
	w.DB = barrierSettingsDB{f.db, b}
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	commands := []FreeSettingsChange{settingsCommand(), settingsCommand()}
	commands[1].OperationID = secondChangeID
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range commands {
		wg.Add(1)
		go func(i int) { defer wg.Done(); _, errs[i] = w.Change(ctx, commands[i]) }(i)
	}
	for range 2 {
		select {
		case <-b.ready:
		case <-ctx.Done():
			t.Fatal("concurrent reads not reached")
		}
	}
	close(b.goOn)
	wg.Wait()
	commits, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			commits++
		case errors.Is(err, ErrFreeSettingsConflict):
			conflicts++
		default:
			t.Fatalf("unexpected result: %v", err)
		}
	}
	if commits != 1 || conflicts != 1 {
		t.Fatalf("results = %v", errs)
	}
	settings, _ := readSettings(t, f)
	if settings.Revision != 1 {
		t.Fatalf("revision = %d", settings.Revision)
	}
}

type retrySettingsDB struct {
	dal.DB
	afterFirst func()
	audits     []dbo4aicloud.FreeSettingsAuditDbo
	paths      []string
}
type captureSettingsTx struct {
	dal.ReadwriteTransaction
	owner *retrySettingsDB
}

func (db *retrySettingsDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	forced := errors.New("force callback retry")
	firstErr := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := worker(ctx, captureSettingsTx{tx, db}); err != nil {
			return err
		}
		return forced // rollback all first-attempt writes
	}, opts...)
	if !errors.Is(firstErr, forced) {
		return firstErr
	}
	db.afterFirst()
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, captureSettingsTx{tx, db})
	}, opts...)
}

func (tx captureSettingsTx) Insert(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
	if rec.Key().Collection() == dbo4aicloud.FreeSettingsAuditCollection {
		tx.owner.audits = append(tx.owner.audits, *rec.Data().(*dbo4aicloud.FreeSettingsAuditDbo))
		tx.owner.paths = append(tx.owner.paths, rec.Key().String())
	}
	return tx.ReadwriteTransaction.Insert(ctx, rec, opts...)
}

func TestFreeSettingsWriterRetryUsesFrozenScopeDigestAndClock(t *testing.T) {
	f := newFixture(t)
	w, port := newSettingsWriter(f)
	var clockCalls atomic.Int32
	w.Clock = settingsClockPort{when: time.Date(2026, 10, 6, 1, 2, 3, 123456789, time.UTC), calls: &clockCalls}
	db := &retrySettingsDB{DB: f.db}
	db.afterFirst = func() { port.key.ID = "changed-on-retry" }
	w.DB = db
	result, err := w.Change(f.ctx, settingsCommand())
	if err != nil || result.Revision != 1 || result.Replayed {
		t.Fatalf("retry result = %+v, %v", result, err)
	}
	if port.calls.Load() != 1 || clockCalls.Load() != 1 || len(db.audits) != 2 || len(db.paths) != 2 ||
		db.paths[0] != db.paths[1] || db.audits[0] != db.audits[1] || db.audits[0].At != result.At {
		t.Fatalf("retry changed frozen authority: keycalls=%d clockcalls=%d paths=%v audits=%+v", port.calls.Load(), clockCalls.Load(), db.paths, db.audits)
	}
	if _, found := readSettings(t, f); !found {
		t.Fatal("retry did not commit settings")
	}
	if _, found := readAudit(t, f, firstChangeID); !found {
		t.Fatal("retry did not commit audit")
	}
	if found := f.get(record.NewKeyWithID("fakeFreeSettings", "changed-on-retry"), &dbo4aicloud.FreeMoneySettingsDbo{}); found {
		t.Fatal("resolver-owned key mutation redirected retry")
	}
}
