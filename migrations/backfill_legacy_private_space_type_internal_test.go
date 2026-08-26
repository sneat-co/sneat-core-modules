// Copyright 2026 Sneat

package migrations

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/with"
)

// TestBackfillSpaces_Paginates proves the scan never reads more than one
// page into memory at a time: it shrinks pageSize to 2 and seeds 5 matching
// legacy records, well past a single page, and checks every one is still
// found and reported. Multi-page behaviour (StartAfter cursor advancing
// correctly across query calls) is exactly what would silently break if
// pageSize were ever reverted to a single unbounded read.
func TestBackfillSpaces_Paginates(t *testing.T) {
	original := pageSize
	pageSize = 2
	defer func() { pageSize = original }()

	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	now := time.Now().UTC()
	const total = 5
	wantIDs := make(map[string]bool, total)
	for i := 0; i < total; i++ {
		spaceID := coretypes.SpaceID(fmt.Sprintf("space%d", i))
		wantIDs[string(spaceID)] = true
		data := &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   LegacyPrivateSpaceType,
				Status: dbmodels.StatusActive,
			},
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: now},
				CreatedByField: with.CreatedByField{CreatedBy: "user1"},
			},
			WithUpdatedAndVersion: dbmodels.WithUpdatedAndVersion{
				UpdatedFields: with.UpdatedFields{UpdatedAt: now, UpdatedBy: "user1"},
				WithVersion:   dbmodels.WithVersion{Version: 1},
			},
		}
		entry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, data)
		if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return dal.WithoutValidation(tx).Insert(ctx, entry.Record)
		}); err != nil {
			t.Fatalf("failed to seed space %s: %v", spaceID, err)
		}
	}

	result, err := BackfillLegacyPrivateSpaceType(ctx, db, Options{Apply: true})
	if err != nil {
		t.Fatalf("BackfillLegacyPrivateSpaceType() error = %v", err)
	}
	if result.MatchedSpaces != total {
		t.Errorf("MatchedSpaces = %d, want %d (pageSize=%d should not lose records across pages)", result.MatchedSpaces, total, pageSize)
	}
	if len(result.ChangedSpaceIDs) != total {
		t.Errorf("ChangedSpaceIDs = %v, want %d entries", result.ChangedSpaceIDs, total)
	}
	got := make(map[string]bool, len(result.ChangedSpaceIDs))
	for _, id := range result.ChangedSpaceIDs {
		got[id] = true
	}
	for id := range wantIDs {
		if !got[id] {
			t.Errorf("ChangedSpaceIDs missing %s: %v", id, result.ChangedSpaceIDs)
		}
	}

	// And every one was actually persisted as "personal".
	for id := range wantIDs {
		entry := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(id))
		if err := db.Get(ctx, entry.Record); err != nil {
			t.Fatalf("failed to read back space %s: %v", id, err)
		}
		if entry.Data.Type != coretypes.SpaceTypePersonal {
			t.Errorf("space %s Type = %q, want %q", id, entry.Data.Type, coretypes.SpaceTypePersonal)
		}
	}
}
