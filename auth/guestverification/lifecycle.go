// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

type Revoke struct {
	Kind, Scope, ID    string
	ExpectedGeneration int64
}

// Revoke is an operator-only exact scoped generation CAS. Retired subjects and
// aliases remain nonreusable; revoking a proof never manufactures a new subject.
func (s *Service) Revoke(ctx context.Context, operator any, r Revoke) error {
	return s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		if err := s.ports.Operator.Authorize(ctx, a.tx, operator); err != nil {
			return err
		}
		if err := a.checkLineage(ctx); err != nil {
			return err
		}
		if r.Scope == "" || r.ExpectedGeneration < 1 {
			return c.ErrInvalid
		}
		p := a.plan()
		switch r.Kind {
		case "session":
			var v session
			ok, err := a.load(ctx, "sessions", r.ID, &v)
			if err != nil {
				return err
			}
			if !ok || v.Binding.Scope != r.Scope || v.Generation != r.ExpectedGeneration {
				return c.ErrConflict
			}
			if v.Generation == int64(^uint64(0)>>1) {
				return c.ErrConflict
			}
			v.Revoked = true
			v.Generation++
			until := v.Binding.Until.Add(72 * time.Hour)
			if v.Binding.Visitor == "" {
				v.Binding = signedSessionTombstone(v.Binding.Scope)
				until = retainedUntil()
			}
			p.save("sessions", r.ID, v, until)
			if v.Binding.Visitor != "" {
				p.save("custodyRetirements", s.digest("custody-retirement", v.Binding.Scope, v.Binding.Custody), retirement{Scope: v.Binding.Scope, Generation: v.Binding.CustodyGeneration}, retainedUntil())
			}
		case "proof":
			var v proof
			ok, err := a.load(ctx, "proofs", r.ID, &v)
			if err != nil {
				return err
			}
			if !ok || !s.exactProofIdentity(v.Value, r.ID) || v.Value.Scope != r.Scope || v.Value.Generation != r.ExpectedGeneration {
				return c.ErrConflict
			}
			if v.Value.Generation == int64(^uint64(0)>>1) {
				return c.ErrConflict
			}
			if err = a.prepareRevokeContactStatus(ctx, p, v.Value); err != nil {
				return err
			}
			v.Revoked = true
			v.Value.Generation++
			p.save("proofs", r.ID, v, v.Value.ExpiresAt.Add(72*time.Hour))
		case "subject":
			var v subject
			ok, err := a.load(ctx, "subjects", r.ID, &v)
			if err != nil {
				return err
			}
			if !ok || v.Scope != r.Scope || v.Generation != r.ExpectedGeneration {
				return c.ErrConflict
			}
			if v.Generation == int64(^uint64(0)>>1) {
				return c.ErrConflict
			}
			v.Revoked = true
			v.Generation++
			p.save("subjects", r.ID, v, retainedUntil())
		case "scope":
			id := s.digest("scope-retirement", r.Scope)
			var v retirement
			ok, err := a.load(ctx, "scopeRetirements", id, &v)
			if err != nil {
				return err
			}
			if ok || r.ExpectedGeneration != 1 {
				return c.ErrConflict
			}
			p.save("scopeRetirements", id, retirement{Scope: r.Scope, Generation: 1}, retainedUntil())
		default:
			return c.ErrInvalid
		}
		return a.Apply(ctx, p)
	})
}

type retirement struct {
	Scope      string
	Generation int64
}
type Sweep struct {
	Collection, Cursor  string
	Limit, BudgetMillis int
}
type SweepResult struct {
	Examined, Changed int
	Cursor            string
}
type sweepCursor struct {
	Realm, Collection, After string
	Generation               int64
	Until                    time.Time
}

func sweepCollection(name string) bool {
	switch name {
	case "challenges", "proofs", "sessions", "contactValues", "receipts", "limits", "contactSlots":
		return true
	}
	return false
}

// Sweep is explicitly operator driven, realm scoped and bounded. It creates no
// daemon, TTL policy or production deletion approval. Privacy revocation precedes
// physical expiration, and permanent subject/alias/scope markers are not erased.
func (s *Service) Sweep(ctx context.Context, operator any, r Sweep) (result SweepResult, err error) {
	if !sweepCollection(r.Collection) || r.Limit < 1 || r.Limit > 100 || r.BudgetMillis < 10 || r.BudgetMillis > 2000 {
		return result, c.ErrInvalid
	}
	var floor c.Floor
	err = s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		if e := s.ports.Operator.Authorize(ctx, a.tx, operator); e != nil {
			return e
		}
		if e := a.checkLineage(ctx); e != nil {
			return e
		}
		var e error
		floor, e = s.ports.Floor.Current(ctx, a.tx, s.config.Realm)
		if e != nil {
			return e
		}
		if floor.Version != 1 || !floor.Privacy || !floor.Readers || !floor.Cleanup || !floor.Lifecycle || !floor.CompatibleReplicas {
			return c.ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	after := ""
	aad := "guest-verification-sweep-1:" + s.config.Realm + ":" + r.Collection
	if r.Cursor != "" {
		if len(r.Cursor) > 2048 {
			return result, c.ErrInvalid
		}
		raw, e := hex.DecodeString(r.Cursor)
		if e != nil {
			return result, c.ErrInvalid
		}
		var encrypted sealed
		if json.Unmarshal(raw, &encrypted) != nil {
			return result, c.ErrInvalid
		}
		value, e := s.open(encrypted, aad)
		if e != nil {
			return result, c.ErrInvalid
		}
		var cursor sweepCursor
		if json.Unmarshal([]byte(value), &cursor) != nil || cursor.Realm != s.config.Realm || cursor.Collection != r.Collection || cursor.Generation != floor.Generation || !s.ports.Now().Before(cursor.Until) || !identifier.MatchString(cursor.After) {
			return result, c.ErrConflict
		}
		after = cursor.After
	}
	parent := s.key(r.Collection, "placeholder").Parent()
	q := dal.From(dal.NewCollectionRef(r.Collection, "", parent)).NewQuery().OrderBy(dal.Ascending(dal.Field("id"))).Limit(r.Limit + 1)
	if after != "" {
		q.Where(dal.NewComparison(dal.Field("id"), dal.GreaterThen, dal.NewConstant(after)))
	}
	query := q.SelectIntoRecord(func() record.Record {
		return record.NewRecordWithData(record.NewIncompleteKey(r.Collection, reflect.String, parent), &envelope{})
	})
	records, e := dal.ExecuteQueryAndReadAllToRecords(ctx, query, s.db)
	if e != nil {
		return result, e
	}
	deadline := time.Now().Add(time.Duration(r.BudgetMillis) * time.Millisecond)
	for i, rec := range records {
		if i == r.Limit || time.Now().After(deadline) {
			break
		}
		id, ok := rec.Key().ID.(string)
		if !ok || !identifier.MatchString(id) {
			return result, c.ErrUnavailable
		}
		changed := false
		err = s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
			if e := s.ports.Operator.Authorize(ctx, a.tx, operator); e != nil {
				return e
			}
			f, e := s.ports.Floor.Current(ctx, a.tx, s.config.Realm)
			if e != nil {
				return e
			}
			if f.Generation != floor.Generation || !f.Cleanup || !f.Privacy || !f.Lifecycle {
				return c.ErrConflict
			}
			changed = false
			return a.sweepOne(ctx, r.Collection, id, &changed)
		})
		if err != nil {
			return result, err
		}
		result.Examined++
		if changed {
			result.Changed++
		}
		after = id
	}
	if result.Examined < len(records) && after != "" {
		value, _ := json.Marshal(sweepCursor{s.config.Realm, r.Collection, after, floor.Generation, s.ports.Now().Add(10 * time.Minute)})
		encrypted, e := s.seal(string(value), aad)
		if e != nil {
			return result, e
		}
		raw, _ := json.Marshal(encrypted)
		result.Cursor = hex.EncodeToString(raw)
	}
	return result, nil
}
func (a *Attempt) sweepOne(ctx context.Context, collection, id string, changed *bool) error {
	p := a.plan()
	var until time.Time
	var dirty bool
	switch collection {
	case "challenges":
		var v challenge
		ok, err := a.load(ctx, collection, id, &v)
		if err != nil || !ok {
			return err
		}
		until = v.Binding.Until.Add(72 * time.Hour)
		if !a.now.Before(v.ExpiresAt) && (v.CodeHash != "" || v.Secret.Data != "") {
			v.Terminal = true
			v.CodeHash = ""
			v.Secret = sealed{}
			p.save(collection, id, v, until)
			dirty = true
		}
	case "proofs":
		var v proof
		ok, err := a.load(ctx, collection, id, &v)
		if err != nil || !ok {
			return err
		}
		until = v.Value.ExpiresAt.Add(72 * time.Hour)
		if !a.now.Before(v.Value.ExpiresAt) && !v.Revoked {
			v.Revoked = true
			p.save(collection, id, v, until)
			dirty = true
		}
	case "sessions":
		var v session
		ok, err := a.load(ctx, collection, id, &v)
		if err != nil || !ok {
			return err
		}
		until = v.Binding.Until.Add(72 * time.Hour)
		if v.Binding.Visitor == "" && v.Revoked && !v.legacySignedBearerExpiry(a.now) {
			until = retainedUntil()
			tombstone := signedSessionTombstone(v.Binding.Scope)
			if v.Binding != tombstone {
				v.Binding = tombstone
				p.save(collection, id, v, until)
				dirty = true
			}
		} else if !a.now.Before(v.Binding.Until) && !v.Revoked {
			// Preserve the separate legacy expiry phase for signed ceremonies.
			// Only the own-contact view can accept this generation-one marker.
			v.Revoked = true
			p.save(collection, id, v, until)
			if v.Binding.Visitor != "" {
				p.save("custodyRetirements", a.service.digest("custody-retirement", v.Binding.Scope, v.Binding.Custody), retirement{Scope: v.Binding.Scope, Generation: v.Binding.CustodyGeneration}, retainedUntil())
			}
			dirty = true
		}
	case "contactValues":
		var v contact
		ok, storedUntil, err := a.loadWithExpiry(ctx, collection, id, &v)
		if err != nil || !ok {
			return err
		}
		effective := earlierDeadline(v.Value.ExpiresAt, storedUntil)
		until = v.Value.ExpiresAt.Add(72 * time.Hour)
		if !a.now.Before(effective) && (v.Secret != (sealed{}) || !v.Revoked) {
			v.Revoked = true
			v.Secret = sealed{}
			storeExpiry := until
			if effective.Before(v.Value.ExpiresAt) {
				// Only authorized shortening writes an earlier envelope
				// while raw ciphertext survives. Respect that cutoff even
				// if the slot later becomes unreadable.
				storeExpiry = effective
			}
			p.save(collection, id, v, storeExpiry)
			dirty = true
		} else if earlyDelete := effective.Add(72 * time.Hour); effective.Before(v.Value.ExpiresAt) && !a.now.Before(earlyDelete) {
			// Legacy replacements may have an earlier envelope after
			// redaction. Preserve their old metadata cleanup horizon.
			signed, e := a.hasSignedContactSlot(ctx, v.Scope, v.Custody, v.Value.Channel, id, v.Value.Generation)
			if e != nil {
				return e
			}
			if signed && v.Value.Handle == id {
				until = earlyDelete
			}
		}
	default:
		d := &envelope{}
		rec := record.NewRecordWithData(a.service.key(collection, id), d)
		if err := a.tx.Get(ctx, rec); record.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if rec.Error() != nil {
			return rec.Error()
		}
		if d.Version != 1 || d.ID != id || d.ExpiresAt.IsZero() {
			return c.ErrUnavailable
		}
		until = d.ExpiresAt
	}
	// Redaction/revocation is a separate committed first phase, never combined
	// with deletion that could erase its denial marker on an uncertain commit.
	if dirty {
		*changed = true
		return a.Apply(ctx, p)
	}
	if !a.now.Before(until) {
		*changed = true
		return a.tx.Delete(ctx, a.service.key(collection, id))
	}
	return nil
}

// Keep only the opaque scoped key, scope, record generation and revocation.
// The sentinel deadline also prevents old sweep code from deleting the row.
func signedSessionTombstone(scope string) c.Binding {
	return c.Binding{Scope: scope, Until: retainedUntil()}
}
