// Copyright 2026 Sneat

// Package migrations holds one-off, idempotent data-repair jobs for
// sneat-core-modules.
//
// There is no established migrations/, repair/, or backfill/ package
// convention inside sneat-core-modules itself, but
// github.com/sneat-co/trackus's backend/migrations package (see
// RepairStandardTrackerMaterialisation) is close prior art for exactly this
// kind of job in a sibling Sneat backend: a dry-run-by-default, idempotent Go
// function operating directly on a dal.DB, with a thin cmd/ wrapper doing
// nothing but host wiring. This package follows that shape rather than
// inventing new invocation infrastructure (an HTTP admin route, a queue
// handler, a cron sweep) for a single repair job — see
// cmd/backfill-personal-space-type for the runnable wrapper.
//
// One deliberate difference from that precedent: trackus's library-level
// RepairOptions{} zero value is a LIVE run, and dry-run safety lives only in
// its cmd/ wrapper (DRY_RUN defaults true there). Here Options{} zero value
// is a DRY RUN at the library level too — every decision (which records
// match, which are safe to rewrite, which need a human) is made identically
// in both modes, and only the final write is skipped. That is a stricter
// reading of this task's explicit requirement ("applying changes must
// require an explicit opt-in flag"), so the safety net does not depend on
// every future caller of this package remembering to add one of its own.
package migrations

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// LegacyPrivateSpaceType is the space type value that
// facade4auth.createDefaultUserSpacesTx (sneat-core-modules/auth/facade4auth)
// wrote for every user's home space before sneat-go-core commit 5ac2750
// (2026-07-17, "delete SpaceTypePrivate — personal space is
// SpaceTypePersonal") renamed it to coretypes.SpaceTypePersonal and dropped
// "private" from coretypes.IsValidSpaceType.
//
// It is deliberately NOT reintroduced as a coretypes constant: it is dead
// everywhere in current code except as the exact byte string this migration
// hunts for in old records. Every record with this type value now fails its
// own dbo4spaceus.SpaceBrief.Validate() (coretypes.IsValidSpaceType rejects
// it outright), and coretypes.NewSpaceRef panics on it.
const LegacyPrivateSpaceType coretypes.SpaceType = "private"

// pageSize bounds how many documents this migration holds in memory at once.
// It pages through the `spaces` and `users` collections via
// DocumentID-ordered cursors (see backfillSpaces / backfillUserSpaceBriefs)
// rather than reading either collection with a single query, so a
// production-sized collection never has to fit in memory in one go.
//
// A var, not a const, so pagination_internal_test.go can shrink it to
// exercise multi-page behaviour without seeding hundreds of test records.
var pageSize = 200

// SkipReason explains why a legacy "private"-typed record was left untouched
// instead of being rewritten to "personal".
type SkipReason string

const (
	// SkipReasonNonEmptyTitle means the record has a non-empty title, unlike
	// the empty-title home space createDefaultUserSpacesTx always created.
	// It might still be a genuine home space, but this migration never
	// guesses — it is reported for a human to look at instead.
	SkipReasonNonEmptyTitle SkipReason = "non-empty title: not the shape of a default home space"

	// SkipReasonUnexpectedStatus means the record's status is empty or not
	// one of dbo4spaceus.IsKnownSpaceStatus's known values.
	SkipReasonUnexpectedStatus SkipReason = "empty or unknown status: not the shape of a default home space"

	// SkipReasonStillInvalidAfterRewrite means the record (or brief) would
	// still fail its own Validate() even after the type field is corrected —
	// some OTHER field is also broken. Never partially patched.
	SkipReasonStillInvalidAfterRewrite SkipReason = "record still fails Validate() after the type rewrite"
)

// Skipped identifies one legacy "private" record (or embedded brief) this
// migration found but declined to rewrite, and why.
type Skipped struct {
	// ID is "spaceID" for a spaces-collection record, or "userID/spaceID"
	// for an entry in a user's embedded spaces map.
	ID     string
	Reason SkipReason
}

// Options configures a BackfillLegacyPrivateSpaceType run.
type Options struct {
	// Apply must be explicitly set true to write anything. The zero value
	// (false) is a dry run: every decision is made exactly as a real run
	// would make it; only the final write is skipped. See the package doc
	// for why this defaults to dry-run at the library level, not just in a
	// cmd/ wrapper.
	Apply bool
}

// Result summarises what BackfillLegacyPrivateSpaceType did (or, in a dry
// run, would do).
type Result struct {
	// ScannedSpaces is every `spaces` document with type == "private" read
	// during the scan (the query itself filters on type, so this equals
	// MatchedSpaces; kept distinct in case that ever changes).
	ScannedSpaces int
	// MatchedSpaces is the number of `spaces` documents with type ==
	// "private".
	MatchedSpaces int
	// ChangedSpaceIDs holds the spaceID of every space document that was
	// rewritten — or, in a dry run, every one that WOULD be rewritten.
	ChangedSpaceIDs []string
	// SkippedSpaces holds every matched space this migration declined to
	// rewrite, and why. Left completely untouched.
	SkippedSpaces []Skipped

	// ScannedUsers is the total number of `users` documents read during the
	// scan (the users collection cannot be filtered server-side on a
	// dynamic map key, so every user document is read once).
	ScannedUsers int
	// MatchedUserSpaces is the number of entries across all users' embedded
	// `spaces` maps with type == "private".
	MatchedUserSpaces int
	// ChangedUserSpaceIDs holds "userID/spaceID" for every embedded brief
	// that was rewritten — or, in a dry run, every one that WOULD be
	// rewritten.
	ChangedUserSpaceIDs []string
	// SkippedUserSpaces holds every matched embedded brief this migration
	// declined to rewrite, and why. Left completely untouched.
	SkippedUserSpaces []Skipped
}

// BackfillLegacyPrivateSpaceType rewrites legacy home spaces from
// type "private" to type "personal" in both places that type is stored:
//
//  1. the space document itself, collection `spaces`
//     (dbo4spaceus.SpacesCollection) — the field is `dbo4spaceus.SpaceDbo.Type`
//     via the embedded SpaceBrief;
//  2. the user's own copy, collection `users`
//     (dbo4userus.Kind) — field `spaces.{spaceID}.type` in
//     `dbo4userus.UserDbo.Spaces[spaceID].Type`.
//
// Both locations were seeded identically by
// facade4auth.createDefaultUserSpacesTx for every user created before
// 2026-07-17: type "private", empty title, active status. Only records that
// still look like that exact shape are rewritten. A "private" record that
// looks unlike a default home space — non-empty title, or a missing/unknown
// status — is left completely untouched and reported in the corresponding
// Skipped slice for a human to decide, per this migration's brief: never
// guess at a record whose shape does not match the known bug.
//
// Idempotent and safe to re-run or interrupt: only records that currently
// have type == "private" are touched at all, so a record already fixed
// (by an earlier run, a partial run, or a concurrent run) is not
// re-examined. Every decision (match / rewrite / skip) is made identically
// in a dry run and a real run; only the persisted write is skipped in a dry
// run — see Options.
func BackfillLegacyPrivateSpaceType(ctx context.Context, db dal.DB, options Options) (result Result, err error) {
	if err = backfillSpaces(ctx, db, options, &result); err != nil {
		return result, fmt.Errorf("failed to backfill spaces collection: %w", err)
	}
	if err = backfillUserSpaceBriefs(ctx, db, options, &result); err != nil {
		return result, fmt.Errorf("failed to backfill users.spaces map: %w", err)
	}
	return result, nil
}

// classifyLegacyHomeSpace decides whether a "private"-typed brief looks like
// the default home space createDefaultUserSpacesTx used to create (empty
// title, a known/expected status) and is therefore safe to rewrite. A
// non-empty title or an empty/unrecognised status is NOT the shape of that
// bug, so this migration refuses to guess and reports it instead.
func classifyLegacyHomeSpace(title string, status dbmodels.Status) (reason SkipReason, safe bool) {
	if strings.TrimSpace(title) != "" {
		return SkipReasonNonEmptyTitle, false
	}
	if status == "" || !dbo4spaceus.IsKnownSpaceStatus(status) {
		return SkipReasonUnexpectedStatus, false
	}
	return "", true
}

// backfillSpaces pages through every `spaces` document with type ==
// "private", ordered by document ID so pagination via StartAfter is stable
// even as matching records are rewritten (and so drop out of the WHERE
// clause) between pages.
func backfillSpaces(ctx context.Context, db dal.DB, options Options, result *Result) error {
	var cursor dal.Cursor
	for {
		builder := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
			NewQuery().
			WhereField("type", dal.Equal, string(LegacyPrivateSpaceType)).
			OrderBy(dal.Ascending(dal.DocumentID())).
			Limit(pageSize)
		if cursor != "" {
			builder = builder.StartAfter(cursor)
		}
		query := builder.SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(
				record.NewIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, nil),
				new(dbo4spaceus.SpaceDbo),
			).SetError(nil)
		})
		records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db, dal.WithLimit(pageSize))
		if err != nil {
			return fmt.Errorf("failed to query a page of the spaces collection: %w", err)
		}

		for _, rec := range records {
			spaceID, _ := rec.Key().ID.(string)
			if spaceID == "" {
				continue
			}
			docCursor, cErr := dal.NewDocumentIDCursor(spaceID)
			if cErr != nil {
				return fmt.Errorf("space %s has an invalid document-ID cursor: %w", spaceID, cErr)
			}
			cursor = docCursor

			data, ok := rec.Data().(*dbo4spaceus.SpaceDbo)
			if !ok || data == nil || data.Type != LegacyPrivateSpaceType {
				continue // query is filtered by type; be defensive, not fatal, if that ever drifts.
			}
			result.ScannedSpaces++
			result.MatchedSpaces++

			if reason, safe := classifyLegacyHomeSpace(data.Title, data.Status); !safe {
				result.SkippedSpaces = append(result.SkippedSpaces, Skipped{ID: spaceID, Reason: reason})
				continue
			}

			// Simulate the rewrite on a copy to decide, identically in a dry
			// run and a real run, whether it would still satisfy Validate().
			rewritten := *data
			rewritten.Type = coretypes.SpaceTypePersonal
			if err := rewritten.Validate(); err != nil {
				result.SkippedSpaces = append(result.SkippedSpaces, Skipped{ID: spaceID, Reason: SkipReasonStillInvalidAfterRewrite})
				continue
			}

			result.ChangedSpaceIDs = append(result.ChangedSpaceIDs, spaceID)
			if !options.Apply {
				continue
			}
			if err := rewriteSpaceType(ctx, db, coretypes.SpaceID(spaceID)); err != nil {
				return fmt.Errorf("failed to rewrite space %s: %w", spaceID, err)
			}
		}

		if len(records) < pageSize {
			return nil
		}
	}
}

// rewriteSpaceType re-reads the space document inside its own
// read-write transaction and, only if it is still exactly the shape
// backfillSpaces already decided was safe, sets its type to "personal".
// Re-checking inside the transaction (rather than writing the copy read
// during the scan) protects against a concurrent write landing between the
// scan and this write: if the record no longer matches, this is a silent
// no-op and the next run's scan will report it accurately.
func rewriteSpaceType(ctx context.Context, db dal.DB, spaceID coretypes.SpaceID) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := dbo4spaceus.NewSpaceEntry(spaceID)
		if err := tx.Get(ctx, entry.Record); err != nil {
			if record.IsNotFound(err) {
				return nil // deleted since the scan.
			}
			return err
		}
		if entry.Data.Type != LegacyPrivateSpaceType {
			return nil // already fixed since the scan (e.g. a concurrent run).
		}
		if _, safe := classifyLegacyHomeSpace(entry.Data.Title, entry.Data.Status); !safe {
			return nil // shape changed since the scan; next run will report it.
		}
		entry.Data.Type = coretypes.SpaceTypePersonal
		if err := entry.Data.Validate(); err != nil {
			return nil // changed elsewhere since the scan in a way that now fails; next run will report it.
		}
		return tx.Set(ctx, entry.Record)
	})
}

// backfillUserSpaceBriefs pages through every `users` document — the
// collection cannot be filtered server-side on a dynamic map key, so every
// user document is read once — looking for entries in the embedded `spaces`
// map with type == "private".
func backfillUserSpaceBriefs(ctx context.Context, db dal.DB, options Options, result *Result) error {
	var cursor dal.Cursor
	for {
		builder := dal.From(dal.NewRootCollectionRef(dbo4userus.Kind, "")).
			NewQuery().
			OrderBy(dal.Ascending(dal.DocumentID())).
			Limit(pageSize)
		if cursor != "" {
			builder = builder.StartAfter(cursor)
		}
		query := builder.SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(
				record.NewIncompleteKey(dbo4userus.Kind, reflect.String, nil),
				new(dbo4userus.UserDbo),
			).SetError(nil)
		})
		records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db, dal.WithLimit(pageSize))
		if err != nil {
			return fmt.Errorf("failed to query a page of the users collection: %w", err)
		}

		for _, rec := range records {
			userID, _ := rec.Key().ID.(string)
			if userID == "" {
				continue
			}
			docCursor, cErr := dal.NewDocumentIDCursor(userID)
			if cErr != nil {
				return fmt.Errorf("user %s has an invalid document-ID cursor: %w", userID, cErr)
			}
			cursor = docCursor
			result.ScannedUsers++

			data, ok := rec.Data().(*dbo4userus.UserDbo)
			if !ok || data == nil {
				continue
			}

			var toRewrite []string
			for spaceID, brief := range data.Spaces {
				if brief == nil || brief.Type != LegacyPrivateSpaceType {
					continue
				}
				result.MatchedUserSpaces++
				id := userID + "/" + spaceID

				if reason, safe := classifyLegacyHomeSpace(brief.Title, brief.Status); !safe {
					result.SkippedUserSpaces = append(result.SkippedUserSpaces, Skipped{ID: id, Reason: reason})
					continue
				}

				rewritten := *brief
				rewritten.Type = coretypes.SpaceTypePersonal
				if err := rewritten.Validate(); err != nil {
					result.SkippedUserSpaces = append(result.SkippedUserSpaces, Skipped{ID: id, Reason: SkipReasonStillInvalidAfterRewrite})
					continue
				}

				result.ChangedUserSpaceIDs = append(result.ChangedUserSpaceIDs, id)
				toRewrite = append(toRewrite, spaceID)
			}

			if !options.Apply || len(toRewrite) == 0 {
				continue
			}
			if err := rewriteUserSpaceBriefs(ctx, db, userID, toRewrite); err != nil {
				return fmt.Errorf("failed to rewrite user %s: %w", userID, err)
			}
		}

		if len(records) < pageSize {
			return nil
		}
	}
}

// rewriteUserSpaceBriefs re-reads the user document inside its own
// read-write transaction and rewrites only the spaceIDs already confirmed
// safe by backfillUserSpaceBriefs, re-checking each one against the
// freshly-read data first — see rewriteSpaceType for why.
func rewriteUserSpaceBriefs(ctx context.Context, db dal.DB, userID string, spaceIDs []string) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := dbo4userus.NewUserEntry(userID)
		if err := tx.Get(ctx, entry.Record); err != nil {
			if record.IsNotFound(err) {
				return nil // deleted since the scan.
			}
			return err
		}
		changed := false
		for _, spaceID := range spaceIDs {
			brief := entry.Data.Spaces[spaceID]
			if brief == nil || brief.Type != LegacyPrivateSpaceType {
				continue // already fixed or removed since the scan.
			}
			if _, safe := classifyLegacyHomeSpace(brief.Title, brief.Status); !safe {
				continue // shape changed since the scan; next run will report it.
			}
			brief.Type = coretypes.SpaceTypePersonal
			if err := brief.Validate(); err != nil {
				continue // changed elsewhere since the scan in a way that now fails; next run will report it.
			}
			changed = true
		}
		if !changed {
			return nil
		}
		// tx.Set validates the WHOLE UserDbo before persisting (the DAL's
		// normal write path, not something this migration adds), not just
		// the rewritten brief already checked above. If some unrelated
		// pre-existing defect elsewhere in this user's record makes it fail,
		// tx.Set returns that error, which aborts this run — matching
		// migrations.RepairStandardTrackerMaterialisation's precedent of
		// failing fast on a write error rather than silently limping past
		// it. The Result accumulated so far is still returned to the caller
		// (see BackfillLegacyPrivateSpaceType), and because every check here
		// is keyed on type == "private", a subsequent run resumes cleanly:
		// records already fixed are simply not matched again.
		return tx.Set(ctx, entry.Record)
	})
}
