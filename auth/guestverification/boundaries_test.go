// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func readState[T any](t *testing.T, f *fixture, collection, id string) T {
	t.Helper()
	var v T
	if err := f.service.Transact(context.Background(), func(ctx context.Context, a *Attempt) error {
		ok, err := a.load(ctx, collection, id, &v)
		if err == nil && !ok {
			t.Fatal("missing fixture state", collection, id)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return v
}
func writeState(t *testing.T, f *fixture, collection, id string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, f.service.key(collection, id), &envelope{Version: 1, ID: id, ExpiresAt: retainedUntil(), JSON: string(raw)})
}
func rawEnvelope(t *testing.T, f *fixture, collection, id string, change func(*envelope)) {
	t.Helper()
	v := &envelope{}
	if err := f.db.Get(context.Background(), record.NewRecordWithData(f.service.key(collection, id), v)); err != nil {
		t.Fatal(err)
	}
	change(v)
	f.put(t, f.service.key(collection, id), v)
}
func assertDenied(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("negative boundary accepted")
	}
}

func TestImmutableRealmLineageRejectsIssuerAndStableKeyDrift(t *testing.T) {
	f := newFixture(t)
	e := f.bind(t, "lineage", false)
	ctx := context.Background()
	original := f.establish(t, e, c.Phone, "+444800")
	for _, field := range []string{"issuer", "alias-key", "code-key"} {
		config := f.config
		switch field {
		case "issuer":
			config.Issuer = "other-issuer"
		case "alias-key":
			config.AliasKey = bytes.Repeat([]byte{8}, 32)
		case "code-key":
			config.CodeKey = bytes.Repeat([]byte{9}, 32)
		}
		service, err := New(f.db, config, f.ports)
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.Begin(ctx, e, c.Begin{RequestID: reqID(field), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+444800"})
		if !errors.Is(err, c.ErrUnavailable) {
			t.Fatal("realm stable identity changed", field, err)
		}
		next := f.floor
		next.Generation = 2
		if err = service.InstallFloor(ctx, evidence{"operator"}, 1, next); !errors.Is(err, c.ErrUnavailable) {
			t.Fatal("floor changed stable key lineage", field, err)
		}
		if err = service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "scope", Scope: original.Scope, ExpectedGeneration: 1}); !errors.Is(err, c.ErrUnavailable) {
			t.Fatal("misconfigured stable namespace could retire or bypass original scope", field, err)
		}
	}
	if err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		current, err := a.CurrentIdentity(ctx, e)
		if err == nil && (current.Subject != original.Subject || current.Issuer != original.Issuer) {
			t.Fatal("original canonical namespace changed")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStrictStoredEnvelopeAndCurrentCredentialBoundaries(t *testing.T) {
	for _, mutation := range []func(*envelope){func(e *envelope) { e.Version = 2 }, func(e *envelope) { e.JSON = "{} {}" }, func(e *envelope) { e.JSON = `{"Unknown":true}` }, func(e *envelope) { e.JSON = strings.Repeat("x", 64001) }} {
		t.Run(fmt.Sprintf("envelope-%p", mutation), func(t *testing.T) {
			f := newFixture(t)
			e := f.bind(t, "envelope", false)
			b := f.binding(t, e)
			_, err := f.service.Begin(context.Background(), e, c.Begin{RequestID: reqID("envelope"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+10000"})
			if err != nil {
				t.Fatal(err)
			}
			rawEnvelope(t, f, "sessions", f.service.digest("session", b.Scope, b.Session), mutation)
			_, err = f.service.Begin(context.Background(), e, c.Begin{RequestID: reqID("envelope-again"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+10001"})
			assertDenied(t, err)
		})
	}
	f := newFixture(t)
	e := f.bind(t, "binding", false)
	b := f.binding(t, e)
	ctx := context.Background()
	_, err := f.service.Begin(ctx, map[string]string{"UID": "forged"}, c.Begin{RequestID: reqID("forged"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+1000"})
	assertDenied(t, err)
	b.Session = "invalid space"
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	_, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("malformed-binding"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+1000"})
	assertDenied(t, err)
	if err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		var v session
		_, err := a.load(ctx, "sessions", "bad space", &v)
		return err
	}); !errors.Is(err, c.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestFiniteCommandBodiesGenerationAndAbuseLimits(t *testing.T) {
	f := newFixture(t)
	e := f.bind(t, "bodies", false)
	ctx := context.Background()
	base := c.Begin{RequestID: reqID("body"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+9000"}
	for _, change := range []func(*c.Begin){func(r *c.Begin) { r.Purpose = "unknown" }, func(r *c.Begin) { r.Contact = "unverified raw phone" }, func(r *c.Begin) { r.Purpose = c.LinkIdentityChannel }} {
		r := base
		change(&r)
		_, err := f.service.Begin(ctx, e, r)
		assertDenied(t, err)
	}
	r, err := f.service.Begin(ctx, e, base)
	if err != nil {
		t.Fatal(err)
	}
	changed := base
	changed.Contact = "+9001"
	_, err = f.service.Begin(ctx, e, changed)
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal(err)
	}
	_, err = f.service.Resend(ctx, e, c.Resend{RequestID: "bad", Challenge: r.Challenge})
	assertDenied(t, err)
	_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: "bad", Challenge: r.Challenge})
	assertDenied(t, err)
	_, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("absent"), Challenge: "absent"})
	assertDenied(t, err)
	f.clock.add(time.Minute)
	resend := c.Resend{RequestID: reqID("resend"), Challenge: r.Challenge}
	if _, err = f.service.Resend(ctx, e, resend); err != nil {
		t.Fatal(err)
	}
	resend.Challenge = "missing"
	writeState(t, f, "challenges", "missing", readState[challenge](t, f, "challenges", r.Challenge))
	_, err = f.service.Resend(ctx, e, resend)
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal(err)
	}
	f.floor.PhoneQualified = false
	f.put(t, floorKey("test"), &f.floor)
	_, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("unqualified-resend"), Challenge: r.Challenge})
	assertDenied(t, err)
	_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("unqualified-confirm"), Challenge: r.Challenge})
	assertDenied(t, err)
	for i := 0; i < 6; i++ {
		other := f.bind(t, fmt.Sprint("limited", i), false)
		b := f.binding(t, other)
		b.Session = "same-session"
		b.Custody = "same-custody"
		b.Visitor = "same-visitor"
		b.Network = "same-network"
		f.put(t, credentialKey(other.secret), &credential{Binding: b})
		f.floor.PhoneQualified = true
		f.put(t, floorKey("test"), &f.floor)
		_, err = f.service.Begin(ctx, other, c.Begin{RequestID: reqID(fmt.Sprint(i)), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: fmt.Sprint("+888", i)})
		if i == 5 && !errors.Is(err, c.ErrRate) {
			t.Fatal("session start limit ignored", err)
		} else if i < 5 && err != nil {
			t.Fatal(err)
		}
	}
	if got := (&Attempt{now: f.clock.now()}).challengeResult("expired", challenge{ExpiresAt: f.clock.now().Add(-time.Second)}); got.ExpiresInSeconds != 0 {
		t.Fatal("negative TTL")
	}
}

func TestContactAndProofCannotChangeCustodyOrReviveReplacedLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "contact-boundary", false)
	b := f.binding(t, e)
	r := c.Collect{RequestID: reqID("contact"), Channel: c.Phone, Contact: "+123456", ExpiresAt: b.ContactUntil}
	var out c.ContactValueResult
	collect := func(input c.Collect) error {
		return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
			p, result, err := a.PrepareCollect(ctx, e, input)
			if err != nil {
				return err
			}
			out = result
			return a.Apply(ctx, p)
		})
	}
	bad := r
	bad.Contact = "not-phone"
	assertDenied(t, collect(bad))
	bad = r
	bad.ExpectedGeneration = 1
	assertDenied(t, collect(bad))
	bad = r
	bad.ExpiresAt = b.Until.Add(time.Hour)
	assertDenied(t, collect(bad))
	if err := collect(r); err != nil {
		t.Fatal(err)
	}
	handle := out.Current.Handle
	bad = r
	bad.Contact = "+123457"
	if err := collect(bad); !errors.Is(err, c.ErrConflict) {
		t.Fatal(err)
	}
	_, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("bad-contact-generation"), Channel: c.Phone, Purpose: c.VerifyContact, ContactHandle: handle, ExpectedContactGeneration: 1})
	assertDenied(t, err)
	_, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("bad-contact-channel"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: handle})
	assertDenied(t, err)
	challenge, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("right-contact"), Channel: c.Phone, Purpose: c.VerifyContact, ContactHandle: handle})
	if err != nil {
		t.Fatal(err)
	}
	b.ContactGeneration = 1
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("stale-contact"), Challenge: challenge.Challenge, Code: f.sender.code("+123456")})
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal("withdraw generation did not fence proof confirmation", err)
	}
	b.ContactGeneration = 0
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	other := f.bind(t, "foreign-contact", false)
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		_, err := a.CurrentContact(ctx, other, handle)
		return err
	})
	assertDenied(t, err)
	proof := f.establish(t, e, c.Phone, "+123450")
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		_, err := a.CurrentContactProof(ctx, e, handle, proof.ID)
		return err
	})
	assertDenied(t, err)
	active := f.service.digest("contact-slot", b.Scope, b.Custody, c.Phone)
	writeState(t, f, "contactSlots", active, slot{Handle: "wrong", Generation: 1})
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentContact(ctx, e, handle); return err })
	assertDenied(t, err)
	writeState(t, f, "contactSlots", active, slot{Handle: handle, Generation: 1})
	value := readState[contact](t, f, "contactValues", handle)
	value.Custody = "other"
	writeState(t, f, "contactValues", handle, value)
	bad = r
	bad.RequestID = reqID("replace-corrupt")
	bad.ReplaceHandle = handle
	bad.ExpectedGeneration = 1
	assertDenied(t, collect(bad))
}

func TestCanonicalAliasesAndCurrentIdentityDenyCorruptOrRevokedState(t *testing.T) {
	for _, mode := range []string{"alias-retired", "subject-missing", "subject-revoked"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			first := f.bind(t, "original", false)
			p := f.establish(t, first, c.Phone, "+100000")
			returning := f.bind(t, "returning", false)
			b := f.binding(t, returning)
			r, err := f.service.Begin(ctx, returning, c.Begin{RequestID: reqID("recovery"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+100000"})
			if err != nil {
				t.Fatal(err)
			}
			aliasID := f.service.digest("alias", b.Scope, c.Phone, "+100000")
			switch mode {
			case "alias-retired":
				v := readState[alias](t, f, "aliases", aliasID)
				v.Retired = true
				writeState(t, f, "aliases", aliasID, v)
			case "subject-missing":
				v := readState[alias](t, f, "aliases", aliasID)
				v.Subject = "missing"
				writeState(t, f, "aliases", aliasID, v)
			case "subject-revoked":
				if err = f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "subject", Scope: p.Scope, ID: p.Subject, ExpectedGeneration: 1}); err != nil {
					t.Fatal(err)
				}
				err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, first); return err })
				assertDenied(t, err)
			}
			_, err = f.service.Confirm(ctx, returning, c.Confirm{RequestID: reqID("recovery-confirm"), Challenge: r.Challenge, Code: f.sender.code("+100000")})
			assertDenied(t, err)
		})
	}
	f := newFixture(t)
	e := f.bind(t, "current-identity", false)
	p := f.establish(t, e, c.Phone, "+120000")
	ctx := context.Background()
	f.floor.PhoneQualified = false
	f.put(t, floorKey("test"), &f.floor)
	err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, e); return err })
	assertDenied(t, err)
	f.floor.PhoneQualified = true
	f.put(t, floorKey("test"), &f.floor)
	if err = f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "proof", Scope: p.Scope, ID: p.ID, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("link-revoked-proof"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "identity@example.test"})
	assertDenied(t, err)
	b := f.binding(t, e)
	b.SessionGeneration++
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	_, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("session-generation"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+120000"})
	assertDenied(t, err)
}

func TestRandomFailureAtEachNewMutationStage(t *testing.T) {
	for _, mode := range []string{"begin-id", "begin-code", "begin-encryption", "collect-id", "collect-encryption", "confirm-subject-id", "confirm-proof-id", "resend-code"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			e := f.bind(t, "random-stage", false)
			r := c.Begin{RequestID: reqID("random"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+10000"}
			var challenge c.ChallengeResult
			if mode == "confirm-subject-id" || mode == "confirm-proof-id" || mode == "resend-code" {
				var err error
				challenge, err = f.service.Begin(ctx, e, r)
				if err != nil {
					t.Fatal(err)
				}
			}
			n := 0
			switch mode {
			case "begin-code":
				n = 32
			case "begin-encryption":
				n = 36
			case "collect-encryption":
				n = 32
			case "confirm-proof-id":
				n = 32
			}
			f.service.ports.Random = bytes.NewReader(make([]byte, n))
			until := f.binding(t, e).Until
			var err error
			switch mode {
			case "collect-id", "collect-encryption":
				err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
					_, _, err := a.PrepareCollect(ctx, e, c.Collect{RequestID: reqID("random-collect"), Channel: c.Phone, Contact: "+10000", ExpiresAt: until})
					return err
				})
			case "confirm-subject-id", "confirm-proof-id":
				_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("random-confirm"), Challenge: challenge.Challenge, Code: f.sender.code("+10000")})
			case "resend-code":
				f.clock.add(time.Minute)
				_, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("random-resend"), Challenge: challenge.Challenge})
			default:
				_, err = f.service.Begin(ctx, e, r)
			}
			if !errors.Is(err, c.ErrUnavailable) {
				t.Fatal("randomness failure did not fail closed", err)
			}
		})
	}
}

func TestTransactionSurfaceAndClosedAttemptGuards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "surface", false)
	var closed dal.ReadwriteTransaction
	err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		tx := a.Transaction()
		closed = tx
		key := fixtureKey("guest_test_surface", "one")
		rec := record.NewRecordWithData(key, &struct{ Value bool }{true})
		assertDenied(t, tx.Insert(ctx, rec))
		assertDenied(t, tx.InsertMulti(ctx, nil))
		assertDenied(t, tx.Update(ctx, key, nil))
		assertDenied(t, tx.UpdateRecord(ctx, rec, nil))
		assertDenied(t, tx.UpdateMulti(ctx, nil, nil))
		_, err := tx.ExecuteQueryToRecordsReader(ctx, nil)
		assertDenied(t, err)
		_, err = tx.ExecuteQueryToRecordsetReader(ctx, nil)
		assertDenied(t, err)
		if err = tx.GetMulti(ctx, nil); err != nil {
			return err
		}
		if err = tx.SetMulti(ctx, []record.Record{rec}); err != nil {
			return err
		}
		assertDenied(t, tx.Get(ctx, rec))
		return tx.DeleteMulti(ctx, []*record.Key{key})
	})
	if err != nil {
		t.Fatal(err)
	}
	assertDenied(t, closed.Set(ctx, record.NewRecordWithData(fixtureKey("guest_test_surface", "two"), &struct{}{})))
	assertDenied(t, closed.Delete(ctx, fixtureKey("guest_test_surface", "one")))
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		if _, err := a.PreparedProof(nil); !errors.Is(err, c.ErrOrder) {
			t.Fatal(err)
		}
		p, _, err := a.PrepareBegin(ctx, e, c.Begin{RequestID: reqID("reserve"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+1000"})
		if err != nil {
			return err
		}
		_, _, err = a.PrepareCollect(ctx, e, c.Collect{})
		assertDenied(t, err)
		_, _, err = a.PrepareResend(ctx, e, c.Resend{})
		assertDenied(t, err)
		_, _, err = a.PrepareConsume(ctx, e, c.Confirm{})
		assertDenied(t, err)
		return a.Apply(ctx, p)
	})
	if err != nil {
		t.Fatal(err)
	}
}
