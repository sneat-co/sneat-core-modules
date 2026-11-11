// Copyright 2026 Sneat Co.
package guestverification

import (
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

type preparedSignedResend struct {
	witness       c.SignedContactResendWitness
	cutoff        time.Time
	requiresLimit bool
}

func (a *Attempt) signedResendPlan(prepared c.PreparedPlan) (*Plan, error) {
	p, ok := prepared.(*Plan)
	if !ok || p == nil || p.attempt != a || !a.live || a.tx.wrote || p.applied || p.signedResend == nil {
		return nil, c.ErrOrder
	}
	return p, nil
}

func (a *Attempt) preparedSignedContactResend(prepared c.PreparedPlan) (c.SignedContactResendWitness, error) {
	p, err := a.signedResendPlan(prepared)
	if err != nil {
		return c.SignedContactResendWitness{}, err
	}
	if len(p.deliveries) != 0 {
		p.signedResend.requiresLimit = true
	}
	return p.signedResend.witness, nil
}

func (a *Attempt) limitPreparedSignedContactResend(prepared c.PreparedPlan, effective time.Time) error {
	p, err := a.signedResendPlan(prepared)
	if err != nil {
		return err
	}
	r := p.signedResend
	if !r.requiresLimit {
		return c.ErrOrder
	}
	if effective.IsZero() {
		return c.ErrInvalid
	}
	d := &p.deliveries[0]
	r.cutoff = earlierDeadline(d.Value.ExpiresAt, effective)
	d.Value.ExpiresAt = r.cutoff
	if !a.service.ports.Now().Before(r.cutoff) {
		return c.ErrDenied
	}
	return nil
}
