// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"crypto/hmac"
	"errors"
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func (a *Attempt) loadChallenge(ctx context.Context, b c.Binding, id string) (challenge, error) {
	var v challenge
	ok, err := a.load(ctx, "challenges", id, &v)
	if err != nil {
		return v, err
	}
	if !ok || !sameBinding(v.Binding, b) || v.Generation < 1 || v.Sends < 1 || v.Sends > 3 || v.Attempts < 0 || v.Attempts > 5 || v.CreatedAt.After(a.now) || v.ExpiresAt.After(v.CreatedAt.Add(600*time.Second)) {
		return v, c.ErrDenied
	}
	return v, nil
}
func (a *Attempt) PrepareResend(ctx context.Context, evidence any, r c.Resend) (*Plan, c.ChallengeResult, error) {
	if err := a.reserve(); err != nil {
		return nil, c.ChallengeResult{}, err
	}
	b, f, err := a.authenticate(ctx, evidence, true)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if !requestID.MatchString(r.RequestID) {
		return nil, c.ChallengeResult{}, c.ErrInvalid
	}
	v, err := a.loadChallenge(ctx, b, r.Challenge)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if !a.channelReady(b, f, v.Channel) {
		return nil, c.ChallengeResult{}, c.ErrDenied
	}
	if v.Purpose != c.VerifyContact && !b.IdentityAllowed {
		return nil, c.ChallengeResult{}, c.ErrDenied
	}
	s := a.service
	key := s.digest("resend-receipt", b.Scope, b.Custody, r.RequestID)
	digest := s.digest("resend", b.Target, r)
	var previous receipt
	exists, err := a.load(ctx, "receipts", key, &previous)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if exists {
		if previous.Digest != digest {
			return nil, c.ChallengeResult{}, c.ErrConflict
		}
		p := a.plan()
		if b.UID != "" && v.Purpose == c.VerifyContact {
			p.signedResend = &preparedSignedResend{}
		}
		return p, previous.Challenge, nil
	}
	if v.Consumed || v.Terminal || !a.now.Before(v.ExpiresAt) || v.Sends >= 3 || a.now.Before(v.LastSent.Add(60*time.Second)) {
		return nil, c.ChallengeResult{}, c.ErrRate
	}
	if v.Purpose == c.VerifyContact {
		if b.ContactGeneration != v.Binding.ContactGeneration {
			return nil, c.ChallengeResult{}, c.ErrConflict
		}
		current, e := a.contact(ctx, b, v.ContactHandle, true)
		if e != nil {
			return nil, c.ChallengeResult{}, e
		}
		if current.Value.Generation != v.ValueGeneration {
			return nil, c.ChallengeResult{}, c.ErrConflict
		}
		if b.UID != "" {
			v.ExpiresAt = earlierDeadline(v.ExpiresAt, current.effectiveUntil)
		}
	}
	if _, err = a.session(ctx, b); err != nil {
		return nil, c.ChallengeResult{}, err
	}
	value, err := s.open(v.Secret, r.Challenge)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	code, err := s.code()
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	v.Generation++
	v.Sends++
	v.LastSent = a.now
	v.CodeHash = s.codeHash(r.Challenge, v.Generation, code)
	p := a.plan()
	if err = a.rate(ctx, p, b, ""); err != nil {
		return nil, c.ChallengeResult{}, err
	}
	result := a.challengeResult(r.Challenge, v)
	p.save("challenges", r.Challenge, v, b.Until.Add(72*time.Hour))
	p.save("receipts", key, receipt{Digest: digest, Challenge: result}, b.Until.Add(72*time.Hour))
	p.deliveries = []delivery{challengeDelivery(b, v, r.Challenge, value, code)}
	if p.deliveries[0].signed != nil {
		p.signedResend = &preparedSignedResend{witness: c.SignedContactResendWitness{
			Channel: v.Channel, ContactHandle: v.ContactHandle,
			ContactValueGeneration: v.ValueGeneration, ContactGeneration: b.ContactGeneration,
		}}
	}
	return p, result, nil
}

// PrepareConsume is the owning verification ceremony. Wrong codes/expiry are
// committed outcomes: attempts cannot disappear by rolling back an error return.
func (a *Attempt) PrepareConsume(ctx context.Context, evidence any, r c.Confirm) (*Plan, c.Confirmation, error) {
	if err := a.reserve(); err != nil {
		return nil, c.Confirmation{}, err
	}
	b, f, err := a.authenticate(ctx, evidence, true)
	if err != nil {
		return nil, c.Confirmation{}, err
	}
	if !requestID.MatchString(r.RequestID) {
		return nil, c.Confirmation{}, c.ErrInvalid
	}
	s := a.service
	v, err := a.loadChallenge(ctx, b, r.Challenge)
	if err != nil {
		return nil, c.Confirmation{}, err
	}
	if !a.channelReady(b, f, v.Channel) {
		return nil, c.Confirmation{}, c.ErrDenied
	}
	if v.Purpose != c.VerifyContact && !b.IdentityAllowed {
		return nil, c.Confirmation{}, c.ErrDenied
	}
	session, err := a.session(ctx, b)
	if err != nil {
		return nil, c.Confirmation{}, err
	}
	key := s.digest("confirm-receipt", b.Scope, b.Custody, r.RequestID)
	digest := s.digest("confirm", b.Target, r)
	var previous receipt
	exists, err := a.load(ctx, "receipts", key, &previous)
	if err != nil {
		return nil, c.Confirmation{}, err
	}
	if exists {
		if previous.Digest != digest {
			return nil, c.Confirmation{}, c.ErrConflict
		}
		p := a.plan()
		result := previous.Confirmation
		result.Replayed = true
		result.Current = c.ConfirmationCurrent{ContactGeneration: b.ContactGeneration}
		if previous.Confirmation.ProofID != "" {
			value, e := a.currentProof(ctx, b, previous.Confirmation.ProofID)
			if e != nil && !errors.Is(e, c.ErrDenied) {
				return nil, c.Confirmation{}, e
			}
			result.Current.ProofCurrent = e == nil
			if v.Purpose == c.VerifyContact {
				var slot slot
				ok, e := a.load(ctx, "contactSlots", s.digest("contact-slot", b.Scope, b.Custody, v.Channel), &slot)
				if e != nil {
					return nil, c.Confirmation{}, e
				}
				if ok {
					result.Current.ContactHandle = slot.Handle
					result.Current.ContactValueGeneration = slot.Generation
					current, e := a.contact(ctx, b, slot.Handle, true)
					if e != nil && !errors.Is(e, c.ErrDenied) {
						return nil, c.Confirmation{}, e
					}
					result.Current.ProofCurrent = result.Current.ProofCurrent && e == nil && current.Value.Channel == value.Value.Channel
				}
				result.Current.ProofCurrent = result.Current.ProofCurrent && ok && slot.Handle == value.Value.ContactHandle && slot.Generation == value.Value.ContactValueGeneration
			}
		}
		return p, result, nil
	}
	var contactUntil time.Time
	if v.Purpose == c.VerifyContact {
		if b.ContactGeneration != v.Binding.ContactGeneration {
			return nil, c.Confirmation{}, c.ErrConflict
		}
		current, e := a.contact(ctx, b, v.ContactHandle, true)
		if e != nil {
			return nil, c.Confirmation{}, e
		}
		if current.Value.Generation != v.ValueGeneration {
			return nil, c.Confirmation{}, c.ErrConflict
		}
		contactUntil = current.effectiveUntil
	}
	p := a.plan()
	if err = a.rate(ctx, p, b, ""); err != nil {
		return nil, c.Confirmation{}, err
	}
	result := c.Confirmation{Outcome: "invalid_or_expired"}
	if v.Consumed || v.Terminal || !a.now.Before(v.ExpiresAt) || v.Attempts >= 5 {
		v.Terminal = true
	} else if !hmac.Equal([]byte(v.CodeHash), []byte(s.codeHash(r.Challenge, v.Generation, r.Code))) {
		v.Attempts++
		if v.Attempts >= 5 {
			v.Terminal = true
		}
	} else {
		var canonical string
		var identityGeneration int64
		if v.Purpose != c.VerifyContact {
			if v.Purpose == c.LinkIdentityChannel {
				prior, e := a.currentProof(ctx, b, session.Proof)
				if e != nil {
					return nil, c.Confirmation{}, e
				}
				if prior.Value.Subject != session.Subject || prior.Value.Subject != v.LinkSubject || prior.Value.IdentityGeneration != v.LinkIdentityGeneration || !a.channelReady(b, f, prior.Value.Channel) {
					return nil, c.Confirmation{}, c.ErrDenied
				}
			}
			var link alias
			ok, e := a.load(ctx, "aliases", v.Alias, &link)
			if e != nil {
				return nil, c.Confirmation{}, e
			}
			if ok && (link.Scope != b.Scope || link.Channel != v.Channel || link.Retired) {
				return nil, c.Confirmation{}, c.ErrDenied
			}
			if !ok && session.Subject != "" && v.Purpose != c.LinkIdentityChannel {
				return nil, c.Confirmation{}, c.ErrDenied
			}
			if ok {
				canonical = link.Subject
			} else if session.Subject != "" {
				canonical = session.Subject
			} else {
				canonical, err = s.randomID()
				if err != nil {
					return nil, c.Confirmation{}, err
				}
			}
			if session.Subject != "" && session.Subject != canonical {
				return nil, c.Confirmation{}, c.ErrConflict
			}
			var owner subject
			found, e := a.load(ctx, "subjects", canonical, &owner)
			if e != nil {
				return nil, c.Confirmation{}, e
			}
			if found {
				if owner.Scope != b.Scope || owner.Revoked || owner.Generation < 1 {
					return nil, c.Confirmation{}, c.ErrDenied
				}
			} else {
				if ok {
					return nil, c.Confirmation{}, c.ErrDenied
				}
				owner = subject{Scope: b.Scope, Generation: 1}
				p.save("subjects", canonical, owner, retainedUntil())
			}
			identityGeneration = owner.Generation
			if !ok {
				p.save("aliases", v.Alias, alias{Scope: b.Scope, Subject: canonical, Channel: v.Channel}, retainedUntil())
			}
		}
		proofID, e := s.randomID()
		if e != nil {
			return nil, c.Confirmation{}, e
		}
		until := a.now.Add(24 * time.Hour)
		if b.Until.Before(until) {
			until = b.Until
		}
		if b.UID != "" && v.Purpose == c.VerifyContact {
			until = earlierDeadline(until, contactUntil)
		}
		value := c.Proof{Version: 1, Issuer: s.config.Issuer, Realm: s.config.Realm, Scope: b.Scope, Subject: canonical, Custody: b.Custody, Session: b.Session, IdentityGeneration: identityGeneration, SessionGeneration: b.SessionGeneration, Channel: v.Channel, ContactHandle: v.ContactHandle, ContactValueGeneration: v.ValueGeneration, ID: proofID, Generation: 1, VerifiedAt: a.now, ExpiresAt: until, SessionUntil: b.Until}
		p.proof = &value
		if b.UID != "" && v.Purpose == c.VerifyContact {
			p.signedContact = &b
		}
		p.save("proofs", proofID, proof{Value: value}, until.Add(72*time.Hour))
		if v.Purpose != c.VerifyContact {
			session.Subject = canonical
			session.Proof = proofID
			p.save("sessions", s.digest("session", b.Scope, b.Session), session, b.Until.Add(72*time.Hour))
		}
		v.Consumed = true
		v.Terminal = true
		v.ProofID = proofID
		result = c.Confirmation{Outcome: "confirmed", ProofID: proofID, Current: c.ConfirmationCurrent{ContactGeneration: b.ContactGeneration, ContactHandle: v.ContactHandle, ContactValueGeneration: v.ValueGeneration, ProofCurrent: true}}
	}
	if v.Terminal {
		v.Secret = sealed{}
		v.CodeHash = ""
	}
	p.save("challenges", r.Challenge, v, b.Until.Add(72*time.Hour))
	p.save("receipts", key, receipt{Digest: digest, Confirmation: result}, b.Until.Add(72*time.Hour))
	return p, result, nil
}
func retainedUntil() time.Time { return time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC) }

// Convenience commands retain prepared results only after known commit success.
func (s *Service) Begin(ctx context.Context, evidence any, r c.Begin) (out c.ChallengeResult, err error) {
	err = s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		p, result, e := a.PrepareBegin(ctx, evidence, r)
		if e != nil {
			return e
		}
		out = result
		return a.Apply(ctx, p)
	})
	if err != nil {
		out = c.ChallengeResult{}
	}
	return
}
func (s *Service) Resend(ctx context.Context, evidence any, r c.Resend) (out c.ChallengeResult, err error) {
	err = s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		p, result, e := a.PrepareResend(ctx, evidence, r)
		if e != nil {
			return e
		}
		out = result
		return a.Apply(ctx, p)
	})
	if err != nil {
		out = c.ChallengeResult{}
	}
	return
}
func (s *Service) Confirm(ctx context.Context, evidence any, r c.Confirm) (out c.Confirmation, err error) {
	err = s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		p, result, e := a.PrepareConsume(ctx, evidence, r)
		if e != nil {
			return e
		}
		out = result
		return a.Apply(ctx, p)
	})
	if err != nil {
		out = c.Confirmation{}
	}
	return
}
