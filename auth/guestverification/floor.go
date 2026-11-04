// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
)

// DALFloorReader reads an operator-installed deployment floor from the SAME
// transaction as each action. No absent record/default flag grants execution.
type DALFloorReader struct{}
type realmLineage struct {
	Version                                   int
	Issuer, AliasFingerprint, CodeFingerprint string
}

func (s *Service) lineage() realmLineage {
	alias := sha256.Sum256(s.config.AliasKey)
	code := sha256.Sum256(s.config.CodeKey)
	return realmLineage{1, s.config.Issuer, hex.EncodeToString(alias[:]), hex.EncodeToString(code[:])}
}
func (a *Attempt) checkLineage(ctx context.Context) error {
	var v realmLineage
	ok, err := a.load(ctx, "maintenance", "lineage", &v)
	if err != nil {
		return err
	}
	if !ok || v != a.service.lineage() {
		return c.ErrUnavailable
	}
	return nil
}

func floorKey(realm string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), "guestVerificationRealms", realm), "maintenance", "floor")
}
func (DALFloorReader) Current(ctx context.Context, tx dal.ReadSession, realm string) (c.Floor, error) {
	if !identifier.MatchString(realm) {
		return c.Floor{}, c.ErrInvalid
	}
	v := &c.Floor{}
	r := record.NewRecordWithData(floorKey(realm), v)
	if err := tx.Get(ctx, r); err != nil {
		return c.Floor{}, c.ErrUnavailable
	}
	if r.Error() != nil || v.Version != 1 || v.Generation < 1 || !identifier.MatchString(v.ActiveKey) {
		return c.Floor{}, c.ErrUnavailable
	}
	return *v, nil
}

// InstallFloor is a server-only operator CAS, not self-certification of deployed
// Firebase rules. The operator owns external privacy/cohort/driver qualification.
// First install requires expected=0; restrictive drain also advances generation.
func (s *Service) InstallFloor(ctx context.Context, operator any, expected int64, next c.Floor) error {
	if next.Version != 1 || expected < 0 || expected == int64(^uint64(0)>>1) || next.Generation != expected+1 || s.keys[next.ActiveKey] == nil || next.PhoneQualified && s.ports.Phone == nil || next.EmailQualified && s.ports.Email == nil {
		return c.ErrInvalid
	}
	return s.Transact(ctx, func(ctx context.Context, a *Attempt) error {
		if err := s.ports.Operator.Authorize(ctx, a.tx, operator); err != nil {
			return err
		}
		var lineage realmLineage
		exists, e := a.load(ctx, "maintenance", "lineage", &lineage)
		if e != nil {
			return e
		}
		if exists && lineage != s.lineage() || !exists && expected != 0 {
			return c.ErrUnavailable
		}
		v := &c.Floor{}
		r := record.NewRecordWithData(floorKey(s.config.Realm), v)
		err := a.tx.Get(ctx, r)
		if err != nil && !record.IsNotFound(err) {
			return err
		}
		if err == nil && r.Error() != nil {
			return r.Error()
		}
		if v.Generation != expected {
			return c.ErrConflict
		}
		if !exists {
			p := a.plan()
			p.save("maintenance", "lineage", s.lineage(), retainedUntil())
			if err = a.Apply(ctx, p); err != nil {
				return err
			}
		}
		return a.tx.Set(ctx, record.NewRecordWithData(floorKey(s.config.Realm), &next))
	})
}
