package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// BackfillOptions configures a BackfillMemberSpaceBriefs run.
type BackfillOptions struct {
	// DryRun makes every decision a real run makes — which spaces carry
	// modules or a parent, which members' briefs are out of step — and skips
	// only the writes, so its report is the real run's plan.
	DryRun bool
}

// BackfillResult reports a BackfillMemberSpaceBriefs run.
type BackfillResult struct {
	// Scanned is the number of space records read.
	Scanned int
	// Candidates is the number of spaces that carry modules or a parent.
	Candidates int
	// UpdatedSpaceIDs lists the spaces whose members' briefs were (or, in a
	// dry run, would be) brought in step.
	UpdatedSpaceIDs []string
	// UpdatedBriefs is the number of member briefs written (or that would be).
	UpdatedBriefs int
}

var readAllSpaceRecords = allSpaceRecords

// BackfillMemberSpaceBriefs is the one-off backfill approved with the brief
// layout (see space_member_briefs.go): for every space that has module markers
// or a parent space, it copies them onto each member's brief of the space.
//
// Spaces registered before this change carry their markers only on the space
// record, so their members' apps cannot show which product a space belongs to.
// Each space is synced in its own transaction (the space is re-read inside it),
// and a brief already in step is never written, so the run is safe to repeat.
func BackfillMemberSpaceBriefs(ctx context.Context, db dal.DB, options BackfillOptions) (result BackfillResult, err error) {
	spaceRecords, err := readAllSpaceRecords(ctx, db)
	if err != nil {
		return result, fmt.Errorf("failed to list spaces: %w", err)
	}
	result.Scanned = len(spaceRecords)
	now := time.Now()
	for _, rec := range spaceRecords {
		data, ok := rec.Data().(*dbo4spaceus.SpaceDbo)
		if !ok || data == nil || (len(data.Modules) == 0 && data.ParentSpaceID == "") {
			continue
		}
		spaceID, _ := rec.Key().ID.(string)
		if spaceID == "" {
			continue
		}
		result.Candidates++
		var briefs int
		if txErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			space := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(spaceID))
			if err := tx.Get(ctx, space.Record); err != nil {
				return fmt.Errorf("failed to re-read the space: %w", err)
			}
			recordUpdates, err := syncMemberBriefs(ctx, tx, space.ID, space.Data, now)
			if err != nil {
				return err
			}
			briefs = len(recordUpdates)
			if options.DryRun {
				return nil
			}
			return applyBriefUpdates(ctx, tx, recordUpdates)
		}); txErr != nil {
			return result, fmt.Errorf("failed to sync member briefs of space %s: %w", spaceID, txErr)
		}
		if briefs > 0 {
			result.UpdatedSpaceIDs = append(result.UpdatedSpaceIDs, spaceID)
			result.UpdatedBriefs += briefs
		}
	}
	return result, nil
}

func applyBriefUpdates(ctx context.Context, tx dal.ReadwriteTransaction, recordUpdates []dalrecord.Updates) error {
	for _, ru := range recordUpdates {
		if err := tx.Update(ctx, ru.Record.Key(), ru.Updates); err != nil {
			return fmt.Errorf("failed to update user %v: %w", ru.Record.Key().ID, err)
		}
	}
	return nil
}

// allSpaceRecords reads every space record with its key.
func allSpaceRecords(ctx context.Context, db dal.DB) ([]dalrecord.Record, error) {
	q := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
		NewQuery().
		SelectIntoRecord(func() dalrecord.Record {
			// SetError(nil) marks the record ready for the query engine.
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, nil),
				new(dbo4spaceus.SpaceDbo),
			).SetError(nil)
		})
	return dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
}
