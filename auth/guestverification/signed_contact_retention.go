// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

func earlierDeadline(first, second time.Time) time.Time {
	if second.Before(first) {
		return second
	}
	return first
}

// These records have a fixed encoding from the owning producer. Require
// exact fields for destructive maintenance, including nested values and
// excluding duplicate or case-aliased keys accepted by the legacy decoder.
type signedRetentionSlot slot
type signedRetentionValue contact

func (v *signedRetentionSlot) UnmarshalJSON(raw []byte) error {
	return decodeSignedRetentionRecord(raw, (*slot)(v))
}

func (v *signedRetentionValue) UnmarshalJSON(raw []byte) error {
	return decodeSignedRetentionRecord(raw, (*contact)(v))
}

func decodeSignedRetentionRecord[T any](raw []byte, out *T) error {
	if err := json.Unmarshal(raw, out); err != nil {
		return err
	}
	canonical, _ := json.Marshal(out)
	if !bytes.Equal(raw, canonical) {
		return c.ErrUnavailable
	}
	return nil
}

// Signed writers retain slot generations for the lifetime of the namespace.
// Guest slots have finite session-based expiry. The opaque key and exact
// handle/generation join are both required before maintaining a signed value.
func (a *Attempt) hasSignedContactSlot(ctx context.Context, scope, custody string, channel c.Channel, handle string, generation int64) (bool, error) {
	var s signedRetentionSlot
	id := a.service.digest("contact-slot", scope, custody, channel)
	ok, until, err := a.loadWithExpiry(ctx, "contactSlots", id, &s)
	return ok && until.Equal(retainedUntil()) && s.Handle == handle && s.Generation == generation, err
}

func (a *Attempt) prepareTrimSignedContactValue(ctx context.Context, operator any, r c.SignedContactValueTrim) (*Plan, error) {
	if r.Scope == "" || !identifier.MatchString(r.Custody) || (r.Channel != c.Email && r.Channel != c.Phone) ||
		!identifier.MatchString(r.ContactHandle) || r.ContactValueGeneration < 1 || r.Retire != r.EffectiveContactUntil.IsZero() {
		return nil, c.ErrInvalid
	}
	if err := a.reserve(); err != nil {
		return nil, err
	}
	if err := a.authorizeSignedContactTrim(ctx, operator, r.Scope, r.Retire); err != nil {
		return nil, err
	}
	active, err := a.hasSignedContactSlot(ctx, r.Scope, r.Custody, r.Channel, r.ContactHandle, r.ContactValueGeneration)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, c.ErrDenied
	}
	var v signedRetentionValue
	found, storedUntil, err := a.loadWithExpiry(ctx, "contactValues", r.ContactHandle, &v)
	if err != nil {
		return nil, err
	}
	cutoff := r.EffectiveContactUntil
	if r.Retire {
		cutoff = a.now
	}
	p := a.plan()
	if found {
		if v.Scope != r.Scope || v.Custody != r.Custody || v.Value.Channel != r.Channel ||
			v.Value.Handle != r.ContactHandle || v.Value.Generation != r.ContactValueGeneration || v.Value.ExpiresAt.IsZero() {
			return nil, c.ErrDenied
		}
		cutoff = earlierDeadline(cutoff, earlierDeadline(v.Value.ExpiresAt, storedUntil))
		due := !a.now.Before(cutoff) && (!v.Revoked || v.Secret != (sealed{}))
		if due {
			v.Revoked = true
			v.Secret = sealed{}
		}
		if due || cutoff.Before(storedUntil) {
			p.save("contactValues", r.ContactHandle, v, cutoff)
		}
	} else {
		// The slot persists after physical deletion. Any surviving exact
		// marker is due too and must never get a new retention deadline.
		cutoff = a.now
	}
	id := a.service.signedContactStatusKey(r.Scope, r.Custody, r.Channel, r.ContactHandle, r.ContactValueGeneration)
	marker, exists, err := a.loadSignedContactStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	if exists && marker.signedContactStatus != redactedSignedContactStatus {
		a.trimSignedContactStatus(p, id, marker, cutoff)
	}
	return p, nil
}
