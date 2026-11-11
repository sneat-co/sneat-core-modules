// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func (f statusFixture) valueTrim(t *testing.T, until time.Time) c.SignedContactValueTrim {
	t.Helper()
	b := f.binding(t, f.e)
	return c.SignedContactValueTrim{Scope: b.Scope, Custody: b.Custody, Channel: f.v.Channel, ContactHandle: f.v.Handle,
		ContactValueGeneration: f.v.Generation, EffectiveContactUntil: until, Retire: until.IsZero()}
}

func (f statusFixture) trimValue(input c.SignedContactValueTrim, operator any, afterApply error) error {
	return f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		p, err := a.(c.SignedContactValueRetentionAttempt).PrepareTrimSignedContactValue(ctx, operator, input)
		if err != nil {
			return err
		}
		if err := a.Apply(ctx, p); err != nil {
			return err
		}
		return afterApply
	})
}

func (f statusFixture) valueEnvelope(t *testing.T) envelope {
	t.Helper()
	var v envelope
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("contactValues", f.v.Handle), &v)); err != nil {
		t.Fatal(err)
	}
	return v
}

func (f statusFixture) assertValue(t *testing.T, cutoff time.Time, secret sealed) {
	t.Helper()
	v := readState[contact](t, f.fixture, "contactValues", f.v.Handle)
	if got := f.valueEnvelope(t).ExpiresAt; !got.Equal(cutoff) || v.Value != f.v || v.Secret != secret || v.Revoked != (secret == (sealed{})) {
		t.Fatal("effective deadline, immutable value, or ciphertext mismatch", got, v.Value, v.Revoked)
	}
}

func (f statusFixture) assertOwnValue(t *testing.T, want c.ContactValue, wantErr error) {
	t.Helper()
	err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		got, err := a.(c.SignedOwnContactAttempt).CurrentSignedOwnContact(ctx, f.e, f.v.Handle)
		if got != want {
			t.Fatal("own contact projection changed", got)
		}
		return err
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("own contact error = %v, want %v", err, wantErr)
	}
}

func TestSignedContactRetentionShortensLinkedValueAndStatusAtomically(t *testing.T) {
	f := newStatusFixture(t, true)
	link, issued := f.issue(t, "issued-before-retention", f.v.ExpiresAt)
	original := f.valueEnvelope(t)
	originalMarker := f.marker(t)
	secret := readState[contact](t, f.fixture, "contactValues", f.v.Handle).Secret
	op := evidence{"operator"}
	cutoff := f.clock.now().Add(2 * time.Minute)
	trim := f.valueTrim(t, cutoff)
	abort := errors.New("abort after both owning writes")
	if err := f.trimValue(trim, op, abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if f.valueEnvelope(t) != original || f.marker(t) != originalMarker {
		t.Fatal("consumer rollback changed value or linked marker")
	}
	fault := &traceDB{DB: f.db, failWrite: 2}
	f.service.db = fault
	if err := f.trimValue(trim, op, nil); err == nil {
		t.Fatal("second write failure was swallowed")
	}
	f.service.db = f.db
	if f.valueEnvelope(t) != original || f.marker(t) != originalMarker {
		t.Fatal("value committed when the linked marker write failed")
	}
	if err := f.trimValue(trim, op, nil); err != nil {
		t.Fatal(err)
	}
	f.assertValue(t, cutoff, secret)
	if got := f.marker(t); !got.ExpiresAt.Equal(cutoff) || got.JSON != originalMarker.JSON {
		t.Fatal("marker failed to retain only its unchanged linkage through cutoff")
	}
	f.assertOwnValue(t, f.v, nil)
	if err := f.trimValue(f.valueTrim(t, f.v.ExpiresAt), op, nil); err != nil {
		t.Fatal(err)
	}
	f.assertValue(t, cutoff, secret)
	if !f.marker(t).ExpiresAt.Equal(cutoff) || !f.consumer(t, f.e).Consent {
		t.Fatal("later policy extended retention or removed still-current consent")
	}
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		p, err := a.CurrentContactProof(ctx, f.e, f.v.Handle, link.ProofID)
		if p != issued {
			t.Fatal("future shortening rewrote the original proof")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, reissued := f.issue(t, "issue-before-new-cutoff", f.v.ExpiresAt)
	if !reissued.ExpiresAt.Equal(cutoff) || !f.marker(t).ExpiresAt.Equal(cutoff) {
		t.Fatal("new proof or marker exceeded the effective cutoff")
	}

	f.clock.add(2 * time.Minute)
	f.assertOwnValue(t, c.ContactValue{}, c.ErrDenied)
	if err := f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
		_, err := a.CurrentContactProof(ctx, f.e, f.v.Handle, link.ProofID)
		return err
	}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("old protected proof survived the effective cutoff", err)
	}
	if err := f.trimValue(trim, op, nil); err != nil {
		t.Fatal(err)
	}
	f.assertValue(t, cutoff, sealed{})
	if marker := readState[signedContactStatus](t, f.fixture, "receipts", f.markerKey(t)); marker != redactedSignedContactStatus {
		t.Fatal("due raw trim retained proof linkage")
	}
	f.assertStatus(t, f.e, link, f.v.ExpiresAt, c.SignedContactStatusUnknown, nil)
	if err := f.trimValue(f.valueTrim(t, f.v.ExpiresAt), op, nil); err != nil {
		t.Fatal(err)
	}
	f.assertValue(t, cutoff, sealed{})
}

func TestSignedContactRetentionUnverifiedReplayAndBoundedSweep(t *testing.T) {
	f := newStatusFixture(t, true)
	op := evidence{"operator"}
	cutoff := f.clock.now().Add(time.Minute)
	if err := f.trimValue(f.valueTrim(t, cutoff), op, nil); err != nil {
		t.Fatal(err)
	}
	sweep := func(want int) {
		t.Helper()
		result, err := f.service.Sweep(f.ctx, op, Sweep{Collection: "contactValues", Limit: 1, BudgetMillis: 1000})
		if err != nil || result.Examined != 1 || result.Changed != want {
			t.Fatal("scoped contact sweep", result, err)
		}
	}
	collect := c.Collect{RequestID: reqID("consumer-collect"), Channel: c.Email, Contact: statusAddress, ExpiresAt: f.v.ExpiresAt}
	replay := func() (result c.ContactValueResult, err error) {
		err = f.service.Transact(f.ctx, func(ctx context.Context, a *Attempt) error {
			p, out, err := a.PrepareCollect(ctx, f.e, collect)
			result = out
			if err != nil {
				return err
			}
			return a.Apply(ctx, p)
		})
		return
	}
	if out, err := replay(); err != nil || out.Current != f.v || out.OperationGeneration != f.v.Generation {
		t.Fatal("exact original collect could not replay", out, err)
	}
	secret := readState[contact](t, f.fixture, "contactValues", f.v.Handle).Secret
	sweep(0)
	f.assertValue(t, cutoff, secret)
	f.clock.add(time.Minute)
	if out, err := replay(); !errors.Is(err, c.ErrDenied) || out != (c.ContactValueResult{}) {
		t.Fatal("old replay reopened the expired value", out, err)
	}
	sweep(1)
	f.assertValue(t, cutoff, sealed{})
	f.clock.add(72 * time.Hour)
	sweep(1)
	if err := f.db.Get(f.ctx, record.NewRecordWithData(f.service.key("contactValues", f.v.Handle), &envelope{})); !record.IsNotFound(err) {
		t.Fatal("redacted row remained past its bounded cleanup window", err)
	}
	if err := f.trimValue(f.valueTrim(t, f.v.ExpiresAt), op, nil); err != nil {
		t.Fatal("maintenance retry failed after physical cleanup", err)
	}
	b := f.binding(t, f.e)
	b.Until = f.clock.now().Add(time.Hour)
	f.put(t, credentialKey(f.e.secret), &credential{Binding: b})
	f.replaceForConsumer(t, f.e, c.Email, "replacement-after-sweep@example.test")
	replacement := f.consumer(t, f.e)
	if replacement.Handle == f.v.Handle || replacement.ValueGeneration != f.v.Generation+1 {
		t.Fatal("sweep forgot the exact slot generation", replacement)
	}
	if err := f.trimValue(f.valueTrim(t, f.v.ExpiresAt), op, nil); !errors.Is(err, c.ErrDenied) {
		t.Fatal("old maintenance touched a replacement", err)
	}
}

func TestSignedContactRetentionValidatesOwningAuthorityAndExactStorage(t *testing.T) {
	op := evidence{"operator"}
	for _, tc := range []struct {
		name string
		want error
		edit func(*testing.T, statusFixture, *c.SignedContactValueTrim)
	}{
		{"invalid-channel", c.ErrInvalid, func(_ *testing.T, _ statusFixture, r *c.SignedContactValueTrim) { r.Channel = "fax" }},
		{"foreign-scope", c.ErrDenied, func(_ *testing.T, _ statusFixture, r *c.SignedContactValueTrim) { r.Scope += "-foreign" }},
		{"foreign-custody", c.ErrDenied, func(_ *testing.T, _ statusFixture, r *c.SignedContactValueTrim) { r.Custody += "-foreign" }},
		{"wrong-channel", c.ErrDenied, func(_ *testing.T, _ statusFixture, r *c.SignedContactValueTrim) { r.Channel = c.Phone }},
		{"wrong-generation", c.ErrDenied, func(_ *testing.T, _ statusFixture, r *c.SignedContactValueTrim) { r.ContactValueGeneration++ }},
		{"wrong-value-tuple", c.ErrDenied, func(t *testing.T, f statusFixture, _ *c.SignedContactValueTrim) {
			row := readState[contact](t, f.fixture, "contactValues", f.v.Handle)
			row.Custody += "-foreign"
			writeState(t, f.fixture, "contactValues", f.v.Handle, row)
		}},
		{"malformed-slot", c.ErrUnavailable, func(t *testing.T, f statusFixture, r *c.SignedContactValueTrim) {
			id := f.service.digest("contact-slot", r.Scope, r.Custody, r.Channel)
			rawEnvelope(t, f.fixture, "contactSlots", id, func(v *envelope) { v.JSON = "{" })
		}},
		{"duplicate-slot-authority", c.ErrUnavailable, func(t *testing.T, f statusFixture, r *c.SignedContactValueTrim) {
			id := f.service.digest("contact-slot", r.Scope, r.Custody, r.Channel)
			rawEnvelope(t, f.fixture, "contactSlots", id, func(v *envelope) {
				v.JSON = fmt.Sprintf(`{"Handle":"contradictory","Handle":%q,"Generation":1}`, r.ContactHandle)
			})
		}},
		{"mistyped-slot-generation", c.ErrUnavailable, func(t *testing.T, f statusFixture, r *c.SignedContactValueTrim) {
			id := f.service.digest("contact-slot", r.Scope, r.Custody, r.Channel)
			rawEnvelope(t, f.fixture, "contactSlots", id, func(v *envelope) {
				v.JSON = fmt.Sprintf(`{"Handle":%q,"Generation":"1"}`, r.ContactHandle)
			})
		}},
		{"malformed-value", c.ErrUnavailable, func(t *testing.T, f statusFixture, _ *c.SignedContactValueTrim) {
			rawEnvelope(t, f.fixture, "contactValues", f.v.Handle, func(v *envelope) { v.JSON = "{" })
		}},
		{"malformed-marker", c.ErrUnavailable, func(t *testing.T, f statusFixture, _ *c.SignedContactValueTrim) {
			f.issue(t, "malformed-marker", f.v.ExpiresAt)
			rawEnvelope(t, f.fixture, "receipts", f.markerKey(t), func(v *envelope) { v.JSON = "{" })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, true)
			trim := f.valueTrim(t, f.clock.now())
			tc.edit(t, f, &trim)
			before := f.valueEnvelope(t)
			if err := f.trimValue(trim, op, nil); !errors.Is(err, tc.want) || f.valueEnvelope(t) != before {
				t.Fatal("failed maintenance changed the value or returned the wrong error", err)
			}
		})
	}

	f := newStatusFixture(t, true)
	trim := f.valueTrim(t, f.clock.now())
	if err := f.trimValue(trim, evidence{"unauthorized-operator"}, nil); !errors.Is(err, c.ErrDenied) {
		t.Fatal("foreign operator trimmed value", err)
	}
	if err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		r := a.(c.SignedContactValueRetentionAttempt)
		if _, err := r.PrepareTrimSignedContactValue(ctx, op, trim); err != nil {
			return err
		}
		_, err := r.PrepareTrimSignedContactValue(ctx, op, trim)
		return err
	}); !errors.Is(err, c.ErrOrder) {
		t.Fatal("second maintenance plan was admitted", err)
	}
	guest := newStatusFixture(t, false)
	before := guest.valueEnvelope(t)
	if err := guest.trimValue(guest.valueTrim(t, guest.clock.now()), op, nil); !errors.Is(err, c.ErrDenied) || guest.valueEnvelope(t) != before {
		t.Fatal("guest slot admitted signed maintenance", err)
	}
	guest.begin(t, "legacy-guest-after-denied-trim")
	b := guest.binding(t, guest.e)
	b.ContactUntil = guest.clock.now().Add(15 * time.Minute)
	guest.put(t, credentialKey(guest.e.secret), &credential{Binding: b})
	guest.replaceForConsumer(t, guest.e, c.Email, "guest-replaced@example.test")
	guest.assertValue(t, b.ContactUntil, sealed{})
	guest.clock.add(72*time.Hour + 15*time.Minute)
	if _, err := guest.service.Sweep(guest.ctx, op, Sweep{Collection: "contactValues", Limit: 10, BudgetMillis: 1000}); err != nil {
		t.Fatal(err)
	}
	guest.assertValue(t, b.ContactUntil, sealed{})
}

func TestSignedContactRetentionRejectsAmbiguousValueWithoutRedaction(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
	}{
		{"contradictory-custody", `{"Scope":`, `{"Custody":"contradictory-owner","Scope":`},
		{"case-aliased-custody", `{"Scope":`, `{"custody":"contradictory-owner","Scope":`},
		{"nested-value-generation", `"Value":{`, `"Value":{"Generation":99,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, true)
			f.issue(t, "ambiguous-value-linkage", f.v.ExpiresAt)
			marker := f.marker(t)
			rawEnvelope(t, f.fixture, "contactValues", f.v.Handle, func(v *envelope) {
				replacement := strings.Replace(v.JSON, tc.before, tc.after, 1)
				if replacement == v.JSON {
					t.Fatal("fixture did not add contradictory identity")
				}
				v.JSON = replacement
			})
			before := f.valueEnvelope(t)
			if err := f.trimValue(f.valueTrim(t, f.clock.now()), evidence{"operator"}, nil); !errors.Is(err, c.ErrUnavailable) ||
				f.valueEnvelope(t) != before || f.marker(t) != marker {
				t.Fatal("ambiguous contact authorized destructive maintenance", err)
			}
		})
	}
}

func TestSignedContactRetirementRedactsAndDoesNotReopenOldCeremony(t *testing.T) {
	f := newStatusFixture(t, true)
	f.issue(t, "proof-before-retirement", f.v.ExpiresAt)
	pending := f.begin(t, "pending-before-retirement")
	op := evidence{"operator"}
	trim := f.valueTrim(t, time.Time{})
	if err := f.trimValue(trim, op, nil); !errors.Is(err, c.ErrDenied) {
		t.Fatal("retirement claimed for open scope", err)
	}
	if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "scope", Scope: trim.Scope, ExpectedGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	if err := f.trimValue(f.valueTrim(t, f.v.ExpiresAt), op, nil); !errors.Is(err, c.ErrDenied) {
		t.Fatal("closed scope admitted normal retention trim", err)
	}
	if err := f.trimValue(trim, op, nil); err != nil {
		t.Fatal(err)
	}
	f.assertValue(t, f.clock.now(), sealed{})
	if got := readState[signedContactStatus](t, f.fixture, "receipts", f.markerKey(t)); got != redactedSignedContactStatus {
		t.Fatal("retirement retained proof linkage")
	}
	if result, err := f.service.Confirm(f.ctx, f.e, pending); !errors.Is(err, c.ErrDenied) || result != (c.Confirmation{}) {
		t.Fatal("old ceremony revived a retired value", result, err)
	}
}

type afterContactCommitDB struct {
	dal.DB
	after func()
}

func (db *afterContactCommitDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	err := db.DB.RunReadwriteTransaction(ctx, work, opts...)
	if err == nil && db.after != nil {
		after := db.after
		db.after = nil
		after()
	}
	return err
}

func TestSignedContactRetentionFencesExistingOTPAtTheEffectiveCutoff(t *testing.T) {
	f := newStatusFixture(t, true)
	old := f.begin(t, "challenge-before-shortening")
	cutoff := f.clock.now().Add(3 * time.Minute)
	if err := f.trimValue(f.valueTrim(t, cutoff), evidence{"operator"}, nil); err != nil {
		t.Fatal(err)
	}
	f.clock.add(time.Minute)
	req := c.Resend{RequestID: reqID("resend-before-cutoff"), Challenge: old.Challenge}
	start, err := f.service.Resend(f.ctx, f.e, req)
	if err != nil || start.ExpiresInSeconds != 120 || f.sender.calls() != 2 {
		t.Fatal("pre-cutoff resend did not use the reduced lifetime", start, err, f.sender.calls())
	}
	pending := f.begin(t, "another-pending")
	pendingState := readState[challenge](t, f.fixture, "challenges", pending.Challenge)
	if !pendingState.ExpiresAt.Equal(cutoff) {
		t.Fatal("new challenge exceeded effective contact cutoff")
	}
	confirmed := f.begin(t, "confirmed-before-cutoff")
	first, err := f.service.Confirm(f.ctx, f.e, confirmed)
	if err != nil || !first.Current.ProofCurrent || first.ProofID == "" {
		t.Fatal("valid OTP lost authority before cutoff", first, err)
	}
	f.clock.add(2 * time.Minute)
	if _, err := f.service.Begin(f.ctx, f.e, c.Begin{RequestID: reqID("new-after-cutoff"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: f.v.Handle}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("new OTP opened at the cutoff", err)
	}
	if _, err := f.service.Confirm(f.ctx, f.e, pending); !errors.Is(err, c.ErrDenied) {
		t.Fatal("pending OTP confirmed at the cutoff", err)
	}
	if replay, err := f.service.Resend(f.ctx, f.e, req); err != nil || replay != start || f.sender.calls() != 4 {
		t.Fatal("historical resend retry lost its receipt or dispatched again", replay, err, f.sender.calls())
	}
	if replay, err := f.service.Confirm(f.ctx, f.e, confirmed); err != nil || !replay.Replayed || replay.ProofID != first.ProofID || replay.Current.ProofCurrent {
		t.Fatal("exact historical confirm restored current proof", replay, err)
	}
}

func TestSignedContactRetentionCancelsPostCommitProviderDispatch(t *testing.T) {
	op := evidence{"operator"}
	for _, tc := range []struct {
		name    string
		pending bool
		change  func(*testing.T, statusFixture)
	}{
		{"begin-cutoff", false, func(t *testing.T, f statusFixture) {
			cutoff := f.clock.now().Add(time.Second)
			if err := f.trimValue(f.valueTrim(t, cutoff), op, nil); err != nil {
				t.Fatal(err)
			}
			f.clock.add(time.Second)
		}},
		{"resend-due-redaction", true, func(t *testing.T, f statusFixture) {
			if err := f.trimValue(f.valueTrim(t, f.clock.now()), op, nil); err != nil {
				t.Fatal(err)
			}
		}},
		{"retired-scope", false, func(t *testing.T, f statusFixture) {
			b := f.binding(t, f.e)
			if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "scope", Scope: b.Scope, ExpectedGeneration: 1}); err != nil {
				t.Fatal(err)
			}
		}},
		{"malformed-scope", false, func(t *testing.T, f statusFixture) {
			id := f.service.digest("scope-retirement", f.binding(t, f.e).Scope)
			f.put(t, f.service.key("scopeRetirements", id), &envelope{1, id, retainedUntil(), "{"})
		}},
		{"revoked-session", false, func(t *testing.T, f statusFixture) {
			b := f.binding(t, f.e)
			id := f.service.digest("session", b.Scope, b.Session)
			if err := f.service.Revoke(f.ctx, op, Revoke{Kind: "session", Scope: b.Scope, ID: id, ExpectedGeneration: 1}); err != nil {
				t.Fatal(err)
			}
		}},
		{"stale-generation", false, func(t *testing.T, f statusFixture) {
			b := f.binding(t, f.e)
			v := readState[contact](t, f.fixture, "contactValues", f.v.Handle)
			v.Value.Generation++
			writeState(t, f.fixture, "contactValues", f.v.Handle, v)
			writeState(t, f.fixture, "contactSlots", f.service.digest("contact-slot", b.Scope, b.Custody, v.Value.Channel), slot{f.v.Handle, v.Value.Generation})
		}},
		{"elapsed-challenge", false, func(_ *testing.T, f statusFixture) {
			f.clock.add(10 * time.Minute)
		}},
		{"closed-writer-floor", false, func(t *testing.T, f statusFixture) {
			f.floor.Generation++
			f.floor.Writers = false
			if err := f.service.InstallFloor(f.ctx, op, f.floor.Generation-1, f.floor); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, true)
			var pending c.Confirm
			if tc.pending {
				pending = f.begin(t, "start-before-resend")
				f.clock.add(time.Minute)
			}
			db := &afterContactCommitDB{DB: f.db, after: func() { tc.change(t, f) }}
			f.service.db = db
			before := f.sender.calls()
			var result c.ChallengeResult
			var err error
			if tc.pending {
				result, err = f.service.Resend(f.ctx, f.e, c.Resend{RequestID: reqID("commit-then-shorten-resend"), Challenge: pending.Challenge})
			} else {
				result, err = f.service.Begin(f.ctx, f.e, c.Begin{RequestID: reqID("commit-then-shorten-begin"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: f.v.Handle})
			}
			if err != nil || result.Outcome != "accepted" || f.sender.calls() != before || db.after != nil ||
				f.sender.outcomes[len(f.sender.outcomes)-1] != c.DeliveryFailed {
				t.Fatal("committed OTP with stale authority reached a provider", result, err, f.sender.calls(), before)
			}
		})
	}
}

func TestSignedContactRetentionSweepRedactsDespiteMalformedSlot(t *testing.T) {
	f := newStatusFixture(t, true)
	op := evidence{"operator"}
	input := f.valueTrim(t, f.clock.now().Add(time.Second))
	if err := f.trimValue(input, op, nil); err != nil {
		t.Fatal(err)
	}
	id := f.service.digest("contact-slot", input.Scope, input.Custody, input.Channel)
	rawEnvelope(t, f.fixture, "contactSlots", id, func(v *envelope) { v.JSON = "{" })
	f.clock.add(time.Second)
	out, err := f.service.Sweep(f.ctx, op, Sweep{Collection: "contactValues", Limit: 1, BudgetMillis: 1000})
	if err != nil || out.Changed != 1 {
		t.Fatal("corrupt slot blocked previously authorized raw redaction", out, err)
	}
	f.assertValue(t, input.EffectiveContactUntil, sealed{})
	f.clock.add(72 * time.Hour)
	if _, err := f.service.Sweep(f.ctx, op, Sweep{Collection: "contactValues", Limit: 1, BudgetMillis: 1000}); !errors.Is(err, c.ErrUnavailable) {
		t.Fatal("corrupt slot authorized early metadata deletion", err)
	}
	f.assertValue(t, input.EffectiveContactUntil, sealed{})
}

func TestSignedContactRetentionRechecksTimeAfterProviderGuardRead(t *testing.T) {
	f := newStatusFixture(t, true)
	cutoff := f.clock.now().Add(time.Second)
	if err := f.trimValue(f.valueTrim(t, cutoff), evidence{"operator"}, nil); err != nil {
		t.Fatal(err)
	}
	db := &afterContactCommitDB{DB: f.db}
	db.after = func() {
		// The challenge commits while current. The second callback runs only
		// after the post-commit read guard captured its transaction time.
		db.after = func() { f.clock.add(time.Second) }
	}
	f.service.db = db
	start, err := f.service.Begin(f.ctx, f.e, c.Begin{RequestID: reqID("expires-after-guard-read"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: f.v.Handle})
	if err != nil || start.Outcome != "accepted" || f.sender.calls() != 0 || db.after != nil ||
		len(f.sender.outcomes) != 1 || f.sender.outcomes[0] != c.DeliveryFailed {
		t.Fatal("provider call outlived the cutoff during guard read", start, err, f.sender.calls())
	}
}
