// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

const signedContactStatusCollection = "receipts"

type signedContactStatus struct {
	Version        int
	ProofDigest    string
	ProofExpiresAt time.Time
	Revoked        bool
}

var redactedSignedContactStatus = signedContactStatus{Version: 1}

func (s *Service) signedContactStatusKey(scope, custody string, channel c.Channel, handle string, generation int64) string {
	return s.digest("signed-contact-proof-status-1", scope, custody, channel, handle, generation)
}

func (s *Service) signedContactProofDigest(id string, generation int64) string {
	return s.digest("signed-contact-proof-link-1", id, generation)
}

func validSignedContactProofLink(link c.SignedContactProofLink) bool {
	return (link.Channel == c.Email || link.Channel == c.Phone) && identifier.MatchString(link.ContactHandle) &&
		identifier.MatchString(link.ProofID) && link.ContactValueGeneration > 0 && link.ProofGeneration > 0
}

type signedContactStatusEnvelope struct {
	signedContactStatus
	retainUntil time.Time
}

func (a *Attempt) loadSignedContactStatus(ctx context.Context, id string) (signedContactStatusEnvelope, bool, error) {
	var v signedContactStatusEnvelope
	ok, until, err := a.loadWithExpiry(ctx, signedContactStatusCollection, id, &v.signedContactStatus)
	v.retainUntil = until
	if err != nil || !ok {
		return v, ok, err
	}
	if v.signedContactStatus != redactedSignedContactStatus && (v.Version != 1 || len(v.ProofDigest) != 64 ||
		!identifier.MatchString(v.ProofDigest) || v.ProofExpiresAt.IsZero()) {
		return signedContactStatusEnvelope{}, false, c.ErrUnavailable
	}
	return v, true, nil
}

func (a *Attempt) prepareSignedContactStatus(ctx context.Context, evidence any, p *Plan, effective time.Time) error {
	proof, err := a.PreparedProof(p)
	if err != nil {
		return err
	}
	if p.signedContact == nil {
		return c.ErrOrder
	}
	b, _, err := a.authenticate(ctx, evidence, true)
	if err != nil {
		return err
	}
	if !sameBinding(*p.signedContact, b) || b.ContactGeneration != p.signedContact.ContactGeneration {
		return c.ErrDenied
	}
	v, err := a.contact(ctx, b, proof.ContactHandle, true)
	if err != nil {
		return err
	}
	if !a.now.Before(effective) || effective.After(v.Value.ExpiresAt) {
		return c.ErrDenied
	}
	effective = earlierDeadline(effective, v.effectiveUntil)
	id := a.service.signedContactStatusKey(b.Scope, b.Custody, proof.Channel, proof.ContactHandle, proof.ContactValueGeneration)
	prior, ok, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return err
	}
	if ok {
		if prior.signedContactStatus == redactedSignedContactStatus || !a.now.Before(prior.retainUntil) {
			return c.ErrDenied
		}
		if prior.retainUntil.Before(effective) {
			effective = prior.retainUntil
		}
	}
	status := signedContactStatus{Version: 1, ProofDigest: a.service.signedContactProofDigest(proof.ID, proof.Generation),
		ProofExpiresAt: proof.ExpiresAt}
	p.save(signedContactStatusCollection, id, status, effective)
	p.signedContact = nil
	return nil
}

func (a *Attempt) readSignedContactTerminalStatus(ctx context.Context, evidence any, link c.SignedContactProofLink, effective time.Time) (c.SignedContactTerminalStatus, error) {
	if !validSignedContactProofLink(link) || effective.IsZero() {
		return "", c.ErrInvalid
	}
	b, _, err := a.authenticateContact(ctx, evidence, false, true)
	if err != nil {
		return "", err
	}
	if !a.now.Before(effective) {
		return c.SignedContactStatusUnknown, nil
	}
	id := a.service.signedContactStatusKey(b.Scope, b.Custody, link.Channel, link.ContactHandle, link.ContactValueGeneration)
	v, ok, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return "", err
	}
	if !ok || !a.now.Before(v.retainUntil) || v.ProofDigest != a.service.signedContactProofDigest(link.ProofID, link.ProofGeneration) {
		return c.SignedContactStatusUnknown, nil
	}
	// The current producer slot also fences replacement by older writers.
	var current slot
	ok, err = a.load(ctx, "contactSlots", a.service.digest("contact-slot", b.Scope, b.Custody, link.Channel), &current)
	if err != nil {
		return "", err
	}
	if !ok || current.Handle != link.ContactHandle || current.Generation != link.ContactValueGeneration {
		return c.SignedContactStatusUnknown, nil
	}
	if v.Revoked {
		return c.SignedContactStatusRevoked, nil
	}
	if !a.now.Before(v.ProofExpiresAt) {
		return c.SignedContactStatusExpired, nil
	}
	return c.SignedContactStatusUnknown, nil
}

func (a *Attempt) prepareRedactReplacedContactStatus(ctx context.Context, p *Plan, b c.Binding, channel c.Channel, prior slot) error {
	id := a.service.signedContactStatusKey(b.Scope, b.Custody, channel, prior.Handle, prior.Generation)
	v, ok, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return err
	}
	if ok && v.signedContactStatus != redactedSignedContactStatus {
		p.save(signedContactStatusCollection, id, redactedSignedContactStatus, a.now)
	}
	return nil
}

func (a *Attempt) prepareRevokeContactStatus(ctx context.Context, p *Plan, proof c.Proof) error {
	if proof.Subject != "" || proof.ContactHandle == "" {
		return nil
	}
	id := a.service.signedContactStatusKey(proof.Scope, proof.Custody, proof.Channel, proof.ContactHandle, proof.ContactValueGeneration)
	v, ok, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return err
	}
	if ok && a.now.Before(v.retainUntil) && v.ProofDigest == a.service.signedContactProofDigest(proof.ID, proof.Generation) {
		v.Revoked = true
		p.save(signedContactStatusCollection, id, v.signedContactStatus, v.retainUntil)
	}
	return nil
}

func (a *Attempt) prepareTrimSignedContactStatus(ctx context.Context, operator any, r c.SignedContactStatusTrim) (*Plan, error) {
	if r.Scope == "" || !identifier.MatchString(r.Custody) || !validSignedContactProofLink(r.Link) || r.Retire != r.EffectiveContactUntil.IsZero() {
		return nil, c.ErrInvalid
	}
	if err := a.reserve(); err != nil {
		return nil, err
	}
	if err := a.authorizeSignedContactTrim(ctx, operator, r.Scope, r.Retire); err != nil {
		return nil, err
	}
	id := a.service.signedContactStatusKey(r.Scope, r.Custody, r.Link.Channel, r.Link.ContactHandle, r.Link.ContactValueGeneration)
	v, ok, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	p := a.plan()
	if !ok || v.signedContactStatus == redactedSignedContactStatus {
		return p, nil
	}
	if v.ProofDigest != a.service.signedContactProofDigest(r.Link.ProofID, r.Link.ProofGeneration) {
		return nil, c.ErrConflict
	}
	a.trimSignedContactStatus(p, id, v, r.EffectiveContactUntil)
	return p, nil
}

func (a *Attempt) authorizeSignedContactTrim(ctx context.Context, operator any, scope string, retire bool) error {
	if err := a.service.ports.Operator.Authorize(ctx, a.tx, operator); err != nil {
		return err
	}
	if _, err := a.contactFloor(ctx, true); err != nil {
		return err
	}
	var retired retirement
	closed, err := a.load(ctx, "scopeRetirements", a.service.digest("scope-retirement", scope), &retired)
	if err != nil {
		return err
	}
	if retire != closed || closed && (retired.Scope != scope || retired.Generation < 1) {
		return c.ErrDenied
	}
	return nil
}

// The caller checks the marker exists and is not already redacted.
func (a *Attempt) trimSignedContactStatus(p *Plan, id string, v signedContactStatusEnvelope, effective time.Time) {
	cutoff := earlierDeadline(v.retainUntil, effective)
	if !a.now.Before(cutoff) {
		p.save(signedContactStatusCollection, id, redactedSignedContactStatus, a.now)
	} else if cutoff.Before(v.retainUntil) {
		p.save(signedContactStatusCollection, id, v.signedContactStatus, cutoff)
	}
}
