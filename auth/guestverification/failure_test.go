// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

type traceDB struct {
	dal.DB
	reads, writes, failRead, failWrite int
	recordError                        bool
}
type traceTx struct {
	dal.ReadwriteTransaction
	owner *traceDB
}

func (db *traceDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return work(ctx, &traceTx{tx, db}) }, opts...)
}
func (tx *traceTx) Get(ctx context.Context, r record.Record) error {
	tx.owner.reads++
	if tx.owner.reads == tx.owner.failRead && !tx.owner.recordError {
		return errors.New("private storage read failure")
	}
	err := tx.ReadwriteTransaction.Get(ctx, r)
	if tx.owner.reads == tx.owner.failRead && tx.owner.recordError {
		r.SetError(errors.New("private per-record decode failure"))
		return nil
	}
	return err
}
func (tx *traceTx) GetMulti(ctx context.Context, rs []record.Record) error {
	for _, r := range rs {
		if err := tx.Get(ctx, r); err != nil && !record.IsNotFound(err) {
			return err
		}
	}
	return nil
}
func (tx *traceTx) Set(ctx context.Context, r record.Record) error {
	tx.owner.writes++
	if tx.owner.writes == tx.owner.failWrite {
		return errors.New("private storage write failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}
func (tx *traceTx) Delete(ctx context.Context, k *record.Key) error {
	tx.owner.writes++
	if tx.owner.writes == tx.owner.failWrite {
		return errors.New("private storage delete failure")
	}
	return tx.ReadwriteTransaction.Delete(ctx, k)
}

type actionFixture struct {
	fixture *fixture
	run     func() error
}

func commandFixture(t *testing.T, kind string) actionFixture {
	t.Helper()
	f := newFixture(t)
	e := f.bind(t, "faultpaths", false)
	ctx := context.Background()
	begin := c.Begin{RequestID: reqID("new-begin"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+55555"}
	if kind == "begin" {
		return actionFixture{f, func() error { _, err := f.service.Begin(ctx, e, begin); return err }}
	}
	var contactResult c.ContactValueResult
	if kind == "collect" || kind == "replace" || kind == "collect-retry" || kind == "contact-current" || kind == "contact-begin" || kind == "contact-proof" || kind == "contact-confirm" || kind == "contact-confirm-retry" {
		collect := c.Collect{RequestID: reqID("collect"), Channel: c.Phone, Contact: "+55555", ExpiresAt: f.binding(t, e).Until}
		work := func() error {
			return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				p, out, err := a.PrepareCollect(ctx, e, collect)
				if err != nil {
					return err
				}
				contactResult = out
				return a.Apply(ctx, p)
			})
		}
		if kind == "collect" {
			return actionFixture{f, work}
		}
		if err := work(); err != nil {
			t.Fatal(err)
		}
		if kind == "replace" {
			collect.ReplaceHandle = contactResult.Current.Handle
			collect.ExpectedGeneration = 1
			collect.Contact = "+55556"
			collect.RequestID = reqID("replace")
			return actionFixture{f, work}
		}
		if kind == "collect-retry" {
			return actionFixture{f, work}
		}
		if kind == "contact-current" {
			return actionFixture{f, func() error {
				return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
					_, err := a.CurrentContact(ctx, e, contactResult.Current.Handle)
					return err
				})
			}}
		}
		begin.Purpose = c.VerifyContact
		begin.Contact = ""
		begin.ContactHandle = contactResult.Current.Handle
		if kind == "contact-begin" {
			return actionFixture{f, func() error { _, err := f.service.Begin(ctx, e, begin); return err }}
		}
	}
	r, err := f.service.Begin(ctx, e, begin)
	if err != nil {
		t.Fatal(err)
	}
	if kind == "begin-retry" {
		return actionFixture{f, func() error { _, err := f.service.Begin(ctx, e, begin); return err }}
	}
	if kind == "resend" || kind == "resend-retry" {
		f.clock.add(time.Minute)
		request := c.Resend{RequestID: reqID("resend"), Challenge: r.Challenge}
		work := func() error { _, err := f.service.Resend(ctx, e, request); return err }
		if kind == "resend-retry" {
			if err = work(); err != nil {
				t.Fatal(err)
			}
		}
		return actionFixture{f, work}
	}
	confirm := c.Confirm{RequestID: reqID("new-confirm"), Challenge: r.Challenge, Code: f.sender.code("+55555")}
	if kind == "confirm" || kind == "contact-confirm" {
		return actionFixture{f, func() error { _, err := f.service.Confirm(ctx, e, confirm); return err }}
	}
	confirmation, err := f.service.Confirm(ctx, e, confirm)
	if err != nil {
		t.Fatal(err)
	}
	if kind == "confirm-retry" || kind == "contact-confirm-retry" {
		return actionFixture{f, func() error { _, err := f.service.Confirm(ctx, e, confirm); return err }}
	}
	if kind == "contact-proof" {
		return actionFixture{f, func() error {
			return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				_, err := a.CurrentContactProof(ctx, e, contactResult.Current.Handle, confirmation.ProofID)
				return err
			})
		}}
	}
	if kind == "identity-current" {
		return actionFixture{f, func() error {
			return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, e); return err })
		}}
	}
	var proof c.Proof
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		var err error
		proof, err = a.CurrentIdentity(ctx, e)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	switch kind {
	case "revoke-proof":
		return actionFixture{f, func() error {
			return f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "proof", Scope: proof.Scope, ID: proof.ID, ExpectedGeneration: 1})
		}}
	case "revoke-subject":
		return actionFixture{f, func() error {
			return f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "subject", Scope: proof.Scope, ID: proof.Subject, ExpectedGeneration: 1})
		}}
	case "revoke-session":
		return actionFixture{f, func() error {
			b := f.binding(t, e)
			return f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "session", Scope: b.Scope, ID: f.service.digest("session", b.Scope, b.Session), ExpectedGeneration: 1})
		}}
	case "revoke-scope":
		return actionFixture{f, func() error {
			return f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "scope", Scope: proof.Scope, ExpectedGeneration: 1})
		}}
	case "floor":
		next := f.floor
		next.Generation = 2
		return actionFixture{f, func() error { return f.service.InstallFloor(ctx, evidence{"operator"}, 1, next) }}
	case "sweep":
		f.clock.add(2 * time.Hour)
		return actionFixture{f, func() error {
			_, err := f.service.Sweep(ctx, evidence{"operator"}, Sweep{Collection: "proofs", Limit: 100, BudgetMillis: 2000})
			return err
		}}
	}
	t.Fatalf("unknown command fixture %s", kind)
	return actionFixture{}
}

// Every actual DAL read/write failure position of each command must fail closed
// and roll back. This exercises the native transaction topology, not hand-built
// success DTOs or replacement in-memory authority.
func TestCommandStorageFailuresAreAtomic(t *testing.T) {
	for _, kind := range []string{"begin", "begin-retry", "resend", "resend-retry", "confirm", "confirm-retry", "collect", "collect-retry", "replace", "contact-current", "contact-begin", "contact-confirm", "contact-confirm-retry", "contact-proof", "identity-current", "revoke-session", "revoke-proof", "revoke-subject", "revoke-scope", "floor", "sweep"} {
		t.Run(kind, func(t *testing.T) {
			baseline := commandFixture(t, kind)
			trace := &traceDB{DB: baseline.fixture.db}
			baseline.fixture.service.db = trace
			if err := baseline.run(); err != nil {
				t.Fatal("baseline", err)
			}
			for _, mode := range []string{"read", "record-error", "write"} {
				total := trace.reads
				if mode == "write" {
					total = trace.writes
				}
				for n := 1; n <= total; n++ {
					t.Run(fmt.Sprintf("%s-%d", mode, n), func(t *testing.T) {
						fixture := commandFixture(t, kind)
						before := fixture.fixture.sender.calls()
						fault := &traceDB{DB: fixture.fixture.db}
						if mode == "read" || mode == "record-error" {
							fault.failRead = n
							fault.recordError = mode == "record-error"
						} else {
							fault.failWrite = n
						}
						fixture.fixture.service.db = fault
						if err := fixture.run(); err == nil {
							t.Fatal("storage failure was accepted")
						}
						if fixture.fixture.sender.calls() != before {
							t.Fatal("failed transaction sent a code")
						}
					})
				}
			}
		})
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestConstructionNormalizationAndRandomFailure(t *testing.T) {
	f := newFixture(t)
	for _, change := range []func(*Config, *Ports){func(c *Config, _ *Ports) { c.Issuer = "bad space" }, func(c *Config, _ *Ports) { c.AliasKey = nil }, func(c *Config, _ *Ports) { c.CodeKey = nil }, func(c *Config, _ *Ports) { c.ActiveKey = "absent" }, func(c *Config, _ *Ports) { c.EncryptionKeys = map[string][]byte{"bad space": make([]byte, 32)} }, func(c *Config, _ *Ports) { c.EncryptionKeys = map[string][]byte{"short": {1}} }, func(_ *Config, p *Ports) { p.Authenticator = nil }, func(_ *Config, p *Ports) { p.Floor = nil }, func(_ *Config, p *Ports) { p.Operator = nil }} {
		config := f.config
		ports := f.ports
		change(&config, &ports)
		if _, err := New(f.db, config, ports); !errors.Is(err, c.ErrInvalid) {
			t.Fatal("invalid constructor accepted", err)
		}
	}
	if _, err := New(nil, f.config, f.ports); !errors.Is(err, c.ErrInvalid) {
		t.Fatal(err)
	}
	ports := f.ports
	ports.Now = nil
	ports.Random = nil
	if _, err := New(f.db, f.config, ports); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		ch    c.Channel
		value string
	}{{c.Phone, "123"}, {c.Phone, "+01"}, {c.Phone, "+12 34"}, {c.Email, "Name <a@example.test>"}, {c.Email, "a@b"}, {"other", "a@example.test"}} {
		if _, err := normalize(v.ch, v.value); err == nil {
			t.Fatal("invalid contact accepted", v)
		}
	}
	if got, err := normalize(c.Email, " A@EXAMPLE.Test "); err != nil || got != "a@example.test" {
		t.Fatal(got, err)
	}
	f.service.ports.Random = failReader{}
	if _, err := f.service.randomID(); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := f.service.code(); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := f.service.seal("private", "aad"); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
	f.service.ports.Random = bytes.NewReader(make([]byte, 64))
	encrypted, err := f.service.seal("private", "aad")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.open(encrypted, "wrong-aad"); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err = f.service.open(sealed{Key: "missing", Data: "00"}, "aad"); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err = f.service.open(sealed{Key: "k1", Data: "!"}, "aad"); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal(err)
	}
}
