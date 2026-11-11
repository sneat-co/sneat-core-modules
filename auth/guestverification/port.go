// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

var _ c.Producer = (*Service)(nil)

// Run exposes same-store composition solely through the contract package.
func (s *Service) Run(ctx context.Context, work c.Work) error {
	if work == nil {
		return c.ErrInvalid
	}
	return s.Transact(ctx, func(ctx context.Context, a *Attempt) error { return work(ctx, contractAttempt{a}) })
}

type contractAttempt struct{ owned *Attempt }

var _ c.SignedOwnContactAttempt = contractAttempt{}

func (p *Plan) VerificationPlanVersion() int                    { return 1 }
func (a contractAttempt) Transaction() dal.ReadwriteTransaction { return a.owned.Transaction() }
func (a contractAttempt) PrepareBegin(ctx context.Context, evidence any, r c.Begin) (c.PreparedPlan, c.ChallengeResult, error) {
	p, out, err := a.owned.PrepareBegin(ctx, evidence, r)
	return p, out, err
}
func (a contractAttempt) PrepareResend(ctx context.Context, evidence any, r c.Resend) (c.PreparedPlan, c.ChallengeResult, error) {
	p, out, err := a.owned.PrepareResend(ctx, evidence, r)
	return p, out, err
}
func (a contractAttempt) PrepareConsume(ctx context.Context, evidence any, r c.Confirm) (c.PreparedPlan, c.Confirmation, error) {
	p, out, err := a.owned.PrepareConsume(ctx, evidence, r)
	return p, out, err
}
func (a contractAttempt) PrepareCollect(ctx context.Context, evidence any, r c.Collect) (c.PreparedPlan, c.ContactValueResult, error) {
	p, out, err := a.owned.PrepareCollect(ctx, evidence, r)
	return p, out, err
}
func (a contractAttempt) Apply(ctx context.Context, p c.PreparedPlan) error {
	plan, ok := p.(*Plan)
	if !ok {
		return c.ErrOrder
	}
	return a.owned.Apply(ctx, plan)
}
func (a contractAttempt) PreparedProof(p c.PreparedPlan) (c.Proof, error) {
	plan, ok := p.(*Plan)
	if !ok {
		return c.Proof{}, c.ErrOrder
	}
	return a.owned.PreparedProof(plan)
}
func (a contractAttempt) CurrentIdentity(ctx context.Context, evidence any) (c.Proof, error) {
	return a.owned.CurrentIdentity(ctx, evidence)
}
func (a contractAttempt) CurrentContactProof(ctx context.Context, evidence any, handle, id string) (c.Proof, error) {
	return a.owned.CurrentContactProof(ctx, evidence, handle, id)
}
func (a contractAttempt) CurrentContact(ctx context.Context, evidence any, handle string) (c.ContactValue, error) {
	return a.owned.CurrentContact(ctx, evidence, handle)
}

func (a contractAttempt) AuthorizeSignedOwnContact(ctx context.Context, evidence any, write bool) error {
	_, _, err := a.owned.authenticateContact(ctx, evidence, write, true)
	return err
}

func (a contractAttempt) CurrentSignedOwnContact(ctx context.Context, evidence any, handle string) (c.ContactValue, error) {
	value, err := a.owned.readContact(ctx, evidence, handle, true)
	if err != nil {
		return c.ContactValue{}, err
	}
	return value, nil
}

func (a contractAttempt) CurrentSignedOwnContactProofExpiry(ctx context.Context, evidence any, handle, id string) (time.Time, error) {
	p, err := a.owned.readContactProof(ctx, evidence, handle, id, true)
	return p.ExpiresAt, err
}

var _ c.SignedContactStatusAttempt = contractAttempt{}

func (a contractAttempt) PrepareSignedContactStatus(ctx context.Context, evidence any, preparedConsume c.PreparedPlan, effective time.Time) error {
	p, ok := preparedConsume.(*Plan)
	if !ok {
		return c.ErrOrder
	}
	return a.owned.prepareSignedContactStatus(ctx, evidence, p, effective)
}

func (a contractAttempt) ReadSignedContactTerminalStatus(ctx context.Context, evidence any, link c.SignedContactProofLink, effective time.Time) (c.SignedContactTerminalStatus, error) {
	return a.owned.readSignedContactTerminalStatus(ctx, evidence, link, effective)
}

func (a contractAttempt) PrepareTrimSignedContactStatus(ctx context.Context, operator any, trim c.SignedContactStatusTrim) (c.PreparedPlan, error) {
	p, err := a.owned.prepareTrimSignedContactStatus(ctx, operator, trim)
	return p, err
}

var _ c.SignedContactValueRetentionAttempt = contractAttempt{}

func (a contractAttempt) PrepareTrimSignedContactValue(ctx context.Context, operator any, trim c.SignedContactValueTrim) (c.PreparedPlan, error) {
	p, err := a.owned.prepareTrimSignedContactValue(ctx, operator, trim)
	return p, err
}

var _ c.SignedContactResendAttempt = contractAttempt{}

func (a contractAttempt) PreparedSignedContactResend(prepared c.PreparedPlan) (c.SignedContactResendWitness, error) {
	return a.owned.preparedSignedContactResend(prepared)
}

func (a contractAttempt) LimitPreparedSignedContactResend(prepared c.PreparedPlan, effective time.Time) error {
	return a.owned.limitPreparedSignedContactResend(prepared, effective)
}
