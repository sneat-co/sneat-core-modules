// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

// This models the separate consumer-owned current consent/linkage row using the
// same protected DAL transaction. No posted generation becomes current authority.
type consumerContact struct {
	Handle, Proof                            string
	ValueGeneration, Generation, Attachments int64
	Consent                                  bool
}

func consumerContactKey(b c.Binding) *record.Key {
	sum := sha256.Sum256([]byte(b.Scope + " " + b.Custody))
	return fixtureKey("guest_test_contacts", hex.EncodeToString(sum[:]))
}
func (f *fixture) consumer(t *testing.T, e evidence) consumerContact {
	t.Helper()
	b := f.binding(t, e)
	v := &consumerContact{}
	if err := f.db.Get(context.Background(), record.NewRecordWithData(consumerContactKey(b), v)); err != nil {
		t.Fatal(err)
	}
	return *v
}
func (f *fixture) setConsumer(t *testing.T, e evidence, v consumerContact) {
	t.Helper()
	f.put(t, consumerContactKey(f.binding(t, e)), &v)
}
func (f *fixture) collectForConsumer(t *testing.T, e evidence, ch c.Channel, value string, until time.Time) c.ContactValue {
	t.Helper()
	var result c.ContactValue
	b := f.binding(t, e)
	err := f.service.Transact(context.Background(), func(ctx context.Context, a *Attempt) error {
		p, out, err := a.PrepareCollect(ctx, e, c.Collect{RequestID: reqID("consumer-collect"), Channel: ch, Contact: value, ExpiresAt: until})
		if err != nil {
			return err
		}
		result = out.Current
		if err = a.Apply(ctx, p); err != nil {
			return err
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(consumerContactKey(b), &consumerContact{Handle: result.Handle, ValueGeneration: result.Generation, Consent: true}))
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func (f *fixture) replaceForConsumer(t *testing.T, e evidence, ch c.Channel, value string) {
	t.Helper()
	b := f.binding(t, e)
	err := f.service.Transact(context.Background(), func(ctx context.Context, a *Attempt) error {
		current := &consumerContact{}
		if err := a.Transaction().Get(ctx, record.NewRecordWithData(consumerContactKey(b), current)); err != nil {
			return err
		}
		p, out, err := a.PrepareCollect(ctx, e, c.Collect{RequestID: reqID("consumer-replace"), Channel: ch, Contact: value, ReplaceHandle: current.Handle, ExpectedGeneration: current.ValueGeneration, ExpiresAt: b.ContactUntil})
		if err != nil {
			return err
		}
		current.Handle = out.Current.Handle
		current.ValueGeneration = out.Current.Generation
		current.Generation++
		current.Proof = ""
		current.Consent = false
		if err = a.Apply(ctx, p); err != nil {
			return err
		}
		return a.Transaction().Set(ctx, record.NewRecordWithData(consumerContactKey(b), current))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReviewM2ResendDeniesCurrentWithdrawReplaceExpiryAndSupersession(t *testing.T) {
	for _, signed := range []bool{false, true} {
		for _, ch := range []c.Channel{c.Email, c.Phone} {
			for _, mode := range []string{"withdraw", "replace", "expired", "superseded", "value-generation"} {
				t.Run(fmt.Sprintf("signed=%v/%s/%s", signed, ch, mode), func(t *testing.T) {
					f := newFixture(t)
					ctx := context.Background()
					e := f.bind(t, "stale-send", signed)
					b := f.binding(t, e)
					value, next := "old@example.test", "new@example.test"
					if ch == c.Phone {
						value, next = "+100111", "+100222"
					}
					until := b.ContactUntil
					if mode == "expired" {
						until = f.clock.now().Add(30 * time.Second)
					}
					ownedValue := f.collectForConsumer(t, e, ch, value, until)
					r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("contact-begin"), Channel: ch, Purpose: c.VerifyContact, ContactHandle: ownedValue.Handle})
					if err != nil {
						t.Fatal(err)
					}
					switch mode {
					case "withdraw":
						v := f.consumer(t, e)
						v.Generation++
						v.Consent = false
						f.setConsumer(t, e, v)
					case "replace":
						f.replaceForConsumer(t, e, ch, next)
					case "superseded":
						writeState(t, f, "contactSlots", f.service.digest("contact-slot", b.Scope, b.Custody, ch), slot{Handle: "foreign-handle", Generation: ownedValue.Generation})
					case "value-generation":
						v := readState[contact](t, f, "contactValues", ownedValue.Handle)
						v.Value.Generation++
						writeState(t, f, "contactValues", ownedValue.Handle, v)
						writeState(t, f, "contactSlots", f.service.digest("contact-slot", b.Scope, b.Custody, ch), slot{Handle: ownedValue.Handle, Generation: v.Value.Generation})
					}
					f.clock.add(time.Minute)
					before := f.sender.calls()
					_, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("stale-resend"), Challenge: r.Challenge})
					if err == nil || f.sender.calls() != before {
						t.Fatal("stale contact sent again", err, f.sender.calls(), before)
					}
					if mode == "value-generation" {
						_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("stale-value-confirm"), Challenge: r.Challenge, Code: f.sender.code(value)})
						if !errors.Is(err, c.ErrConflict) {
							t.Fatal("stale contact value generation was confirmed", err)
						}
					}
				})
			}
		}
	}
}

func TestReviewM3ConsumerGenerationAdvanceUnknownAckAndReplayNeverRelinks(t *testing.T) {
	for _, signed := range []bool{false, true} {
		t.Run(fmt.Sprint("signed=", signed), func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			e := f.bind(t, "consumer-confirm", signed)
			b := f.binding(t, e)
			value := f.collectForConsumer(t, e, c.Phone, "+555900", b.ContactUntil)
			challenge, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("proof-start"), Channel: c.Phone, Purpose: c.VerifyContact, ContactHandle: value.Handle})
			if err != nil {
				t.Fatal(err)
			}
			input := c.Confirm{RequestID: reqID("proof-attach"), Challenge: challenge.Challenge, Code: f.sender.code("+555900")}
			var result c.Confirmation
			confirm := func() error {
				return f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
					p, out, err := a.PrepareConsume(ctx, e, input)
					if err != nil {
						return err
					}
					result = out
					if out.Replayed {
						if _, err = a.PreparedProof(p); !errors.Is(err, c.ErrOrder) {
							t.Fatal("historical replay exposed trusted relink authority", err)
						}
						return a.Apply(ctx, p)
					}
					proof, err := a.PreparedProof(p)
					if err != nil {
						return err
					}
					current := &consumerContact{}
					if err = a.Transaction().Get(ctx, record.NewRecordWithData(consumerContactKey(b), current)); err != nil {
						return err
					}
					if current.Handle != proof.ContactHandle || current.ValueGeneration != proof.ContactValueGeneration {
						return c.ErrConflict
					}
					current.Generation++
					current.Attachments++
					current.Proof = proof.ID
					if err = a.Apply(ctx, p); err != nil {
						return err
					}
					return a.Transaction().Set(ctx, record.NewRecordWithData(consumerContactKey(b), current))
				})
			}
			wrapper := &faultDB{DB: f.db, unknown: true}
			wrapper.armed.Store(true)
			f.service.db = wrapper
			assertDenied(t, confirm())
			first := f.consumer(t, e)
			if first.Generation != 1 || first.Attachments != 1 || first.Proof == "" {
				t.Fatal("first commit not atomic", first)
			}
			if err = confirm(); err != nil || !result.Replayed || result.ProofID != first.Proof || result.Current.ContactGeneration != 1 || !result.Current.ProofCurrent {
				t.Fatal("lost acknowledgment not recovered", result, err)
			}
			if got := f.consumer(t, e); got != first {
				t.Fatal("replay wrote linkage again", got, first)
			}
			withdrawn := first
			withdrawn.Generation++
			withdrawn.Consent = false
			f.setConsumer(t, e, withdrawn)
			if err = confirm(); err != nil || !result.Replayed || result.Current.ContactGeneration != 2 {
				t.Fatal("withdrawn receipt not separated from current state", result, err)
			}
			if got := f.consumer(t, e); got != withdrawn {
				t.Fatal("old confirmation regranted withdrawn consent", got)
			}
			f.replaceForConsumer(t, e, c.Phone, "+555901")
			replaced := f.consumer(t, e)
			if err = confirm(); err != nil || result.Current.ProofCurrent || result.ProofID != first.Proof || result.Current.ContactHandle != replaced.Handle {
				t.Fatal("replaced replay not current-safe", result, err)
			}
			if got := f.consumer(t, e); got != replaced || got.Consent || got.Attachments != 1 {
				t.Fatal("old confirmation relinked/regranted", got)
			}
		})
	}
}

func TestReviewM1ExistingSubjectRecoveryAndCurrentLinkAuthority(t *testing.T) {
	for _, mode := range []string{"revoked", "expired", "unqualified"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			e := f.bind(t, "identity-link", false)
			p := f.establish(t, e, c.Phone, "+222800")
			link, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("link"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "linked@example.test"})
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "revoked":
				if err = f.service.Revoke(ctx, evidence{"operator"}, Revoke{Kind: "proof", Scope: p.Scope, ID: p.ID, ExpectedGeneration: 1}); err != nil {
					t.Fatal(err)
				}
			case "expired":
				v := readState[proof](t, f, "proofs", p.ID)
				v.Value.ExpiresAt = f.clock.now().Add(-time.Second)
				writeState(t, f, "proofs", p.ID, v)
			case "unqualified":
				f.floor.PhoneQualified = false
				f.put(t, floorKey("test"), &f.floor)
			}
			_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("link-confirm"), Challenge: link.Challenge, Code: f.sender.code("linked@example.test")})
			assertDenied(t, err)
			_, err = f.service.Begin(ctx, e, c.Begin{RequestID: reqID("link-not-current"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "another@example.test"})
			assertDenied(t, err)
			// Establish is recovery, not a bypass for adding a new alias to an old subject.
			newAlias, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("not-recovery"), Channel: c.Email, Purpose: c.EstablishIdentity, Contact: "new@example.test"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("not-recovery-confirm"), Challenge: newAlias.Challenge, Code: f.sender.code("new@example.test")})
			assertDenied(t, err)
			f.floor.PhoneQualified = true
			f.put(t, floorKey("test"), &f.floor)
			reproof, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("fresh-phone-reproof"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+222800"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("fresh-phone-reproof-confirm"), Challenge: reproof.Challenge, Code: f.sender.code("+222800")}); err != nil {
				t.Fatal(err)
			}
			if err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				current, err := a.CurrentIdentity(ctx, e)
				if err == nil && current.Subject != p.Subject {
					t.Fatal("same linked phone recovery changed canonical principal")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCurrentIdentityRemediationPolicyLossBlocksPendingAndReceiptActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.bind(t, "identity-policy", false)
	p := f.establish(t, e, c.Phone, "+222900")
	pending, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("policy-pending"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "policy@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	b := f.binding(t, e)
	b.IdentityAllowed = false
	f.put(t, credentialKey(e.secret), &credential{Binding: b})
	f.clock.add(time.Minute)
	before := f.sender.calls()
	_, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("policy-resend"), Challenge: pending.Challenge})
	if !errors.Is(err, c.ErrDenied) || f.sender.calls() != before {
		t.Fatal("disabled identity remediation resent", err)
	}
	_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("policy-consume"), Challenge: pending.Challenge, Code: f.sender.code("policy@example.test")})
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("disabled identity remediation consumed", err)
	}
	// A genuine proof remains an identity fact; disabling this operation is not
	// permission to rewrite/revoke the principal or silently alter contact facts.
	if err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		current, err := a.CurrentIdentity(ctx, e)
		if err == nil && current.Subject != p.Subject {
			t.Fatal("policy change rebound identity")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	accepted := readState[receipt](t, f, "receipts", f.service.digest("begin-receipt", b.Scope, b.Custody, reqID("begin"+e.secret+"+222900")))
	_, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("confirm" + e.secret + "+222900"), Challenge: accepted.Challenge.Challenge, Code: f.sender.code("+222900")})
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("newly unauthorized exact receipt recovery accepted", err)
	}
}
