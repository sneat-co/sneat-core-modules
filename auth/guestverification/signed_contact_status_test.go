// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

const statusAddress = "status-owner@example.test"

type statusFixture struct {
	*fixture
	e evidence
	v c.ContactValue
}

func newStatusFixture(t *testing.T, signed bool) statusFixture {
	t.Helper()
	f := newFixture(t)
	e := f.bind(t, "status-owner", signed)
	v := f.collectForConsumer(t, e, c.Email, statusAddress, f.binding(t, e).ContactUntil)
	return statusFixture{f, e, v}
}

func (f statusFixture) statusAttempt(t *testing.T, work func(context.Context, c.Attempt, c.SignedContactStatusAttempt) error) error {
	t.Helper()
	return f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		return work(ctx, a, a.(c.SignedContactStatusAttempt))
	})
}

func (f statusFixture) begin(t *testing.T, label string) c.Confirm {
	t.Helper()
	start, err := f.service.Begin(f.ctx, f.e, c.Begin{RequestID: reqID(label + "-begin"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: f.v.Handle})
	if err != nil {
		t.Fatal(err)
	}
	return c.Confirm{RequestID: reqID(label + "-confirm"), Challenge: start.Challenge, Code: f.sender.code(statusAddress)}
}

func (f statusFixture) issue(t *testing.T, label string, until time.Time) (c.SignedContactProofLink, c.Proof) {
	t.Helper()
	cmd := f.begin(t, label)
	var proof c.Proof
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		p, _, err := a.PrepareConsume(ctx, f.e, cmd)
		if err != nil {
			return err
		}
		proof, err = a.PreparedProof(p)
		if err != nil {
			return err
		}
		if err := s.PrepareSignedContactStatus(ctx, f.e, p, until); err != nil {
			return err
		}
		if err := s.PrepareSignedContactStatus(ctx, f.e, p, until); !errors.Is(err, c.ErrOrder) {
			t.Fatal("same plan attached twice", err)
		}
		return a.Apply(ctx, p)
	}); err != nil {
		t.Fatal(err)
	}
	return c.SignedContactProofLink{Channel: proof.Channel, ContactHandle: proof.ContactHandle, ProofID: proof.ID,
		ContactValueGeneration: proof.ContactValueGeneration, ProofGeneration: proof.Generation}, proof
}

func (f statusFixture) assertStatus(t *testing.T, e evidence, link c.SignedContactProofLink, until time.Time, want c.SignedContactTerminalStatus, wantErr error) {
	t.Helper()
	err := f.statusAttempt(t, func(ctx context.Context, _ c.Attempt, s c.SignedContactStatusAttempt) error {
		got, err := s.ReadSignedContactTerminalStatus(ctx, e, link, until)
		if got != want || !errors.Is(err, wantErr) {
			t.Fatalf("terminal status = %q, %v; want %q, %v", got, err, want, wantErr)
		}
		return err
	})
	if !errors.Is(err, wantErr) {
		t.Fatal(err)
	}
}

func (f statusFixture) markerKey(t *testing.T) string {
	t.Helper()
	b := f.binding(t, f.e)
	return f.service.signedContactStatusKey(b.Scope, b.Custody, f.v.Channel, f.v.Handle, f.v.Generation)
}

func (f statusFixture) marker(t *testing.T) envelope {
	t.Helper()
	var out envelope
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("receipts", f.markerKey(t)), &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f statusFixture) trim(t *testing.T, operator any, input c.SignedContactStatusTrim, want error) {
	t.Helper()
	err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		p, err := s.PrepareTrimSignedContactStatus(ctx, operator, input)
		if err != nil {
			return err
		}
		return a.Apply(ctx, p)
	})
	if !errors.Is(err, want) {
		t.Fatalf("trim error = %v; want %v", err, want)
	}
}

func TestSignedTerminalStatusSurvivesProofSweepButEndsAtContactDeadline(t *testing.T) {
	f := newStatusFixture(t, true)
	link, proof := f.issue(t, "retain-status", f.v.ExpiresAt)
	marker := f.marker(t)
	if !marker.ExpiresAt.Equal(f.v.ExpiresAt) {
		t.Fatal("marker exceeded original contact retention")
	}
	for _, raw := range []string{statusAddress, proof.ID, proof.ContactHandle, proof.Custody, proof.Session, proof.Scope} {
		if strings.Contains(marker.JSON, raw) {
			t.Fatal("marker stored raw identifying data")
		}
	}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	f.clock.add(96 * time.Hour)
	b := f.binding(t, f.e)
	b.Target, b.Until = "current-target-after-bearer-refresh", f.clock.now().Add(time.Hour)
	f.put(t, credentialKey(f.e.secret), &credential{Binding: b})
	for range 2 {
		if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
			var changed bool
			return a.sweepOne(ctx, "proofs", proof.ID, &changed)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("proofs", proof.ID), &envelope{})); !record.IsNotFound(err) {
		t.Fatal("legacy proof cleanup did not delete the proof", err)
	}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusExpired, nil)
	f.assertStatus(t, f.e, link, f.clock.now(), c.SignedContactStatusUnknown, nil)
	f.clock.add(f.v.ExpiresAt.Sub(f.clock.now()))
	b.Until = f.clock.now().Add(time.Hour)
	f.put(t, credentialKey(f.e.secret), &credential{Binding: b})
	f.assertStatus(t, f.e, link, f.v.ExpiresAt.Add(time.Hour), c.SignedContactStatusUnknown, nil)
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		var changed bool
		return a.sweepOne(ctx, "receipts", marker.ID, &changed)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("receipts", marker.ID), &envelope{})); !record.IsNotFound(err) {
		t.Fatal("bounded receipt sweep did not delete due marker", err)
	}
}

func TestSignedTerminalStatusKeepsExactRevocationAndReplacement(t *testing.T) {
	f := newStatusFixture(t, true)
	prior, firstProof := f.issue(t, "first-status", f.v.ExpiresAt)
	current, currentProof := f.issue(t, "replacement-proof", f.v.ExpiresAt)
	op := evidence{"operator"}
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: firstProof.Scope, ID: firstProof.ID, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(t, f.e, prior, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	f.assertStatus(t, f.e, current, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: currentProof.Scope, ID: currentProof.ID, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(t, f.e, current, f.v.ExpiresAt, c.SignedContactStatusRevoked, nil)
	foreign := f.bind(t, "foreign-status", true)
	f.assertStatus(t, foreign, current, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	guest := f.bind(t, "guest-status", false)
	f.assertStatus(t, guest, current, f.v.ExpiresAt, "", c.ErrDenied)
	f.replaceForConsumer(t, f.e, c.Email, "new-contact@example.test")
	marker := f.marker(t)
	if !marker.ExpiresAt.Equal(f.clock.now()) || strings.Contains(marker.JSON, f.service.signedContactProofDigest(current.ProofID, current.ProofGeneration)) {
		t.Fatal("replacement did not redact the prior marker atomically")
	}
	f.assertStatus(t, f.e, current, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
}

func TestSignedTerminalStatusTrimRequiresCurrentExactOwningAuthority(t *testing.T) {
	f := newStatusFixture(t, true)
	link, proof := f.issue(t, "trim-status", f.v.ExpiresAt)
	b := f.binding(t, f.e)
	op := evidence{"operator"}
	trim := c.SignedContactStatusTrim{Scope: b.Scope, Custody: b.Custody, Link: link, EffectiveContactUntil: f.clock.now().Add(2 * time.Hour)}
	bad := trim
	bad.Retire = true
	f.trim(t, op, bad, c.ErrInvalid)
	bad.EffectiveContactUntil = time.Time{}
	f.trim(t, op, bad, c.ErrDenied)
	f.trim(t, evidence{"bad"}, trim, c.ErrDenied)
	bad = trim
	bad.Link.ProofID = "wrong-proof"
	f.trim(t, op, bad, c.ErrConflict)
	f.trim(t, op, trim, nil)
	if !f.marker(t).ExpiresAt.Equal(trim.EffectiveContactUntil) {
		t.Fatal("trim did not lower marker expiry")
	}
	higher := trim
	higher.EffectiveContactUntil = f.v.ExpiresAt
	f.trim(t, op, higher, nil)
	if !f.marker(t).ExpiresAt.Equal(trim.EffectiveContactUntil) {
		t.Fatal("trim increased marker expiry")
	}
	newLink, _ := f.issue(t, "reproof-after-shorten", f.v.ExpiresAt)
	if !f.marker(t).ExpiresAt.Equal(trim.EffectiveContactUntil) {
		t.Fatal("new proof increased shortened marker expiry")
	}
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "scope", Scope: proof.Scope, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	f.assertStatus(t, f.e, newLink, f.v.ExpiresAt, "", c.ErrDenied)
	trim.Link = newLink
	f.trim(t, op, trim, c.ErrDenied)
	trim.Retire, trim.EffectiveContactUntil = true, time.Time{}
	f.trim(t, op, trim, nil)
	f.trim(t, op, trim, nil)
	if !f.marker(t).ExpiresAt.Equal(f.clock.now()) {
		t.Fatal("closed-scope trim did not redact immediately")
	}
}

func TestSignedStatusPreparationCannotBypassProofOrRollback(t *testing.T) {
	f := newStatusFixture(t, true)
	cmd := f.begin(t, "status-rollback")
	var proof c.Proof
	rollback := errors.New("reject the consumer linkage")
	foreign := f.bind(t, "alternate-status-custodian", true)
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		if err := s.PrepareSignedContactStatus(ctx, f.e, forgedContractPlan{}, f.v.ExpiresAt); !errors.Is(err, c.ErrOrder) {
			t.Fatal(err)
		}
		var nilPlan *Plan
		if err := s.PrepareSignedContactStatus(ctx, f.e, nilPlan, f.v.ExpiresAt); !errors.Is(err, c.ErrOrder) {
			t.Fatal(err)
		}
		p, _, err := a.PrepareConsume(ctx, f.e, cmd)
		if err != nil {
			return err
		}
		proof, err = a.PreparedProof(p)
		if err != nil {
			return err
		}
		for _, e := range []evidence{{"missing-credentials"}, foreign} {
			if err := s.PrepareSignedContactStatus(ctx, e, p, f.v.ExpiresAt); !errors.Is(err, c.ErrDenied) {
				t.Fatal("foreign evidence attached marker", err)
			}
		}
		for _, invalid := range []time.Time{f.clock.now(), f.v.ExpiresAt.Add(time.Second)} {
			if err := s.PrepareSignedContactStatus(ctx, f.e, p, invalid); !errors.Is(err, c.ErrDenied) {
				t.Fatal("invalid cutoff attached marker", err)
			}
		}
		if err := s.PrepareSignedContactStatus(ctx, f.e, p, f.v.ExpiresAt); err != nil {
			return err
		}
		if err := a.Apply(ctx, p); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	for collection, id := range map[string]string{"proofs": proof.ID, "receipts": f.markerKey(t)} {
		if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key(collection, id), &envelope{})); !record.IsNotFound(err) {
			t.Fatal("aborted composition left a durable write", collection, err)
		}
	}
	plain, err := f.service.Confirm(f.ctx, f.e, cmd)
	if err != nil || plain.Outcome != "confirmed" || plain.Replayed {
		t.Fatal(plain, err)
	}
	link := c.SignedContactProofLink{Channel: c.Email, ContactHandle: f.v.Handle, ContactValueGeneration: f.v.Generation, ProofID: plain.ProofID, ProofGeneration: 1}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	f.assertStatus(t, f.e, link, time.Time{}, "", c.ErrInvalid)
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		p, result, err := a.PrepareConsume(ctx, f.e, cmd)
		if err != nil || !result.Replayed {
			t.Fatal(result, err)
		}
		return s.PrepareSignedContactStatus(ctx, f.e, p, f.v.ExpiresAt)
	}); !errors.Is(err, c.ErrOrder) {
		t.Fatal("replayed confirmation acquired a marker", err)
	}
}

func TestSignedTerminalStatusRejectsMalformedOrStaleStoredLinkage(t *testing.T) {
	f := newStatusFixture(t, true)
	link, proof := f.issue(t, "invalid-marker", f.v.ExpiresAt)
	b := f.binding(t, f.e)
	op := evidence{"operator"}
	marker := f.marker(t)
	corrupt := marker
	corrupt.JSON = `{"Version":2}`
	f.put(t, f.service.key("receipts", marker.ID), &corrupt)
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, "", c.ErrUnavailable)
	trim := c.SignedContactStatusTrim{Scope: b.Scope, Custody: b.Custody, Link: link, EffectiveContactUntil: f.clock.now()}
	f.trim(t, op, trim, c.ErrUnavailable)
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: b.Scope, ID: proof.ID, ExpectedGeneration: 1}); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("corrupt marker partially revoked proof", err)
	}
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		_, _, err := a.PrepareCollect(ctx, f.e, c.Collect{RequestID: reqID("failed-status-redaction"), Channel: c.Email,
			Contact: "replacement@example.test", ReplaceHandle: f.v.Handle, ExpectedGeneration: f.v.Generation, ExpiresAt: f.v.ExpiresAt})
		return err
	}); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("replace ignored corrupt previous marker", err)
	}
	f.put(t, f.service.key("receipts", marker.ID), &marker)
	slotID := f.service.digest("contact-slot", b.Scope, b.Custody, c.Email)
	key := f.service.key("contactSlots", slotID)
	var original envelope
	if err := f.db.Get(f.ctx, record.NewRecordWithData(key, &original)); err != nil {
		t.Fatal(err)
	}
	f.put(t, key, &envelope{1, slotID, retainedUntil(), "{"})
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, "", c.ErrUnavailable)
	f.put(t, key, &envelope{1, slotID, retainedUntil(), `{"Handle":"different","Generation":1}`})
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	f.put(t, key, &original)

	closedID := f.service.digest("scope-retirement", b.Scope)
	f.put(t, f.service.key("scopeRetirements", closedID), &envelope{1, closedID, retainedUntil(), "{"})
	f.trim(t, op, trim, c.ErrUnavailable)
}

func TestSignedStatusPreparedReproofCannotRecreateRedactedMarker(t *testing.T) {
	f := newStatusFixture(t, true)
	link, _ := f.issue(t, "before-cutoff", f.v.ExpiresAt)
	b := f.binding(t, f.e)
	trim := c.SignedContactStatusTrim{Scope: b.Scope, Custody: b.Custody, Link: link, EffectiveContactUntil: f.clock.now()}
	cmd := f.begin(t, "pending-reproof")
	op := evidence{"operator"}
	if err := f.statusAttempt(t, func(ctx context.Context, _ c.Attempt, s c.SignedContactStatusAttempt) error {
		if _, err := s.PrepareTrimSignedContactStatus(ctx, op, trim); err != nil {
			return err
		}
		_, err := s.PrepareTrimSignedContactStatus(ctx, op, trim)
		return err
	}); !errors.Is(err, c.ErrOrder) {
		t.Fatal("second trim reserved the same attempt", err)
	}
	f.trim(t, op, trim, nil)
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		p, _, err := a.PrepareConsume(ctx, f.e, cmd)
		if err != nil {
			return err
		}
		return s.PrepareSignedContactStatus(ctx, f.e, p, f.v.ExpiresAt)
	}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("pending reproof recreated redacted status", err)
	}
	f.floor.Generation++
	f.floor.Writers = false
	if err := f.service.InstallFloor(f.ctx, op, f.floor.Generation-1, f.floor); err != nil {
		t.Fatal(err)
	}
	f.trim(t, op, trim, c.ErrUnavailable)
}

func TestSignedStatusAttachRejectsStorageDriftBeforeApply(t *testing.T) {
	f := newStatusFixture(t, true)
	cmd := f.begin(t, "status-storage-drift")
	// The trace reports read errors without altering the frozen signed proof.
	// One of the final reads loads the contact slot and the last loads the marker.
	fault := &traceDB{DB: f.db}
	f.service.db = fault
	var afterPrepare int
	callback := func(ctx context.Context, a c.Attempt, s c.SignedContactStatusAttempt) error {
		p, _, err := a.PrepareConsume(ctx, f.e, cmd)
		if err != nil {
			return err
		}
		afterPrepare = fault.reads
		if err := s.PrepareSignedContactStatus(ctx, f.e, p, f.v.ExpiresAt); err != nil {
			return err
		}
		return errStopContactStatusProbe
	}
	if err := f.statusAttempt(t, callback); !errors.Is(err, errStopContactStatusProbe) {
		t.Fatal(err)
	}
	last := fault.reads
	for _, fail := range []int{last - 1, last} {
		if fail <= afterPrepare {
			t.Fatal("invalid fault position")
		}
		fault.reads, fault.failRead = 0, fail
		if err := f.statusAttempt(t, callback); err == nil || err.Error() != "private storage read failure" {
			t.Fatal("attach hid the keyed storage failure", err)
		}
	}
}

var errStopContactStatusProbe = errors.New("stop after successful status preparation")

func TestSignedContactStatusRevokeRequiresExactStoredProofIdentity(t *testing.T) {
	f := newStatusFixture(t, true)
	link, issued := f.issue(t, "exact-revoke-identity", f.v.ExpiresAt)
	statusBefore := f.marker(t)
	readProofRow := func(id string) envelope {
		t.Helper()
		var row envelope
		if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("proofs", id), &row)); err != nil {
			t.Fatal(err)
		}
		return row
	}
	original := readProofRow(issued.ID)
	// Give the alias a valid envelope ID and the original proof's exact JSON,
	// scope, generation, handle, and marker link.
	alias := original
	alias.ID = "proof-alias"
	f.put(t, f.service.key("proofs", alias.ID), &alias)
	op := evidence{"operator"}
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: issued.Scope, ID: alias.ID, ExpectedGeneration: issued.Generation}); !errors.Is(err, c.ErrConflict) {
		t.Fatal("alias acquired operator revoke authority", err)
	}
	if readProofRow(issued.ID) != original || readProofRow(alias.ID) != alias || f.marker(t) != statusBefore {
		t.Fatal("alias revoke changed a proof row or the genuine status marker")
	}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, _ c.SignedContactStatusAttempt) error {
		got, err := a.CurrentContactProof(ctx, f.e, link.ContactHandle, link.ProofID)
		if err != nil || got.ID != issued.ID || got.Generation != issued.Generation {
			t.Fatal("mismatched revoke affected genuine positive proof", err)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, malformed := range []struct {
		name string
		edit func(*c.Proof)
	}{
		{"version", func(p *c.Proof) { p.Version++ }},
		{"issuer", func(p *c.Proof) { p.Issuer = "other-issuer" }},
		{"realm", func(p *c.Proof) { p.Realm = "other-realm" }},
	} {
		t.Run(malformed.name, func(t *testing.T) {
			value := issued
			malformed.edit(&value)
			if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
				p := a.plan()
				p.save("proofs", value.ID, proof{Value: value}, original.ExpiresAt)
				return a.Apply(ctx, p)
			}); err != nil {
				t.Fatal(err)
			}
			before := readProofRow(value.ID)
			if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: value.Scope, ID: value.ID, ExpectedGeneration: value.Generation}); !errors.Is(err, c.ErrConflict) {
				t.Fatal("non-native proof acquired revoke authority", err)
			}
			if readProofRow(value.ID) != before || f.marker(t) != statusBefore {
				t.Fatal("non-native proof changed a durable row")
			}
		})
	}
	f.put(t, f.service.key("proofs", issued.ID), &original)
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "proof", Scope: issued.Scope, ID: issued.ID, ExpectedGeneration: issued.Generation}); err != nil {
		t.Fatal("exact genuine revocation failed", err)
	}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusRevoked, nil)
	if err := f.statusAttempt(t, func(ctx context.Context, a c.Attempt, _ c.SignedContactStatusAttempt) error {
		_, err := a.CurrentContactProof(ctx, f.e, link.ContactHandle, link.ProofID)
		return err
	}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("revoked proof remained positive", err)
	}
}
