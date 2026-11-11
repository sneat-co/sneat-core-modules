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

func (f *fixture) signedContactSession(t *testing.T) (evidence, c.ContactValue, c.Confirmation, c.Confirm) {
	t.Helper()
	e := f.bind(t, "signed-maintenance", true)
	const address = "maintenance@example.test"
	value := f.collectForConsumer(t, e, c.Email, address, f.binding(t, e).ContactUntil)
	challenge, err := f.service.Begin(f.ctx, e, c.Begin{RequestID: reqID("signed-maintenance-begin"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: value.Handle})
	if err != nil {
		t.Fatal(err)
	}
	cmd := c.Confirm{RequestID: reqID("signed-maintenance-confirm"), Challenge: challenge.Challenge, Code: f.sender.code(address)}
	confirmed, err := f.service.Confirm(f.ctx, e, cmd)
	if err != nil || confirmed.Outcome != "confirmed" || confirmed.ProofID == "" {
		t.Fatal(confirmed, err)
	}
	return e, value, confirmed, cmd
}

func (f *fixture) signedOwn(t *testing.T, fn func(context.Context, c.Attempt, c.SignedOwnContactAttempt) error) error {
	t.Helper()
	return f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		own, ok := a.(c.SignedOwnContactAttempt)
		if !ok {
			t.Fatal("missing signed maintenance contract")
		}
		return fn(ctx, a, own)
	})
}

func (f *fixture) storedSignedSession(t *testing.T, id string) envelope {
	t.Helper()
	var out envelope
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("sessions", id), &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSignedOwnMaintenanceReusesCustodyWithoutWideningProof(t *testing.T) {
	f := newFixture(t)
	original, value, confirmed, cmd := f.signedContactSession(t)
	old := f.binding(t, original)
	id := f.service.digest("session", old.Scope, old.Session)
	legacyRow := f.storedSignedSession(t, id)
	var legacyExpiry time.Time
	if err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, _ c.SignedOwnContactAttempt) error {
		proof, err := a.CurrentContactProof(ctx, original, value.Handle, confirmed.ProofID)
		legacyExpiry = proof.ExpiresAt
		return err
	}); err != nil || legacyExpiry.IsZero() {
		t.Fatal(legacyExpiry, err)
	}

	current := old
	current.Target = "registered-new-route-current-policy"
	current.Until = old.Until.Add(time.Hour)
	renewed := evidence{"refreshed-signed-maintenance"}
	f.put(t, credentialKey(renewed.secret), &credential{Binding: current})
	if err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, own c.SignedOwnContactAttempt) error {
		for _, write := range []bool{false, true} {
			if err := own.AuthorizeSignedOwnContact(ctx, renewed, write); err != nil {
				return err
			}
		}
		visible, err := own.CurrentSignedOwnContact(ctx, renewed, value.Handle)
		if err != nil || visible != value {
			t.Fatal(visible, err)
		}
		expiry, err := own.CurrentSignedOwnContactProofExpiry(ctx, renewed, value.Handle, confirmed.ProofID)
		if err != nil || !expiry.Equal(legacyExpiry) {
			t.Fatal(expiry, err)
		}
		if p, err := a.CurrentContactProof(ctx, renewed, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) || p.ID != "" {
			t.Fatal("own display became cross-target protected proof", p, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Confirm(f.ctx, renewed, cmd); !errors.Is(err, c.ErrDenied) {
		t.Fatal("other target recovered an accepted ceremony", err)
	}
	if _, err := f.service.Begin(f.ctx, renewed, c.Begin{RequestID: reqID("different-target"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: value.Handle}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("other target silently reused a ceremony session", err)
	}
	if got := f.storedSignedSession(t, id); got != legacyRow {
		t.Fatal("maintenance rewrote the persisted signed session")
	}

	f.clock.add(time.Hour + time.Second)
	if err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, own c.SignedOwnContactAttempt) error {
		if err := own.AuthorizeSignedOwnContact(ctx, renewed, true); err != nil {
			return err
		}
		if visible, err := own.CurrentSignedOwnContact(ctx, renewed, value.Handle); err != nil || visible != value {
			t.Fatal(visible, err)
		}
		if expiry, err := own.CurrentSignedOwnContactProofExpiry(ctx, renewed, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) || !expiry.IsZero() {
			t.Fatal("renewal extended proof", expiry, err)
		}
		if _, err := a.CurrentContactProof(ctx, renewed, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) {
			t.Fatal(err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSignedOwnMaintenanceChecksAuthorityBeforeProjection(t *testing.T) {
	f := newFixture(t)
	original, value, confirmed, _ := f.signedContactSession(t)
	b := f.binding(t, original)
	guest := f.bind(t, "guest-maintenance-denied", false)
	foreign := f.bind(t, "other-signed-owner", true)
	for _, mismatch := range []struct {
		name   string
		change func(*c.Binding)
	}{
		{"uid", func(b *c.Binding) { b.UID = "other_signed_uid" }},
		{"custody", func(b *c.Binding) { b.Custody = "other_signed_custody" }},
		{"session-generation", func(b *c.Binding) { b.SessionGeneration++ }},
		{"custody-generation", func(b *c.Binding) { b.CustodyGeneration++ }},
	} {
		t.Run(mismatch.name, func(t *testing.T) {
			changed := b
			mismatch.change(&changed)
			request := evidence{mismatch.name}
			f.put(t, credentialKey(request.secret), &credential{Binding: changed})
			err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
				return own.AuthorizeSignedOwnContact(ctx, request, true)
			})
			if !errors.Is(err, c.ErrDenied) {
				t.Fatal(err)
			}
		})
	}
	var escaped c.SignedOwnContactAttempt
	if err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
		escaped = own
		if err := own.AuthorizeSignedOwnContact(ctx, b, true); !errors.Is(err, c.ErrDenied) {
			t.Fatal("a posted binding became signed evidence", err)
		}
		if err := own.AuthorizeSignedOwnContact(ctx, guest, true); !errors.Is(err, c.ErrDenied) {
			t.Fatal(err)
		}
		if err := own.AuthorizeSignedOwnContact(ctx, foreign, false); err != nil {
			t.Fatal("empty current own namespace was not authorized", err)
		}
		if _, err := own.CurrentSignedOwnContact(ctx, foreign, value.Handle); !errors.Is(err, c.ErrDenied) {
			t.Fatal("foreign handle disclosed", err)
		}
		if _, err := own.CurrentSignedOwnContactProofExpiry(ctx, foreign, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) {
			t.Fatal("foreign proof disclosed", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := escaped.AuthorizeSignedOwnContact(f.ctx, original, true); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("authority escaped the active attempt", err)
	}

	f.floor.Generation++
	f.floor.Writers = false
	if err := f.service.InstallFloor(f.ctx, evidence{"operator"}, f.floor.Generation-1, f.floor); err != nil {
		t.Fatal(err)
	}
	if err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
		if err := own.AuthorizeSignedOwnContact(ctx, original, false); err != nil {
			return err
		}
		if err := own.AuthorizeSignedOwnContact(ctx, original, true); !errors.Is(err, c.ErrUnavailable) {
			t.Fatal("withdraw could bypass writer floor", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Revoke(f.ctx, evidence{"operator"}, Revoke{Kind: "scope", Scope: b.Scope, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	if err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
		return own.AuthorizeSignedOwnContact(ctx, original, false)
	}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("retired scope exposed signed custody", err)
	}
}

func TestSignedSessionRevocationSurvivesSweepAndRedactsLegacyRows(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "explicit", true: "legacy"}[legacy], func(t *testing.T) {
			f := newFixture(t)
			e, _, _, _ := f.signedContactSession(t)
			b := f.binding(t, e)
			id := f.service.digest("session", b.Scope, b.Session)
			if legacy {
				if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
					p := a.plan()
					p.save("sessions", id, session{Binding: b, Generation: 2, Revoked: true}, b.Until.Add(72*time.Hour))
					return a.Apply(ctx, p)
				}); err != nil {
					t.Fatal(err)
				}
			} else if err := f.service.Revoke(f.ctx, evidence{"operator"}, Revoke{Kind: "session", Scope: b.Scope, ID: id, ExpectedGeneration: 1}); err != nil {
				t.Fatal(err)
			}
			f.clock.add(96 * time.Hour)
			b.Target = "new-authoritative-route"
			b.Until = f.clock.now().Add(time.Hour)
			f.put(t, credentialKey(e.secret), &credential{Binding: b})
			verifyDenied := func() {
				t.Helper()
				err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
					return own.AuthorizeSignedOwnContact(ctx, e, true)
				})
				if !errors.Is(err, c.ErrDenied) {
					t.Fatal("same sign-in reopened after explicit revocation", err)
				}
			}
			verifyDenied()
			var changed bool
			if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
				return a.sweepOne(ctx, "sessions", id, &changed)
			}); err != nil || changed != legacy {
				t.Fatal(changed, err)
			}
			verifyDenied()
			row := f.storedSignedSession(t, id)
			if !row.ExpiresAt.Equal(retainedUntil()) || !strings.Contains(row.JSON, `"Revoked":true`) ||
				strings.Contains(row.JSON, b.UID) || strings.Contains(row.JSON, b.Network) ||
				strings.Contains(row.JSON, b.Session) || strings.Contains(row.JSON, b.Target) {
				t.Fatal("retained signed revocation was lost or kept personal fields")
			}
		})
	}
}

func TestSignedFirstExpirySweepKeepsLegacyCeremonyFence(t *testing.T) {
	f := newFixture(t)
	e, value, confirmed, _ := f.signedContactSession(t)
	old := f.binding(t, e)
	id := f.service.digest("session", old.Scope, old.Session)
	// Even when the first sweep is later than the deletion horizon, it must
	// commit the same generation-one expiry phase as the published producer.
	f.clock.add(96 * time.Hour)
	var changed bool
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		return a.sweepOne(ctx, "sessions", id, &changed)
	}); err != nil || !changed {
		t.Fatal("first sweep omitted the separate expiry phase", changed, err)
	}
	row := f.storedSignedSession(t, id)
	if !row.ExpiresAt.Equal(old.Until.Add(72*time.Hour)) || !strings.Contains(row.JSON, `"Revoked":true`) || !strings.Contains(row.JSON, `"Generation":1`) {
		t.Fatal("first sweep did not retain the legacy generation-one expiry marker")
	}
	retirementID := f.service.digest("custody-retirement", old.Scope, old.Custody)
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("custodyRetirements", retirementID), &envelope{})); !record.IsNotFound(err) {
		t.Fatal("signed expiry wrote a guest retirement marker", err)
	}
	current := old
	current.Target = "another-current-target"
	current.Until = f.clock.now().Add(time.Hour)
	f.put(t, credentialKey(e.secret), &credential{Binding: current})
	if _, err := f.service.Begin(f.ctx, e, c.Begin{RequestID: reqID("begin-after-first-signed-sweep"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: value.Handle}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("the first sweep reopened a protected ceremony", err)
	}
	if err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, own c.SignedOwnContactAttempt) error {
		if _, err := a.CurrentContactProof(ctx, e, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) {
			t.Fatal("the first sweep reopened protected proof", err)
		}
		if err := own.AuthorizeSignedOwnContact(ctx, e, true); err != nil {
			return err
		}
		visible, err := own.CurrentSignedOwnContact(ctx, e, value.Handle)
		if err != nil || visible != value {
			t.Fatal(visible, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLegacySignedAutoExpiryAllowsOnlyCurrentOwnMaintenance(t *testing.T) {
	f := newFixture(t)
	e, value, confirmed, _ := f.signedContactSession(t)
	old := f.binding(t, e)
	id := f.service.digest("session", old.Scope, old.Session)
	f.clock.add(time.Hour + time.Second)
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		p := a.plan()
		p.save("sessions", id, session{Binding: old, Generation: 1, Revoked: true}, old.Until.Add(72*time.Hour))
		return a.Apply(ctx, p)
	}); err != nil {
		t.Fatal(err)
	}
	current := old
	current.Target = "new-current-target"
	current.Until = f.clock.now().Add(time.Hour)
	f.put(t, credentialKey(e.secret), &credential{Binding: current})
	if err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, own c.SignedOwnContactAttempt) error {
		if err := own.AuthorizeSignedOwnContact(ctx, e, true); err != nil {
			return err
		}
		if visible, err := own.CurrentSignedOwnContact(ctx, e, value.Handle); err != nil || visible != value {
			t.Fatal(visible, err)
		}
		if _, err := a.CurrentContactProof(ctx, e, value.Handle, confirmed.ProofID); !errors.Is(err, c.ErrDenied) {
			t.Fatal("legacy expiry recovered positive proof", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var changed bool
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		return a.sweepOne(ctx, "sessions", id, &changed)
	}); err != nil || changed {
		t.Fatal("old auto-expiry was converted to explicit revocation", changed, err)
	}
	if err := f.service.Revoke(f.ctx, evidence{"operator"}, Revoke{Kind: "session", Scope: old.Scope, ID: id, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	if err := f.signedOwn(t, func(ctx context.Context, _ c.Attempt, own c.SignedOwnContactAttempt) error {
		return own.AuthorizeSignedOwnContact(ctx, e, true)
	}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("explicitly revoked legacy session remained authorized", err)
	}
}

func TestSignedOwnContactReturnsNoMetadataOnDeniedOrMalformedValue(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{"foreign", c.ErrDenied},
		{"retired-scope", c.ErrDenied},
		{"revoked-session", c.ErrDenied},
		{"revoked-value", c.ErrDenied},
		{"expired-value", c.ErrDenied},
		{"stale-slot", c.ErrDenied},
		{"malformed-slot", c.ErrUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			e, value, _, _ := f.signedContactSession(t)
			b := f.binding(t, e)
			slotID := f.service.digest("contact-slot", b.Scope, b.Custody, c.Email)
			slotKey := f.service.key("contactSlots", slotID)
			switch test.name {
			case "foreign":
				e = f.bind(t, "foreign-metadata-owner", true)
			case "retired-scope", "revoked-session":
				revoke := Revoke{Kind: "scope", Scope: b.Scope, ExpectedGeneration: 1}
				if test.name == "revoked-session" {
					revoke.Kind, revoke.ID = "session", f.service.digest("session", b.Scope, b.Session)
				}
				if err := f.service.Revoke(f.ctx, evidence{"operator"}, revoke); err != nil {
					t.Fatal(err)
				}
			case "revoked-value":
				f.replaceForConsumer(t, e, c.Email, "replacement@example.test")
			case "expired-value":
				f.clock.add(value.ExpiresAt.Sub(f.clock.now()))
				b.Until = f.clock.now().Add(time.Hour)
				f.put(t, credentialKey(e.secret), &credential{Binding: b})
			case "stale-slot":
				if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
					p := a.plan()
					p.save("contactSlots", slotID, slot{Handle: value.Handle, Generation: value.Generation + 1}, retainedUntil())
					return a.Apply(ctx, p)
				}); err != nil {
					t.Fatal(err)
				}
			case "malformed-slot":
				f.put(t, slotKey, &envelope{1, slotID, retainedUntil(), "{"})
			}
			err := f.signedOwn(t, func(ctx context.Context, a c.Attempt, own c.SignedOwnContactAttempt) error {
				got, err := own.CurrentSignedOwnContact(ctx, e, value.Handle)
				if got != (c.ContactValue{}) || !errors.Is(err, test.want) {
					t.Fatal("maintenance disclosed contact metadata or changed the error", got, err)
				}
				if test.name == "stale-slot" {
					legacy, err := a.CurrentContact(ctx, e, value.Handle)
					if legacy != value || !errors.Is(err, c.ErrDenied) {
						t.Fatal("legacy lookup contract changed", legacy, err)
					}
				}
				return err
			})
			if !errors.Is(err, test.want) {
				t.Fatal("attempt did not propagate denial", err)
			}
		})
	}
}
