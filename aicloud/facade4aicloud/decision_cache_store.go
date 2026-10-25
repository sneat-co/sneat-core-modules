// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
)

// DecisionCacheStore is the Firestore-backed aicloud.DecisionCacheStore: one
// document per cache key in the private ext/aicloud/aiCloudDecisionCache collection.
type DecisionCacheStore struct{}

var _ aicloud.DecisionCacheStore = DecisionCacheStore{}

// NewDecisionCacheStore builds a DecisionCacheStore.
func NewDecisionCacheStore() DecisionCacheStore { return DecisionCacheStore{} }

// Get implements aicloud.DecisionCacheStore.
func (DecisionCacheStore) Get(ctx context.Context, key string) (aicloud.DecisionCacheEntry, bool, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return aicloud.DecisionCacheEntry{}, false, err
	}
	rec := newDecisionCacheRecord(key, &dbo4aicloud.DecisionCacheDbo{})
	if err := db.Get(ctx, rec.Record); err != nil {
		if record.IsNotFound(err) {
			return aicloud.DecisionCacheEntry{}, false, nil
		}
		return aicloud.DecisionCacheEntry{}, false, err
	}
	return toEntry(rec.Record.Data().(*dbo4aicloud.DecisionCacheDbo)), true, nil
}

// Put implements aicloud.DecisionCacheStore.
func (DecisionCacheStore) Put(ctx context.Context, key string, entry aicloud.DecisionCacheEntry) error {
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		dbo := toDbo(entry)
		rec := newDecisionCacheRecord(key, &dbo)
		if err := dbo.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, rec.Record)
	})
}

// Touch implements aicloud.DecisionCacheStore. A missing entry (expired and
// swept, or never stored) is not an error: there is nothing to refresh.
func (DecisionCacheStore) Touch(ctx context.Context, key string, now, expiresAt time.Time) error {
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		rec := newDecisionCacheRecord(key, &dbo4aicloud.DecisionCacheDbo{})
		if err := tx.Get(ctx, rec.Record); err != nil {
			if record.IsNotFound(err) {
				return nil
			}
			return err
		}
		dbo := rec.Record.Data().(*dbo4aicloud.DecisionCacheDbo)
		dbo.HitCount++
		dbo.LastHitAt, dbo.ExpiresAt = now.UTC(), expiresAt.UTC()
		if err := dbo.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, rec.Record)
	})
}

func newDecisionCacheRecord(key string, dbo *dbo4aicloud.DecisionCacheDbo) record.WithID[string] {
	return record.NewWithID(key, dbo4aicloud.InfrastructureKey(dbo4aicloud.DecisionCacheCollection, key), dbo)
}

func toEntry(d *dbo4aicloud.DecisionCacheDbo) aicloud.DecisionCacheEntry {
	return aicloud.DecisionCacheEntry{
		Product: d.Product, Engine: d.Engine, Model: d.Model, Decision: d.Decision,
		CreatedAt: d.CreatedAt, LastHitAt: d.LastHitAt, ExpiresAt: d.ExpiresAt, HitCount: d.HitCount,
	}
}

func toDbo(e aicloud.DecisionCacheEntry) dbo4aicloud.DecisionCacheDbo {
	return dbo4aicloud.DecisionCacheDbo{
		Product: e.Product, Engine: e.Engine, Model: e.Model, Decision: e.Decision,
		CreatedAt: e.CreatedAt.UTC(), LastHitAt: e.LastHitAt.UTC(), ExpiresAt: e.ExpiresAt.UTC(), HitCount: e.HitCount,
	}
}
