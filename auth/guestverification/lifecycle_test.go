// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func TestRevocationFloorDrainAndKeyRotation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "rotate", false)
	r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("rotate-begin"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+12340"})
	if err != nil {
		t.Fatal(err)
	}
	config := f.config
	config.ActiveKey = "k2"
	config.EncryptionKeys = map[string][]byte{"k1": bytes.Repeat([]byte{3}, 32), "k2": bytes.Repeat([]byte{4}, 32)}
	newService, err := New(f.db, config, f.ports)
	if err != nil {
		t.Fatal(err)
	}
	next := f.floor
	next.Generation = 2
	next.ActiveKey = "k2"
	if err = newService.InstallFloor(ctx, evidence{"operator"}, 1, next); err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("old-binary"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+12340"}); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("old active-key writer survived floor change", err)
	}
	f.clock.add(time.Minute)
	if _, err = newService.Resend(ctx, e, c.Resend{RequestID: reqID("rotated-resend"), Challenge: r.Challenge}); err != nil {
		t.Fatal("retiring key could not read accepted old challenge", err)
	}
	confirmed, err := newService.Confirm(ctx, e, c.Confirm{RequestID: reqID("rotate-confirm"), Challenge: r.Challenge, Code: f.sender.code("+12340")})
	if err != nil || confirmed.Outcome != "confirmed" {
		t.Fatal(confirmed, err)
	}
	var p c.Proof
	err = newService.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		var er error
		p, er = a.CurrentIdentity(ctx, e)
		return er
	})
	if err != nil {
		t.Fatal(err)
	}
	next.Generation = 3
	next.Writers = false
	if err = newService.InstallFloor(ctx, evidence{"operator"}, 2, next); err != nil {
		t.Fatal(err)
	}
	if _, err = newService.Begin(ctx, e, c.Begin{RequestID: reqID("drained-write"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+12340"}); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("drain allowed write", err)
	}
	err = newService.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		current, err := a.CurrentIdentity(ctx, e)
		if err == nil && current.Subject != p.Subject {
			t.Fatal("rotation changed identity")
		}
		return err
	})
	if err != nil {
		t.Fatal("drained reader unavailable", err)
	}
	if err = newService.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "proof", Scope: p.Scope, ID: p.ID, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	err = newService.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, e); return err })
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("revoked proof authorized", err)
	}
	if err = newService.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "subject", Scope: p.Scope, ID: p.Subject, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	if err = newService.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "subject", Scope: p.Scope, ID: p.Subject, ExpectedGeneration: 1}); !errors.Is(err, c.ErrConflict) {
		t.Fatal("revocation CAS ignored", err)
	}
	if err = newService.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "scope", Scope: p.Scope, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	err = newService.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, e); return err })
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("retired scope reopened", err)
	}
}

func TestScopedCleanupDenialFirstCursorAndNonreuse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "cleanup", false)
	b := f.binding(t, e)
	for i, phone := range []string{"+1000", "+1001", "+1002"} {
		_, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID(phone), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: phone})
		if err != nil {
			t.Fatal(i, err)
		}
	}
	f.clock.add(11 * time.Minute)
	out, err := f.service.Sweep(ctx, evidence{"operator"}, Sweep{Collection: "challenges", Limit: 1, BudgetMillis: 2000})
	if err != nil || out.Changed != 1 || out.Cursor == "" {
		t.Fatal(out, err)
	}
	if strings.Contains(out.Cursor, b.Session) {
		t.Fatal("plaintext cursor custody leaked")
	}
	if _, err = f.service.Sweep(ctx, evidence{"operator"}, Sweep{Collection: "proofs", Cursor: out.Cursor, Limit: 1, BudgetMillis: 2000}); err == nil {
		t.Fatal("cursor crossed collection")
	}
	for out.Cursor != "" {
		out, err = f.service.Sweep(ctx, evidence{"operator"}, Sweep{Collection: "challenges", Cursor: out.Cursor, Limit: 1, BudgetMillis: 2000})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Secret material is gone even though accepted retry metadata still exists.
	var ids []string
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		var v session
		_, err := a.load(ctx, "sessions", f.service.digest("session", b.Scope, b.Session), &v)
		if err != nil {
			return err
		}
		ids = append(ids, f.service.digest("session", b.Scope, b.Session))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(80 * time.Hour)
	for _, collection := range []string{"sessions", "challenges", "proofs", "contactValues", "receipts", "limits", "contactSlots"} {
		for pass := 0; pass < 2; pass++ {
			result, err := f.service.Sweep(ctx, evidence{"operator"}, Sweep{Collection: collection, Limit: 100, BudgetMillis: 2000})
			if err != nil {
				t.Fatal(collection, err)
			}
			if result.Examined > 100 {
				t.Fatal("cleanup exceeded bound")
			}
		}
	}
	// Even a mistakenly reissued credential cannot reuse retired Visitor custody.
	b.Until = f.clock.now().Add(time.Hour)
	b.ContactUntil = b.Until
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	if _, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("resurrection"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+1000"}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("expired session custody resurrected", ids, err)
	}
	if _, err = f.service.Sweep(ctx, evidence{"not-operator"}, Sweep{Collection: "receipts", Limit: 1, BudgetMillis: 100}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("unowned sweep accepted", err)
	}
}

type faultDB struct {
	dal.DB
	failWrite      int
	unknown, retry bool
	armed          atomic.Bool
}
type faultTx struct {
	dal.ReadwriteTransaction
	count int
	limit int
}

func (tx *faultTx) Set(ctx context.Context, r record.Record) error {
	tx.count++
	if tx.count == tx.limit {
		return errors.New("private fixture write failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}
func (db *faultDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	if db.retry && db.armed.CompareAndSwap(true, false) {
		_ = db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := work(ctx, tx); err != nil {
				return err
			}
			return errors.New("retry aborted attempt")
		}, opts...)
	}
	err := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return work(ctx, &faultTx{ReadwriteTransaction: tx, limit: db.failWrite})
	}, opts...)
	if err == nil && db.unknown && db.armed.CompareAndSwap(true, false) {
		return errors.New("private commit acknowledgment lost")
	}
	return err
}
func TestRollbackUnknownCommitAndNativeRetryDelivery(t *testing.T) {
	for _, mode := range []string{"rollback", "unknown", "retry"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			e := f.bind(t, "fault", false)
			wrapper := &faultDB{DB: f.db}
			wrapper.armed.Store(true)
			switch mode {
			case "rollback":
				wrapper.failWrite = 3
			case "unknown":
				wrapper.unknown = true
			case "retry":
				wrapper.retry = true
			}
			f.service.db = wrapper
			r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("fault-start"), Channel: c.Email, Purpose: c.EstablishIdentity, Contact: "fault@example.test"})
			if mode == "retry" {
				if err != nil || r.Challenge == "" || f.sender.calls() != 1 {
					t.Fatal("retried attempt sent incorrectly", r, err)
				}
				return
			}
			if err == nil || r.Challenge != "" || f.sender.calls() != 0 {
				t.Fatal("failed/unknown commit published result or sent", r, err)
			}
			wrapper.failWrite = 0
			r, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("fault-start"), Channel: c.Email, Purpose: c.EstablishIdentity, Contact: "fault@example.test"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "rollback" {
				if f.sender.calls() != 1 {
					t.Fatal("rolled-back reservation blocked safe retry")
				}
			} else {
				if f.sender.calls() != 0 {
					t.Fatal("unknown commit retry resent")
				}
				f.clock.add(time.Minute)
				if _, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("explicit-resend"), Challenge: r.Challenge}); err != nil || f.sender.calls() != 1 {
					t.Fatal("explicit resend failed", err)
				}
			}
		})
	}
}

func TestAttemptBindingAndConsumerAtomicPreparedProof(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "seam", false)
	r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("seam-start"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+5678"})
	if err != nil {
		t.Fatal(err)
	}
	var saved *Plan
	var attempt *Attempt
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		p, result, err := a.PrepareConsume(ctx, e, c.Confirm{RequestID: reqID("seam-confirm"), Challenge: r.Challenge, Code: f.sender.code("+5678")})
		if err != nil {
			return err
		}
		fact, err := a.PreparedProof(p)
		if err != nil || fact.Subject == "" || fact.ID != result.ProofID {
			t.Fatal("consumer cannot prepare canonical linkage atomically", fact, err)
		}
		attempt = a
		saved = p
		if _, _, err = a.PrepareBegin(ctx, e, c.Begin{}); !errors.Is(err, c.ErrOrder) {
			t.Fatal("two auth commands prepared from same snapshot")
		}
		if err = a.Apply(ctx, p); err != nil {
			return err
		}
		if _, err = a.PreparedProof(p); !errors.Is(err, c.ErrOrder) {
			t.Fatal("proof requested after writes")
		}
		if err = a.Transaction().GetMulti(ctx, nil); !errors.Is(err, c.ErrOrder) {
			t.Fatal("read after write accepted")
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(fixtureKey("guest_test_consumer", "canonical-link"), &struct{ Subject string }{fact.Subject}))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = attempt.Apply(ctx, saved); !errors.Is(err, c.ErrOrder) {
		t.Fatal("expired attempt accepted")
	}
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		if err := a.Apply(ctx, saved); !errors.Is(err, c.ErrOrder) {
			t.Fatal("foreign attempt accepted")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
