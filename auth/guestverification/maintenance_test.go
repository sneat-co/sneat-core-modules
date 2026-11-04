// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func TestFloorAndRevocationGenerationBoundaries(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		_, err := (DALFloorReader{}).Current(ctx, a.tx, "bad realm")
		return err
	})
	assertDenied(t, err)
	if err = f.service.InstallFloor(ctx, evidence{"operator"}, -1, f.floor); err == nil {
		t.Fatal("invalid floor expected generation")
	}
	if err = f.service.InstallFloor(ctx, evidence{"operator"}, 0, f.floor); !errors.Is(err, c.ErrConflict) {
		t.Fatal("stale floor generation", err)
	}
	config := f.config
	config.Realm = "newrealm"
	service, err := New(f.db, config, f.ports)
	if err != nil {
		t.Fatal(err)
	}
	service.db = &faultDB{DB: f.db, failWrite: 1}
	assertDenied(t, service.InstallFloor(ctx, evidence{"operator"}, 0, f.floor))
	if err = f.service.Revoke(ctx, evidence{"operator"}, Revoke{}); !errors.Is(err, c.ErrInvalid) {
		t.Fatal(err)
	}
	assertDenied(t, f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "unknown", Scope: "scope", ExpectedGeneration: 1}))
	for _, kind := range []string{"session", "proof", "subject"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			e := f.bind(t, "revoke-bounds", false)
			p := f.establish(t, e, c.Phone, "+3333")
			b := f.binding(t, e)
			id := p.ID
			switch kind {
			case "session":
				id = f.service.digest("session", b.Scope, b.Session)
			case "subject":
				id = p.Subject
			}
			r := Revoke{Kind: kind, Scope: p.Scope, ID: id, ExpectedGeneration: 2}
			if err := f.service.Revoke(ctx, evidence{"operator"}, r); !errors.Is(err, c.ErrConflict) {
				t.Fatal(err)
			}
			max := int64(^uint64(0) >> 1)
			switch kind {
			case "session":
				v := readState[session](t, f, "sessions", id)
				v.Generation = max
				writeState(t, f, "sessions", id, v)
			case "proof":
				v := readState[proof](t, f, "proofs", id)
				v.Value.Generation = max
				writeState(t, f, "proofs", id, v)
			case "subject":
				v := readState[subject](t, f, "subjects", id)
				v.Generation = max
				writeState(t, f, "subjects", id, v)
			}
			r.ExpectedGeneration = max
			if err := f.service.Revoke(ctx, evidence{"operator"}, r); !errors.Is(err, c.ErrConflict) {
				t.Fatal("generation wrapped", err)
			}
		})
	}
	r := Revoke{Kind: "scope", Scope: "closed-scope", ExpectedGeneration: 1}
	if err = f.service.Revoke(ctx, evidence{"operator"}, r); err != nil {
		t.Fatal(err)
	}
	if err = f.service.Revoke(ctx, evidence{"operator"}, r); !errors.Is(err, c.ErrConflict) {
		t.Fatal(err)
	}
}

type queryFaultDB struct {
	dal.DB
	mode string
}
type queryFaultReader struct {
	dal.RecordsReader
	mode string
}

func (db queryFaultDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if db.mode == "error" {
		return nil, errors.New("private query failure")
	}
	r, err := db.DB.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return nil, err
	}
	return queryFaultReader{r, db.mode}, nil
}
func (r queryFaultReader) Next() (record.Record, error) {
	v, err := r.RecordsReader.Next()
	if err == nil && r.mode == "invalid-key" {
		return record.NewRecordWithData(record.NewKeyWithParentAndID(v.Key().Parent(), v.Key().Collection(), 123), v.Data()), nil
	}
	return v, err
}

type changingFloor struct {
	base  c.FloorReader
	calls int
}

func (f *changingFloor) Current(ctx context.Context, tx dal.ReadSession, realm string) (c.Floor, error) {
	v, err := f.base.Current(ctx, tx, realm)
	f.calls++
	if f.calls > 1 {
		v.Generation++
	}
	return v, err
}
func TestSweepClosedScopeCursorsQueryFailuresAndCohortChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	operator := evidence{"operator"}
	for _, r := range []Sweep{{Collection: "subjects", Limit: 1, BudgetMillis: 20}, {Collection: "challenges", Limit: 0, BudgetMillis: 20}, {Collection: "challenges", Limit: 1, BudgetMillis: 1}} {
		_, err := f.service.Sweep(ctx, operator, r)
		assertDenied(t, err)
	}
	for _, cursor := range []string{string(make([]byte, 2049)), "!", hex.EncodeToString([]byte("{"))} {
		_, err := f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Cursor: cursor, Limit: 1, BudgetMillis: 20})
		assertDenied(t, err)
	}
	e := f.bind(t, "sweep-invalid", false)
	for i, phone := range []string{"+100", "+101"} {
		if _, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID(fmt.Sprint(i)), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: phone}); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"error", "invalid-key"} {
		f.service.db = queryFaultDB{f.db, mode}
		_, err := f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
		assertDenied(t, err)
	}
	f.service.db = f.db
	out, err := f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
	if err != nil || out.Cursor == "" {
		t.Fatal(out, err)
	}
	f.clock.add(11 * time.Minute)
	_, err = f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Cursor: out.Cursor, Limit: 1, BudgetMillis: 2000})
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal("expired cursor accepted", err)
	}
	f.service.ports.Random = failReader{}
	_, err = f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
	if !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("cursor encryption failed open", err)
	}
	f.service.ports.Floor = &changingFloor{base: DALFloorReader{}}
	_, err = f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal("cohort changed during sweep", err)
	}
	f.service.ports.Floor = DALFloorReader{}
	f.floor.Cleanup = false
	f.put(t, floorKey("test"), &f.floor)
	_, err = f.service.Sweep(ctx, operator, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
	if !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("unqualified cleanup ran", err)
	}
}

func TestEachCleanupRecordFamilyRedactsBeforeDeleteAndRejectsFaults(t *testing.T) {
	for _, collection := range []string{"challenges", "sessions", "proofs", "contactValues", "receipts"} {
		t.Run(collection, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			e := f.bind(t, "cleanup-families", false)
			b := f.binding(t, e)
			id := "record"
			switch collection {
			case "challenges":
				writeState(t, f, collection, id, challenge{Binding: b, ExpiresAt: f.clock.now().Add(-time.Minute), CodeHash: "keyed-code", Secret: sealed{Key: "k1", Data: "encrypted"}})
			case "sessions":
				writeState(t, f, collection, id, session{Binding: b, Generation: 1})
				f.clock.add(2 * time.Hour)
			case "proofs":
				writeState(t, f, collection, id, proof{Value: c.Proof{ExpiresAt: f.clock.now().Add(-time.Minute)}})
			case "contactValues":
				writeState(t, f, collection, id, contact{Scope: b.Scope, Custody: b.Custody, Value: c.ContactValue{Handle: id, ExpiresAt: f.clock.now().Add(-time.Minute)}, Secret: sealed{Key: "k1", Data: "encrypted"}})
			case "receipts":
				writeState(t, f, collection, id, receipt{})
			}
			if err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				changed := false
				return a.sweepOne(ctx, collection, id, &changed)
			}); err != nil {
				t.Fatal(err)
			}
			for _, recordError := range []bool{false, true} {
				fault := &traceDB{DB: f.db, failRead: 1, recordError: recordError}
				f.service.db = fault
				err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
					changed := false
					return a.sweepOne(ctx, collection, id, &changed)
				})
				assertDenied(t, err)
			}
			f.service.db = f.db
			if collection == "receipts" {
				rawEnvelope(t, f, collection, id, func(v *envelope) { v.Version = 2 })
				err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
					changed := false
					return a.sweepOne(ctx, collection, id, &changed)
				})
				assertDenied(t, err)
			}
			if err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				changed := false
				return a.sweepOne(ctx, collection, "missing", &changed)
			}); err != nil {
				t.Fatal("missing cleanup record", err)
			}
		})
	}
}

func TestWriteFailureCannotCommitWhenConsumerIgnoresError(t *testing.T) {
	for _, method := range []string{"set-multi", "delete-multi"} {
		t.Run(method, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			key := fixtureKey("guest_test_surface", "held")
			f.put(t, key, &struct{ Held bool }{true})
			fault := &traceDB{DB: f.db, failWrite: 1}
			f.service.db = fault
			err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				if method == "set-multi" {
					_ = a.Transaction().SetMulti(ctx, []record.Record{record.NewRecordWithData(key, &struct{ Held bool }{false})})
				} else {
					_ = a.Transaction().DeleteMulti(ctx, []*record.Key{key})
				}
				return nil
			})
			assertDenied(t, err)
			r := &struct{ Held bool }{}
			if err = f.db.Get(ctx, record.NewRecordWithData(key, r)); err != nil || !r.Held {
				t.Fatal("ignored write failure committed", err)
			}
		})
	}
}

func TestPrematureEncryptionKeyRetirementAndShortCredentialDeadline(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "retiring", false)
	r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("retiring-begin"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+7000"})
	if err != nil {
		t.Fatal(err)
	}
	config := f.config
	config.ActiveKey = "k2"
	config.EncryptionKeys = map[string][]byte{"k2": bytes.Repeat([]byte{4}, 32)}
	service, err := New(f.db, config, f.ports)
	if err != nil {
		t.Fatal(err)
	}
	floor := f.floor
	floor.Generation = 2
	floor.ActiveKey = "k2"
	if err = service.InstallFloor(ctx, evidence{"operator"}, 1, floor); err != nil {
		t.Fatal(err)
	}
	f.clock.add(time.Minute)
	before := f.sender.calls()
	_, err = service.Resend(ctx, e, c.Resend{RequestID: reqID("missing-retiring-key"), Challenge: r.Challenge})
	if !errors.Is(err, c.ErrUnavailable) || f.sender.calls() != before {
		t.Fatal("missing retiring key did not fail closed", err)
	}
	f = newFixture(t)
	e = f.bind(t, "short", false)
	b := f.binding(t, e)
	b.Until = f.clock.now().Add(30 * time.Second)
	b.ContactUntil = b.Until
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	r, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("short"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+7001"})
	if err != nil || r.ExpiresInSeconds != 30 {
		t.Fatal("challenge exceeded remaining authority", r, err)
	}
	signed := f.bind(t, "signed-identity", true)
	_, err = f.service.Begin(ctx, signed, c.Begin{RequestID: reqID("signed-guest-identity"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+7002"})
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("signed identity converted into guest", err)
	}
}

func TestAcceptedContactRetryFailsClosedWhenItsCurrentSlotIsMissing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "missing-slot", false)
	b := f.binding(t, e)
	r := c.Collect{RequestID: reqID("contact-slot"), Channel: c.Phone, Contact: "+7111", ExpiresAt: b.ContactUntil}
	collect := func() error {
		return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
			p, _, err := a.PrepareCollect(ctx, e, r)
			if err != nil {
				return err
			}
			return a.Apply(ctx, p)
		})
	}
	if err := collect(); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		return a.Transaction().Delete(ctx, f.service.key("contactSlots", f.service.digest("contact-slot", b.Scope, b.Custody, c.Phone)))
	}); err != nil {
		t.Fatal(err)
	}
	if err := collect(); !errors.Is(err, c.ErrDenied) {
		t.Fatal("missing current contact slot recreated from old receipt", err)
	}
}
