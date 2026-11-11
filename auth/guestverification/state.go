// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

type session struct {
	Binding        c.Binding
	Subject, Proof string
	Revoked        bool
	Generation     int64
}
type subject struct {
	Scope      string
	Generation int64
	Revoked    bool
}
type alias struct {
	Scope, Subject string
	Channel        c.Channel
	Retired        bool
}
type proof struct {
	Value   c.Proof
	Revoked bool
}
type contact struct {
	Scope, Custody string
	Value          c.ContactValue
	Secret         sealed
	Revoked        bool
	effectiveUntil time.Time
}
type slot struct {
	Handle     string
	Generation int64
}
type challenge struct {
	LinkSubject                                  string
	LinkIdentityGeneration                       int64
	Binding                                      c.Binding
	Channel                                      c.Channel
	Purpose                                      c.Purpose
	ContactHandle, Alias, CodeHash               string
	Secret                                       sealed
	Generation, Attempts, Sends, ValueGeneration int64
	CreatedAt, ExpiresAt, LastSent               time.Time
	Consumed, Terminal                           bool
	ProofID                                      string
}
type receipt struct {
	Digest       string
	Challenge    c.ChallengeResult
	Confirmation c.Confirmation
	Contact      c.ContactValueResult
}
type counter struct {
	Window time.Time
	Count  int64
}

// Legacy signed sessions start at generation one. The old sweeper set
// Revoked at bearer expiry without advancing it; explicit revoke advances it.
func (v session) legacySignedBearerExpiry(now time.Time) bool {
	return v.Revoked && v.Generation == 1 && v.Binding.UID != "" && v.Binding.Visitor == "" &&
		v.Subject == "" && v.Proof == "" && !v.Binding.Until.IsZero() && !now.Before(v.Binding.Until)
}

func (a *Attempt) session(ctx context.Context, b c.Binding) (session, error) {
	return a.readSession(ctx, b, false)
}

func (a *Attempt) readSession(ctx context.Context, b c.Binding, signedOwn bool) (session, error) {
	var v session
	ok, err := a.load(ctx, "sessions", a.service.digest("session", b.Scope, b.Session), &v)
	if err != nil {
		return v, err
	}
	if !ok {
		return session{Binding: b, Generation: 1}, nil
	}
	if !sameSessionAuthority(v.Binding, b) || v.Generation < 1 {
		return v, c.ErrDenied
	}
	if signedOwn {
		// A fresh signed request supplies the current bearer deadline.
		if v.Generation != 1 || v.Binding.Target == "" || v.Binding.Until.IsZero() || v.Revoked && !v.legacySignedBearerExpiry(a.now) {
			return v, c.ErrDenied
		}
	} else if v.Revoked || v.Binding.Target != b.Target || !a.now.Before(v.Binding.Until) {
		return v, c.ErrDenied
	}
	return v, nil
}
func (s *Service) exactProofIdentity(p c.Proof, id string) bool {
	return p.ID == id && p.Version == 1 && p.Issuer == s.config.Issuer && p.Realm == s.config.Realm
}

func (a *Attempt) currentProof(ctx context.Context, b c.Binding, id string) (proof, error) {
	var p proof
	ok, err := a.load(ctx, "proofs", id, &p)
	if err != nil {
		return p, err
	}
	if !ok || p.Revoked || !a.service.exactProofIdentity(p.Value, id) || p.Value.Generation < 1 || p.Value.Scope != b.Scope || p.Value.Custody != b.Custody || p.Value.Session != b.Session || p.Value.SessionGeneration != b.SessionGeneration || !a.now.Before(p.Value.ExpiresAt) || !a.now.Before(p.Value.SessionUntil) {
		return p, c.ErrDenied
	}
	if p.Value.Subject != "" {
		var s subject
		ok, err = a.load(ctx, "subjects", p.Value.Subject, &s)
		if err != nil {
			return p, err
		}
		if !ok || s.Scope != b.Scope || s.Revoked || s.Generation != p.Value.IdentityGeneration {
			return p, c.ErrDenied
		}
	}
	return p, nil
}

// CurrentIdentity rereads the selected real proof, session, subject and deployment
// channel qualification. Contact presence/consent never selects a voting subject.
func (a *Attempt) CurrentIdentity(ctx context.Context, evidence any) (c.Proof, error) {
	b, f, err := a.authenticate(ctx, evidence, false)
	if err != nil {
		return c.Proof{}, err
	}
	v, err := a.session(ctx, b)
	if err != nil {
		return c.Proof{}, err
	}
	if b.UID != "" || v.Subject == "" || v.Proof == "" {
		return c.Proof{}, c.ErrDenied
	}
	p, err := a.currentProof(ctx, b, v.Proof)
	if err != nil {
		return c.Proof{}, err
	}
	if p.Value.Subject != v.Subject || !a.channelReady(b, f, p.Value.Channel) {
		return c.Proof{}, c.ErrDenied
	}
	return p.Value, nil
}

// CurrentContactProof returns no raw contact and never upgrades a signed user or
// an unverified Visitor to another identity kind.
func (a *Attempt) CurrentContactProof(ctx context.Context, evidence any, handle, id string) (c.Proof, error) {
	return a.readContactProof(ctx, evidence, handle, id, false)
}

func (a *Attempt) readContactProof(ctx context.Context, evidence any, handle, id string, signedOwn bool) (c.Proof, error) {
	b, f, err := a.authenticateContact(ctx, evidence, false, signedOwn)
	if err != nil {
		return c.Proof{}, err
	}
	value, err := a.contact(ctx, b, handle, true)
	if err != nil {
		return c.Proof{}, err
	}
	p, err := a.currentProof(ctx, b, id)
	if err != nil {
		return c.Proof{}, err
	}
	if p.Value.ContactHandle != handle || p.Value.Channel != value.Value.Channel || p.Value.ContactValueGeneration != value.Value.Generation || !a.channelReady(b, f, p.Value.Channel) || signedOwn && p.Value.Subject != "" {
		return c.Proof{}, c.ErrDenied
	}
	return p.Value, nil
}
func (a *Attempt) contact(ctx context.Context, b c.Binding, handle string, current bool) (contact, error) {
	var v contact
	ok, storedUntil, err := a.loadWithExpiry(ctx, "contactValues", handle, &v)
	if err != nil {
		return v, err
	}
	v.effectiveUntil = v.Value.ExpiresAt
	if b.UID != "" {
		v.effectiveUntil = earlierDeadline(v.effectiveUntil, storedUntil)
	}
	if !ok || v.Scope != b.Scope || v.Custody != b.Custody || v.Revoked || v.Value.Handle != handle || v.Value.Generation < 1 || !a.now.Before(v.effectiveUntil) {
		return v, c.ErrDenied
	}
	if current {
		var s slot
		ok, err = a.load(ctx, "contactSlots", a.service.digest("contact-slot", b.Scope, b.Custody, v.Value.Channel), &s)
		if err != nil {
			return v, err
		}
		if !ok || s.Handle != handle || s.Generation != v.Value.Generation {
			return v, c.ErrDenied
		}
	}
	return v, nil
}
func (a *Attempt) CurrentContact(ctx context.Context, evidence any, handle string) (c.ContactValue, error) {
	return a.readContact(ctx, evidence, handle, false)
}

func (a *Attempt) readContact(ctx context.Context, evidence any, handle string, signedOwn bool) (c.ContactValue, error) {
	b, _, err := a.authenticateContact(ctx, evidence, false, signedOwn)
	if err != nil {
		return c.ContactValue{}, err
	}
	v, err := a.contact(ctx, b, handle, true)
	return v.Value, err
}

// PrepareCollect supports a policy-permitted unverified contact without sending
// a challenge or manufacturing proof/identity. Consent is owned by the consumer.
func (a *Attempt) PrepareCollect(ctx context.Context, evidence any, r c.Collect) (*Plan, c.ContactValueResult, error) {
	if err := a.reserve(); err != nil {
		return nil, c.ContactValueResult{}, err
	}
	b, _, err := a.authenticate(ctx, evidence, true)
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	if !requestID.MatchString(r.RequestID) || r.ExpectedGeneration < 0 || r.Channel == c.Email && !b.EmailAllowed || r.Channel == c.Phone && !b.PhoneAllowed || !a.now.Before(r.ExpiresAt) || r.ExpiresAt.After(b.ContactUntil) || b.ContactUntil.After(a.now.AddDate(0, 0, 365)) || b.Visitor != "" && b.ContactUntil.After(b.Until) {
		return nil, c.ContactValueResult{}, c.ErrInvalid
	}
	value, err := normalize(r.Channel, r.Contact)
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	s := a.service
	action := "collect"
	if r.ReplaceHandle != "" {
		action = "replace"
	}
	key := s.digest("contact-value-receipt", b.Scope, b.Custody, action, r.RequestID)
	digest := s.digest("collect", b.Target, r)
	var old receipt
	exists, err := a.load(ctx, "receipts", key, &old)
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	if exists {
		if old.Digest != digest {
			return nil, c.ContactValueResult{}, c.ErrConflict
		}
		var active slot
		ok, e := a.load(ctx, "contactSlots", s.digest("contact-slot", b.Scope, b.Custody, r.Channel), &active)
		if e != nil {
			return nil, c.ContactValueResult{}, e
		}
		if !ok {
			return nil, c.ContactValueResult{}, c.ErrDenied
		}
		current, e := a.contact(ctx, b, active.Handle, true)
		if e != nil {
			return nil, c.ContactValueResult{}, e
		}
		result := old.Contact
		result.Current = current.Value
		return a.plan(), result, nil
	}
	var current slot
	slotID := s.digest("contact-slot", b.Scope, b.Custody, r.Channel)
	_, err = a.load(ctx, "contactSlots", slotID, &current)
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	if current.Generation != r.ExpectedGeneration || current.Handle != r.ReplaceHandle || current.Generation == int64(^uint64(0)>>1) {
		return nil, c.ContactValueResult{}, c.ErrConflict
	}
	var prior contact
	var priorUntil time.Time
	if current.Handle != "" {
		ok, until, e := a.loadWithExpiry(ctx, "contactValues", current.Handle, &prior)
		priorUntil = until
		if e != nil {
			return nil, c.ContactValueResult{}, e
		}
		if ok && (prior.Scope != b.Scope || prior.Custody != b.Custody || prior.Value.Handle != current.Handle) {
			return nil, c.ContactValueResult{}, c.ErrDenied
		}
	}
	id, err := s.randomID()
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	encrypted, err := s.seal(value, id)
	if err != nil {
		return nil, c.ContactValueResult{}, err
	}
	v := contact{Scope: b.Scope, Custody: b.Custody, Value: c.ContactValue{Handle: id, Channel: r.Channel, Generation: current.Generation + 1, ExpiresAt: r.ExpiresAt}, Secret: encrypted}
	result := c.ContactValueResult{OperationGeneration: v.Value.Generation, Current: v.Value}
	p := a.plan()
	if current.Handle != "" && b.UID != "" {
		if err = a.prepareRedactReplacedContactStatus(ctx, p, b, r.Channel, current); err != nil {
			return nil, c.ContactValueResult{}, err
		}
	}
	if current.Handle != "" && prior.Value.Handle != "" {
		prior.Revoked = true
		prior.Secret = sealed{}
		redactedUntil := r.ExpiresAt
		if b.UID != "" {
			redactedUntil = earlierDeadline(earlierDeadline(prior.Value.ExpiresAt, priorUntil), redactedUntil)
		}
		p.save("contactValues", current.Handle, prior, redactedUntil)
	}
	lifetime := b.Until.Add(72 * time.Hour)
	if b.UID != "" {
		lifetime = retainedUntil()
	}
	p.save("contactValues", id, v, r.ExpiresAt)
	p.save("contactSlots", slotID, slot{id, v.Value.Generation}, lifetime)
	p.save("receipts", key, receipt{Digest: digest, Contact: result}, lifetime)
	return p, result, nil
}

func (a *Attempt) rate(ctx context.Context, p *Plan, b c.Binding, startAlias string) error {
	type limit struct {
		id  string
		max int64
	}
	limits := []limit{{a.service.digest("network-rate", b.Network), 20}}
	if startAlias != "" {
		limits = append(limits, limit{a.service.digest("alias-rate", startAlias), 5}, limit{a.service.digest("session-rate", b.Scope, b.Session), 5}, limit{"global", 1000})
	}
	values := make([]counter, len(limits))
	for i, l := range limits {
		_, err := a.load(ctx, "limits", l.id, &values[i])
		if err != nil {
			return err
		}
		if values[i].Window.IsZero() || !a.now.Before(values[i].Window.Add(time.Hour)) {
			values[i] = counter{Window: a.now}
		}
		if values[i].Count >= l.max {
			return c.ErrRate
		}
	}
	for i, l := range limits {
		values[i].Count++
		p.save("limits", l.id, values[i], values[i].Window.Add(2*time.Hour))
	}
	return nil
}
func (s *Service) code() (string, error) {
	v, err := rand.Int(s.ports.Random, big.NewInt(100000000))
	if err != nil {
		return "", c.ErrUnavailable
	}
	return fmt.Sprintf("%08d", v.Int64()), nil
}
func (s *Service) codeHash(id string, generation int64, code string) string {
	h := hmac.New(sha256.New, s.config.CodeKey)
	_, _ = fmt.Fprintf(h, "%s:%d:%s", id, generation, code)
	return hex.EncodeToString(h.Sum(nil))
}
func (a *Attempt) challengeResult(id string, v challenge) c.ChallengeResult {
	seconds := int64(v.ExpiresAt.Sub(a.now) / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	return c.ChallengeResult{Challenge: id, Outcome: "accepted", ExpiresInSeconds: seconds, ResendAfterSeconds: 60}
}

func (a *Attempt) PrepareBegin(ctx context.Context, evidence any, r c.Begin) (*Plan, c.ChallengeResult, error) {
	if err := a.reserve(); err != nil {
		return nil, c.ChallengeResult{}, err
	}
	b, f, err := a.authenticate(ctx, evidence, true)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if !requestID.MatchString(r.RequestID) || !a.channelReady(b, f, r.Channel) {
		return nil, c.ChallengeResult{}, c.ErrDenied
	}
	s := a.service
	session, err := a.session(ctx, b)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if r.Purpose != c.EstablishIdentity && r.Purpose != c.LinkIdentityChannel && r.Purpose != c.VerifyContact {
		return nil, c.ChallengeResult{}, c.ErrInvalid
	}
	var value, handle string
	var valueGeneration int64
	var contactUntil time.Time
	var linkSubject string
	var linkIdentityGeneration int64
	if r.Purpose == c.VerifyContact {
		if r.Contact != "" || r.ExpectedContactGeneration != b.ContactGeneration {
			return nil, c.ChallengeResult{}, c.ErrConflict
		}
		v, e := a.contact(ctx, b, r.ContactHandle, true)
		if e != nil {
			return nil, c.ChallengeResult{}, e
		}
		if v.Value.Channel != r.Channel {
			return nil, c.ChallengeResult{}, c.ErrInvalid
		}
		handle = r.ContactHandle
		valueGeneration = v.Value.Generation
		contactUntil = v.effectiveUntil
		value, err = s.open(v.Secret, handle)
	} else {
		if b.UID != "" || !b.IdentityAllowed || r.ContactHandle != "" || r.ExpectedContactGeneration != 0 {
			return nil, c.ChallengeResult{}, c.ErrDenied
		}
		if r.Purpose == c.LinkIdentityChannel {
			if session.Subject == "" || session.Proof == "" {
				return nil, c.ChallengeResult{}, c.ErrDenied
			}
			prior, e := a.currentProof(ctx, b, session.Proof)
			if e != nil {
				return nil, c.ChallengeResult{}, e
			}
			if prior.Value.Subject != session.Subject || !a.channelReady(b, f, prior.Value.Channel) {
				return nil, c.ChallengeResult{}, c.ErrDenied
			}
			linkSubject = prior.Value.Subject
			linkIdentityGeneration = prior.Value.IdentityGeneration
		}
		value, err = normalize(r.Channel, r.Contact)
	}
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	key := s.digest("begin-receipt", b.Scope, b.Custody, r.RequestID)
	digest := s.digest("begin", b.Target, r)
	var previous receipt
	exists, err := a.load(ctx, "receipts", key, &previous)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	if exists {
		if previous.Digest != digest {
			return nil, c.ChallengeResult{}, c.ErrConflict
		}
		return a.plan(), previous.Challenge, nil
	}
	id, err := s.randomID()
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	code, err := s.code()
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	encrypted, err := s.seal(value, id)
	if err != nil {
		return nil, c.ChallengeResult{}, err
	}
	until := a.now.Add(600 * time.Second)
	if b.Until.Before(until) {
		until = b.Until
	}
	if b.UID != "" {
		until = earlierDeadline(until, contactUntil)
	}
	v := challenge{Binding: b, Channel: r.Channel, Purpose: r.Purpose, ContactHandle: handle, Alias: s.digest("alias", b.Scope, r.Channel, value), CodeHash: s.codeHash(id, 1, code), Secret: encrypted, Generation: 1, Sends: 1, ValueGeneration: valueGeneration, CreatedAt: a.now, ExpiresAt: until, LastSent: a.now, LinkSubject: linkSubject, LinkIdentityGeneration: linkIdentityGeneration}
	p := a.plan()
	if err = a.rate(ctx, p, b, v.Alias); err != nil {
		return nil, c.ChallengeResult{}, err
	}
	result := a.challengeResult(id, v)
	p.save("sessions", s.digest("session", b.Scope, b.Session), session, b.Until.Add(72*time.Hour))
	p.save("challenges", id, v, b.Until.Add(72*time.Hour))
	p.save("receipts", key, receipt{Digest: digest, Challenge: result}, b.Until.Add(72*time.Hour))
	p.deliveries = []delivery{challengeDelivery(b, v, id, value, code)}
	return p, result, nil
}
