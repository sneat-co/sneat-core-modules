// Copyright 2026 Sneat.app

// Package facade4aicloud persists AI cloud daily allowance counters into the
// ext/aicloud/allowances collection (see dbo4aicloud). It is the
// Firestore-backed aicloud.UsageStore the host wires into api4aicloud.
package facade4aicloud

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/aichat/ai"
)

// Store is a Firestore-backed aicloud.UsageStore: a daily counter per
// (product, userID), read and incremented transactionally on its document
// key so concurrent requests from the same user never lose an increment.
type Store struct{}

// NewStore builds a Store.
func NewStore() *Store { return &Store{} }

// Allowance implements aicloud.UsageStore.
func (Store) Allowance(ctx context.Context, userID, product string, limit int64, now time.Time) (ai.Allowance, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return ai.Allowance{}, err
	}
	day := dayKey(now)
	rec := newAllowanceRecord(product, userID, day)
	if err := db.Get(ctx, rec.Record); err != nil && !record.IsNotFound(err) {
		return ai.Allowance{}, err
	}
	dbo := rec.Record.Data().(*dbo4aicloud.AllowanceDbo)
	return toAllowance(dbo.TokensUsed, limit, now), nil
}

// Consume implements aicloud.UsageStore.
func (s Store) Consume(ctx context.Context, userID, product string, tokens int64, limit int64, now time.Time) (ai.Allowance, error) {
	day := dayKey(now)
	var used int64
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		rec := newAllowanceRecord(product, userID, day)
		if err := tx.Get(ctx, rec.Record); err != nil && !record.IsNotFound(err) {
			return err
		}
		dbo := rec.Record.Data().(*dbo4aicloud.AllowanceDbo)
		dbo.Product, dbo.UserID, dbo.Day = product, userID, day
		if tokens > 0 {
			dbo.TokensUsed += tokens
		}
		dbo.RequestsAll++
		dbo.UpdatedAt = now.UTC()
		used = dbo.TokensUsed
		if err := dbo.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, rec.Record)
	})
	if err != nil {
		return ai.Allowance{}, err
	}
	return toAllowance(used, limit, now), nil
}

var _ aicloud.ReservingUsageStore = Store{}

// Reserve implements aicloud.ReservingUsageStore: one transaction reads the
// counter and, only if tokens fit under limit, adds them. Two concurrent
// reservations cannot both pass a check made before either was written, because
// the backend serialises (and retries) transactions on the same document. That
// is what bounds a shared ceiling; the in-memory test database does not model it,
// so the check-and-add logic is tested against a transactional seam instead.
// A limit of 0 or less means no ceiling.
func (s Store) Reserve(ctx context.Context, userID, product string, tokens, limit int64, now time.Time) (ai.Allowance, bool, error) {
	day := dayKey(now)
	var used int64
	var reserved bool
	err := facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		used, reserved = 0, false // the worker may run again on contention
		rec := newAllowanceRecord(product, userID, day)
		if err := tx.Get(ctx, rec.Record); err != nil && !record.IsNotFound(err) {
			return err
		}
		dbo := rec.Record.Data().(*dbo4aicloud.AllowanceDbo)
		used = dbo.TokensUsed
		if limit > 0 && used+tokens > limit {
			return nil // refused: nothing is written
		}
		dbo.Product, dbo.UserID, dbo.Day = product, userID, day
		dbo.TokensUsed += max(tokens, 0)
		dbo.RequestsAll++
		dbo.UpdatedAt = now.UTC()
		used, reserved = dbo.TokensUsed, true
		if err := dbo.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, rec.Record)
	})
	if err != nil {
		return ai.Allowance{}, false, err
	}
	return toAllowance(used, limit, now), reserved, nil
}

// Settle implements aicloud.ReservingUsageStore: it adds delta (negative to
// refund) to today's counter in one transaction, never taking it below zero.
func (s Store) Settle(ctx context.Context, userID, product string, delta int64, now time.Time) error {
	day := dayKey(now)
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		rec := newAllowanceRecord(product, userID, day)
		if err := tx.Get(ctx, rec.Record); err != nil {
			if !record.IsNotFound(err) {
				return err
			}
			if delta <= 0 {
				return nil // nothing to refund
			}
		}
		dbo := rec.Record.Data().(*dbo4aicloud.AllowanceDbo)
		dbo.Product, dbo.UserID, dbo.Day = product, userID, day
		dbo.TokensUsed = max(dbo.TokensUsed+delta, 0)
		dbo.UpdatedAt = now.UTC()
		if err := dbo.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, rec.Record)
	})
}

func newAllowanceRecord(product, userID, day string) record.WithID[string] {
	id := dbo4aicloud.DocID(product, userID, day)
	key := dbo4aicloud.InfrastructureKey(dbo4aicloud.Collection, id)
	return record.NewWithID(id, key, &dbo4aicloud.AllowanceDbo{Product: product, UserID: userID, Day: day})
}

func dayKey(now time.Time) string { return now.UTC().Format("2006-01-02") }

func toAllowance(used, limit int64, now time.Time) ai.Allowance {
	y, m, d := now.UTC().Date()
	resets := time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
	return ai.Allowance{Unit: "tokens", Used: used, Limit: limit, ResetsAt: resets}
}
