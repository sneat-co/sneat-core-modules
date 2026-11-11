// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"errors"
	"testing"
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func prepareContactResendFixture(t *testing.T, signed bool) (statusFixture, c.Resend, c.SignedContactResendWitness) {
	t.Helper()
	f := newStatusFixture(t, signed)
	current := f.consumer(t, f.e)
	current.Generation = 4
	f.setConsumer(t, f.e, current)
	result, err := f.service.Begin(f.ctx, f.e, c.Begin{
		RequestID: reqID("prepare-opaque-resend-begin"), Channel: c.Email, Purpose: c.VerifyContact,
		ContactHandle: f.v.Handle, ExpectedContactGeneration: current.Generation,
	})
	if err != nil || f.sender.calls() != 1 {
		t.Fatal("fixture begin did not send once", result, err)
	}
	f.clock.add(time.Minute)
	return f, c.Resend{RequestID: reqID("prepare-opaque-resend"), Challenge: result.Challenge},
		c.SignedContactResendWitness{Channel: c.Email, ContactHandle: f.v.Handle, ContactValueGeneration: f.v.Generation,
			ContactGeneration: current.Generation}
}

func TestPreparedSignedContactResendWitnessAndReplay(t *testing.T) {
	f, req, want := prepareContactResendFixture(t, true)
	cutoff := f.clock.now().Add(time.Second)
	var first c.ChallengeResult
	var committedPlan c.PreparedPlan
	if err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		s := a.(c.SignedContactResendAttempt)
		if got, err := s.PreparedSignedContactResend(forgedContractPlan{}); got != (c.SignedContactResendWitness{}) || !errors.Is(err, c.ErrOrder) {
			t.Fatal("forged plan exposed a witness", got, err)
		}
		p, result, err := a.PrepareResend(ctx, f.e, req)
		if err != nil {
			return err
		}
		committedPlan, first = p, result
		if err := s.LimitPreparedSignedContactResend(p, cutoff); !errors.Is(err, c.ErrOrder) {
			t.Fatal("limit applied without inspecting owning witness", err)
		}
		got, err := s.PreparedSignedContactResend(p)
		if err != nil || got != want {
			t.Fatal("incorrect producer-owned witness", got, err)
		}
		if err := a.Apply(ctx, p); !errors.Is(err, c.ErrOrder) {
			t.Fatal("inspected fresh signed resend applied without a cap", err)
		}
		if err := s.LimitPreparedSignedContactResend(p, time.Time{}); !errors.Is(err, c.ErrInvalid) {
			t.Fatal("accepted a zero product cutoff", err)
		}
		if err := s.LimitPreparedSignedContactResend(p, cutoff); err != nil {
			return err
		}
		if err := a.Apply(ctx, p); err != nil {
			return err
		}
		if got, err := s.PreparedSignedContactResend(p); got != (c.SignedContactResendWitness{}) || !errors.Is(err, c.ErrOrder) {
			t.Fatal("applied plan exposed a witness", got, err)
		}
		return nil
	}); err != nil || first.Outcome != "accepted" || f.sender.calls() != 2 {
		t.Fatal("authorized fresh resend did not send once", first, err, f.sender.calls())
	}
	f.clock.add(time.Second)
	if err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
		s := a.(c.SignedContactResendAttempt)
		if err := s.LimitPreparedSignedContactResend(committedPlan, f.v.ExpiresAt); !errors.Is(err, c.ErrOrder) {
			t.Fatal("a different attempt reused the plan", err)
		}
		p, result, err := a.PrepareResend(ctx, f.e, req)
		if err != nil || result != first {
			t.Fatal("exact retry lost its historical result", result, err)
		}
		got, err := s.PreparedSignedContactResend(p)
		if err != nil || got != (c.SignedContactResendWitness{}) {
			t.Fatal("historical replay exposed fresh dispatch authority", got, err)
		}
		if err := s.LimitPreparedSignedContactResend(p, cutoff); !errors.Is(err, c.ErrOrder) {
			t.Fatal("historical replay accepted a delivery limit", err)
		}
		return a.Apply(ctx, p)
	}); err != nil || f.sender.calls() != 2 {
		t.Fatal("historical replay dispatched again", err, f.sender.calls())
	}
}

func TestPreparedSignedContactResendDeniesCutoffBeforeApply(t *testing.T) {
	for _, test := range []string{"expired-before-limit", "expired-after-limit"} {
		t.Run(test, func(t *testing.T) {
			f, req, want := prepareContactResendFixture(t, true)
			cutoff := f.clock.now().Add(time.Second)
			err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
				p, _, err := a.PrepareResend(ctx, f.e, req)
				if err != nil {
					return err
				}
				s := a.(c.SignedContactResendAttempt)
				got, err := s.PreparedSignedContactResend(p)
				if err != nil || got != want {
					t.Fatal("producer witness not available while current", got, err)
				}
				if test == "expired-before-limit" {
					f.clock.add(time.Second)
					if err := s.LimitPreparedSignedContactResend(p, cutoff); !errors.Is(err, c.ErrDenied) {
						t.Fatal("admitted a deadline that had already elapsed", err)
					}
					if err := s.LimitPreparedSignedContactResend(p, f.v.ExpiresAt); !errors.Is(err, c.ErrDenied) {
						t.Fatal("later cutoff reopened expired delivery", err)
					}
				} else {
					if err := s.LimitPreparedSignedContactResend(p, cutoff); err != nil {
						return err
					}
					f.clock.add(time.Second)
				}
				return a.Apply(ctx, p)
			})
			state := readState[challenge](t, f.fixture, "challenges", req.Challenge)
			if !errors.Is(err, c.ErrDenied) || f.sender.calls() != 1 || state.Sends != 1 || state.Generation != 1 ||
				!f.valueEnvelope(t).ExpiresAt.Equal(f.v.ExpiresAt) {
				t.Fatal("expired product policy persisted or sent a new challenge", err, f.sender.calls(), state.Sends)
			}
		})
	}
}

func TestPreparedSignedContactResendFinalProviderCheckUsesTheSmallestProductCutoff(t *testing.T) {
	for _, timing := range []string{"after-apply", "after-final-read"} {
		t.Run(timing, func(t *testing.T) {
			f, req, want := prepareContactResendFixture(t, true)
			cutoff := f.clock.now().Add(time.Second)
			db := &afterContactCommitDB{DB: f.db}
			advance := func() { f.clock.add(time.Second) }
			if timing == "after-apply" {
				db.after = advance
			} else {
				db.after = func() { db.after = advance }
			}
			f.service.db = db
			err := f.service.Run(f.ctx, func(ctx context.Context, a c.Attempt) error {
				p, _, err := a.PrepareResend(ctx, f.e, req)
				if err != nil {
					return err
				}
				s := a.(c.SignedContactResendAttempt)
				got, err := s.PreparedSignedContactResend(p)
				if err != nil || got != want {
					t.Fatal("wrong signed witness", got, err)
				}
				for _, until := range []time.Time{cutoff.Add(time.Second), cutoff, f.v.ExpiresAt} {
					if err := s.LimitPreparedSignedContactResend(p, until); err != nil {
						return err
					}
				}
				return a.Apply(ctx, p)
			})
			state := readState[challenge](t, f.fixture, "challenges", req.Challenge)
			if err != nil || state.Sends != 2 || state.Generation != 2 || f.sender.calls() != 1 || db.after != nil ||
				len(f.sender.outcomes) != 2 || f.sender.outcomes[1] != c.DeliveryFailed ||
				!f.valueEnvelope(t).ExpiresAt.Equal(f.v.ExpiresAt) {
				t.Fatal("provider ignored earlier product deadline before shared trim", err, f.sender.calls(), state.Sends)
			}
		})
	}
}

func TestPreparedSignedContactResendLeavesGuestAndDirectSignedResendCompatible(t *testing.T) {
	guest, req, _ := prepareContactResendFixture(t, false)
	if err := guest.service.Run(guest.ctx, func(ctx context.Context, a c.Attempt) error {
		p, _, err := a.PrepareResend(ctx, guest.e, req)
		if err != nil {
			return err
		}
		s := a.(c.SignedContactResendAttempt)
		if got, err := s.PreparedSignedContactResend(p); got != (c.SignedContactResendWitness{}) || !errors.Is(err, c.ErrOrder) {
			t.Fatal("guest plan exposed signed authority", got, err)
		}
		return a.Apply(ctx, p)
	}); err != nil || guest.sender.calls() != 2 {
		t.Fatal("legacy guest resend changed", err, guest.sender.calls())
	}
	if out, err := guest.service.Resend(guest.ctx, guest.e, req); err != nil || out.Outcome != "accepted" || guest.sender.calls() != 2 {
		t.Fatal("legacy guest retry changed", out, err, guest.sender.calls())
	}

	signed, req, _ := prepareContactResendFixture(t, true)
	if out, err := signed.service.Resend(signed.ctx, signed.e, req); err != nil || out.Outcome != "accepted" || signed.sender.calls() != 2 {
		t.Fatal("direct signed callers now require optional integration", out, err, signed.sender.calls())
	}
}
