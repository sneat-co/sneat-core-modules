package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// BackfillOptions configures a BackfillMemberSpaceBriefs run. The zero value
// is a dry run from the first space.
type BackfillOptions struct {
	// Apply writes the updates. Without it the run makes every decision a
	// real run makes — which spaces carry modules or a parent, which members'
	// briefs are out of step — in read-only transactions and writes nothing,
	// so its report is the real run's plan.
	Apply bool
	// StartAfter resumes a run after the space with this document ID, e.g.
	// the LastSpaceID of a run that stopped on a page-read error. Empty starts
	// from the first space.
	StartAfter string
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
	// FailedSpaces maps the ID of each space whose sync failed to its error.
	// The run carries on past such a space; a later run retries it.
	FailedSpaces map[string]string
	// LastSpaceID is the document ID of the last space scanned: pass it as
	// StartAfter to resume a run that stopped on a page-read error.
	LastSpaceID string
}

const backfillPageSize = 300

var readSpacePage = spacePage

// spaceScan is the part of a space record the backfill scan needs. Decoding
// only these fields keeps an unrelated legacy field from failing the scan,
// and decoding them untyped keeps a legacy value of the wrong type from
// failing the whole page: such a space is reported in FailedSpaces instead.
// Each candidate is re-read in full inside its own transaction.
type spaceScan struct {
	Modules       any `json:"modules,omitempty" firestore:"modules,omitempty" dalgo:"modules,omitempty"`
	ParentSpaceID any `json:"parentSpaceID,omitempty" firestore:"parentSpaceID,omitempty" dalgo:"parentSpaceID,omitempty"`
	UserIDs       any `json:"userIDs,omitempty" firestore:"userIDs,omitempty" dalgo:"userIDs,omitempty"`
}

// scannedStrings reads a scanned list of strings; ok is false for a value of
// any other type.
func scannedStrings(v any) (values []string, ok bool) {
	switch v := v.(type) {
	case nil:
		return nil, true
	case []string:
		return v, true
	case []any:
		values = make([]string, 0, len(v))
		for _, item := range v {
			s, isString := item.(string)
			if !isString {
				return nil, false
			}
			values = append(values, s)
		}
		return values, true
	default:
		return nil, false
	}
}

// scannedString reads a scanned string; ok is false for a value of any other
// type.
func scannedString(v any) (value string, ok bool) {
	switch v := v.(type) {
	case nil:
		return "", true
	case string:
		return v, true
	default:
		return "", false
	}
}

// BackfillMemberSpaceBriefs is the one-off backfill approved with the brief
// layout (see space_member_briefs.go): for every space that has module markers
// or a parent space, it copies them onto each member's brief of the space.
//
// Spaces registered before this change carry their markers only on the space
// record, so their members' apps cannot show which product a space belongs to.
// Spaces are scanned a page at a time. Each space is synced in transactions of
// at most maxInlineBriefSyncMembers members (the space is re-read in each),
// and a brief already in step is never written, so the run is safe to repeat.
// A failure to sync one space is recorded in FailedSpaces and the run goes
// on; a failure to read a page of spaces ends the run with the result so far.
func BackfillMemberSpaceBriefs(ctx context.Context, db dal.DB, options BackfillOptions) (result BackfillResult, err error) {
	after := options.StartAfter
	result.LastSpaceID = after
	// Page ends already used as a cursor, the current one included. Firestore
	// orders document IDs by its own rules (Datastore-style __id<n>__ IDs sort
	// first, numerically), not by Go string order, so the guard against a
	// cursor that does not advance is "never the same page end twice".
	pageEnds := map[string]bool{after: true}
	for {
		// A cancelled or expired context ends the run. Mid-page it surfaces
		// from the next space's transaction (see backfillCandidate), so
		// LastSpaceID stays at the last space fully handled either way.
		if err := ctx.Err(); err != nil {
			return result, err
		}
		page, err := readSpacePage(ctx, db, after, backfillPageSize)
		if err != nil {
			return result, fmt.Errorf("failed to list spaces after %q: %w", after, err)
		}
		for _, rec := range page {
			// Checked per space too: spaces that open no transaction would
			// otherwise advance LastSpaceID after the run was cancelled.
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if err := backfillRecord(ctx, db, rec, options.Apply, &result); err != nil {
				return result, err
			}
		}
		if len(page) < backfillPageSize {
			return result, nil
		}
		last, _ := page[len(page)-1].Key().ID.(string)
		if last == "" {
			return result, fmt.Errorf("space page after %q ended with a record that has no string ID", after)
		}
		if pageEnds[last] {
			// The same page end again would read the same pages forever.
			return result, fmt.Errorf("space page after %q did not advance (last %q)", after, last)
		}
		pageEnds[last] = true
		after = last
	}
}

// backfillRecord syncs the members' briefs of one scanned space and adds the
// outcome to result. A space's own failure is recorded in FailedSpaces; only
// a cancelled or expired context is returned, and then LastSpaceID is not
// advanced past this space.
func backfillRecord(ctx context.Context, db dal.DB, rec dalrecord.Record, apply bool, result *BackfillResult) error {
	result.Scanned++
	spaceID, _ := rec.Key().ID.(string)
	if err := backfillCandidate(ctx, db, spaceID, rec, apply, result); err != nil {
		return err
	}
	if spaceID != "" {
		result.LastSpaceID = spaceID
	}
	return nil
}

func backfillCandidate(ctx context.Context, db dal.DB, spaceID string, rec dalrecord.Record, apply bool, result *BackfillResult) error {
	data, ok := rec.Data().(*spaceScan)
	if !ok || data == nil {
		return nil
	}
	modules, modulesOK := scannedStrings(data.Modules)
	parentSpaceID, parentOK := scannedString(data.ParentSpaceID)
	userIDs, userIDsOK := scannedStrings(data.UserIDs)
	if !modulesOK || !parentOK || !userIDsOK {
		result.Candidates++
		result.failed(spaceID, "modules, parentSpaceID or userIDs has an unexpected type")
		return nil
	}
	if len(modules) == 0 && parentSpaceID == "" {
		return nil
	}
	result.Candidates++
	if coretypes.ValidateSpaceID(coretypes.SpaceID(spaceID)) != nil {
		result.InvalidSpaceIDs = append(result.InvalidSpaceIDs, spaceID)
		return nil
	}
	if !slices.ContainsFunc(userIDs, validSpaceAccessUserID) {
		return nil // no valid member has a brief to sync
	}
	briefs, vanished, err := backfillSpace(ctx, db, coretypes.SpaceID(spaceID), apply)
	if briefs > 0 {
		// Counted even if a later chunk failed: those writes committed.
		result.UpdatedSpaceIDs = append(result.UpdatedSpaceIDs, spaceID)
		result.UpdatedBriefs += briefs
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		result.failed(spaceID, err.Error())
		return nil
	}
	if vanished {
		result.Vanished++
	}
	return nil
}

func (result *BackfillResult) failed(spaceID, reason string) {
	if result.FailedSpaces == nil {
		result.FailedSpaces = make(map[string]string)
	}
	result.FailedSpaces[spaceID] = reason
}

// backfillSpace syncs one space's member briefs, a chunk of members per
// transaction. Each chunk takes members not yet synced from the space's
// current member list, so a member leaving between chunks cannot make another
// one be skipped. It reports vanished when the space no longer exists.
func backfillSpace(ctx context.Context, db dal.DB, spaceID coretypes.SpaceID, apply bool) (briefs int, vanished bool, err error) {
	synced := make(map[string]bool)
	for {
		if err = ctx.Err(); err != nil {
			return briefs, false, err
		}
		var plan spaceChunkPlan
		if apply {
			err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var planErr error
				if plan, planErr = planSpaceChunk(ctx, tx, spaceID, synced); planErr != nil {
					return planErr
				}
				return applyBriefUpdates(ctx, tx, plan.updates)
			})
		} else {
			err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
				var planErr error
				plan, planErr = planSpaceChunk(ctx, tx, spaceID, synced)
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
		for _, id := range plan.chunk {
			synced[id] = true
		}
		if plan.remaining == 0 {
			return briefs, false, nil
		}
	}
}

type spaceChunkPlan struct {
	updates []dalrecord.Updates
	// chunk is the members whose briefs this transaction syncs.
	chunk []string
	// remaining counts the members left for later transactions.
	remaining int
	vanished  bool
}

// planSpaceChunk re-reads the space and plans the brief writes for up to
// maxInlineBriefSyncMembers of its members not in synced.
func planSpaceChunk(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, synced map[string]bool) (plan spaceChunkPlan, err error) {
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err = tx.Get(ctx, space.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			plan.vanished = true
			return plan, nil
		}
		return plan, fmt.Errorf("failed to re-read the space: %w", err)
	}
	var pending []string
	for _, id := range spaceMemberIDs(ctx, spaceID, space.Data.UserIDs) {
		if !synced[id] {
			pending = append(pending, id)
		}
	}
	plan.chunk = pending[:min(maxInlineBriefSyncMembers, len(pending))]
	plan.remaining = len(pending) - len(plan.chunk)
	if len(plan.chunk) == 0 {
		return plan, nil
	}
	users, err := loadUsers(ctx, tx, plan.chunk)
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
// space with ID after ("" for the first page). Each record's data is a
// *spaceScan.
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
			new(spaceScan),
		).SetError(nil)
	})
	return dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
}
