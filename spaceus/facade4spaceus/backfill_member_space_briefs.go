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

// BackfillOptions configures a BackfillMemberSpaceBriefs run. The zero value
// is a dry run.
type BackfillOptions struct {
	// Apply writes the updates. Without it the run makes every decision a
	// real run makes — which spaces carry modules or a parent, which members'
	// briefs are out of step — in read-only transactions and writes nothing,
	// so its report is the real run's plan.
	Apply bool
}

// BackfillResult reports a BackfillMemberSpaceBriefs run.
type BackfillResult struct {
	// Scanned is the number of space records read.
	Scanned int
	// Candidates is the number of spaces that carry modules or a parent.
	Candidates int
	// InvalidSpaceIDs lists candidate spaces skipped because their record ID
	// is not a valid space ID.
	InvalidSpaceIDs []string
	// Vanished is the number of candidates deleted before they were synced.
	Vanished int
	// UpdatedSpaceIDs lists the spaces whose members' briefs were (or, in a
	// dry run, would be) brought in step.
	UpdatedSpaceIDs []string
	// UpdatedBriefs is the number of member briefs written (or that would be).
	UpdatedBriefs int
}

const backfillPageSize = 300

var readSpacePage = spacePage

// BackfillMemberSpaceBriefs is the one-off backfill approved with the brief
// layout (see space_member_briefs.go): for every space that has module markers
// or a parent space, it copies them onto each member's brief of the space.
//
// Spaces registered before this change carry their markers only on the space
// record, so their members' apps cannot show which product a space belongs to.
// Spaces are scanned a page at a time. Each space is synced in transactions of
// at most maxInlineBriefSyncMembers members (the space is re-read in each),
// and a brief already in step is never written, so the run is safe to repeat.
func BackfillMemberSpaceBriefs(ctx context.Context, db dal.DB, options BackfillOptions) (result BackfillResult, err error) {
	after := ""
	for {
		page, err := readSpacePage(ctx, db, after, backfillPageSize)
		if err != nil {
			return result, fmt.Errorf("failed to list spaces after %q: %w", after, err)
		}
		for _, rec := range page {
			result.Scanned++
			data, ok := rec.Data().(*dbo4spaceus.SpaceDbo)
			if !ok || data == nil || (len(data.Modules) == 0 && data.ParentSpaceID == "") {
				continue
			}
			result.Candidates++
			spaceID, _ := rec.Key().ID.(string)
			if coretypes.ValidateSpaceID(coretypes.SpaceID(spaceID)) != nil {
				result.InvalidSpaceIDs = append(result.InvalidSpaceIDs, spaceID)
				continue
			}
			briefs, vanished, err := backfillSpace(ctx, db, coretypes.SpaceID(spaceID), options.Apply)
			if err != nil {
				return result, fmt.Errorf("failed to sync member briefs of space %s: %w", spaceID, err)
			}
			if vanished {
				result.Vanished++
			}
			if briefs > 0 {
				result.UpdatedSpaceIDs = append(result.UpdatedSpaceIDs, spaceID)
				result.UpdatedBriefs += briefs
			}
		}
		if len(page) < backfillPageSize {
			return result, nil
		}
		last, _ := page[len(page)-1].Key().ID.(string)
		if last == "" {
			return result, fmt.Errorf("space page after %q ended with a record that has no string ID", after)
		}
		if after != "" && last <= after {
			// Pages are in document-ID order; a cursor that does not advance
			// would read the same page forever.
			return result, fmt.Errorf("space page after %q did not advance (last %q)", after, last)
		}
		after = last
	}
}

// backfillSpace syncs one space's member briefs, a chunk of members per
// transaction. It reports vanished when the space no longer exists.
func backfillSpace(ctx context.Context, db dal.DB, spaceID coretypes.SpaceID, apply bool) (briefs int, vanished bool, err error) {
	for offset := 0; ; offset += maxInlineBriefSyncMembers {
		var plan spaceChunkPlan
		if apply {
			err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var planErr error
				if plan, planErr = planSpaceChunk(ctx, tx, spaceID, offset); planErr != nil {
					return planErr
				}
				return applyBriefUpdates(ctx, tx, plan.updates)
			})
		} else {
			err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
				var planErr error
				plan, planErr = planSpaceChunk(ctx, tx, spaceID, offset)
				return planErr
			})
		}
		if err != nil {
			return briefs, false, err
		}
		briefs += len(plan.updates)
		if plan.vanished {
			return briefs, true, nil
		}
		if offset+maxInlineBriefSyncMembers >= plan.members {
			return briefs, false, nil
		}
	}
}

type spaceChunkPlan struct {
	updates  []dalrecord.Updates
	members  int
	vanished bool
}

// planSpaceChunk re-reads the space and plans the brief writes for its
// members from offset, at most maxInlineBriefSyncMembers of them.
func planSpaceChunk(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, offset int) (plan spaceChunkPlan, err error) {
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err = tx.Get(ctx, space.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			plan.vanished = true
			return plan, nil
		}
		return plan, fmt.Errorf("failed to re-read the space: %w", err)
	}
	ids := spaceMemberIDs(space.Data)
	plan.members = len(ids)
	if offset >= len(ids) {
		return plan, nil
	}
	users, err := loadUsers(ctx, tx, ids[offset:min(offset+maxInlineBriefSyncMembers, len(ids))])
	if err != nil {
		return plan, err
	}
	// Timestamped per transaction, not once per run.
	plan.updates = memberBriefSyncUpdates(spaceID, space.Data, users, time.Now())
	return plan, nil
}

func applyBriefUpdates(ctx context.Context, tx dal.ReadwriteTransaction, recordUpdates []dalrecord.Updates) error {
	for _, ru := range recordUpdates {
		if err := tx.Update(ctx, ru.Record.Key(), ru.Updates); err != nil {
			return fmt.Errorf("failed to update user %v: %w", ru.Record.Key().ID, err)
		}
	}
	return nil
}

// spacePage reads up to limit space records, in document-ID order, after the
// space with ID after ("" for the first page).
func spacePage(ctx context.Context, db dal.DB, after string, limit int) ([]dalrecord.Record, error) {
	qb := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
		NewQuery().
		OrderBy(dal.Ascending(dal.DocumentID())).
		Limit(limit)
	if after != "" {
		// A raw document-ID cursor, not dal.NewDocumentIDCursor: that rejects
		// "%", which a legacy Firestore document ID may contain.
		qb = qb.StartAfter(dal.Cursor(after))
	}
	q := qb.SelectIntoRecord(func() dalrecord.Record {
		// SetError(nil) marks the record ready for the query engine.
		return dalrecord.NewRecordWithData(
			dalrecord.NewIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, nil),
			new(dbo4spaceus.SpaceDbo),
		).SetError(nil)
	})
	return dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
}
