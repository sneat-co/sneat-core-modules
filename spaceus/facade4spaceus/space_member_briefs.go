package facade4spaceus

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/logus"
)

// Every member's user record holds a brief of each of their spaces
// (users/{uid}.spaces.{spaceID}). Apps list a user's spaces from that one
// record, so the brief must carry what a list shows: besides the title, the
// space's module markers (which product a space was registered for, e.g. a
// GameTable venue) and its parent space (a team inside a company).
//
// Storage layout approved by the founder on 2026-12-10 ("1. yes"): copy each
// space's modules and parentSpaceID (and keep countryID, already on the brief,
// in step) onto every member's brief and keep them in
// step when they change, plus a one-off backfill for existing spaces.

// maxInlineBriefSyncMembers caps how many member briefs one transaction
// writes. Firestore allows 500 writes per transaction and the callers write a
// few records of their own. A space with more members is left to
// BackfillMemberSpaceBriefs, which syncs it in chunks of this size.
const maxInlineBriefSyncMembers = 400

// spaceMemberIDs returns the space's member IDs once each, without blanks:
// two writes to one document, or a key with no ID, fail a Firestore commit.
func spaceMemberIDs(space *dbo4spaceus.SpaceDbo) []string {
	ids := make([]string, 0, len(space.UserIDs))
	seen := make(map[string]struct{}, len(space.UserIDs))
	for _, id := range space.UserIDs {
		if _, dup := seen[id]; dup || strings.TrimSpace(id) == "" {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// loadUsers reads the user records of userIDs. Entries in known were already
// read in this transaction and are reused instead of read again. It only
// reads, so a caller runs it before the transaction's first write.
func loadUsers(ctx context.Context, tx dal.ReadSession, userIDs []string, known ...dbo4userus.UserEntry) ([]dbo4userus.UserEntry, error) {
	users := make([]dbo4userus.UserEntry, len(userIDs))
	var toRead []dalrecord.Record
	for i, userID := range userIDs {
		if j := slices.IndexFunc(known, func(u dbo4userus.UserEntry) bool { return u.Record != nil && u.ID == userID }); j >= 0 {
			users[i] = known[j]
			continue
		}
		users[i] = dbo4userus.NewUserEntry(userID)
		toRead = append(toRead, users[i].Record)
	}
	if len(toRead) == 0 {
		return users, nil
	}
	if err := tx.GetMulti(ctx, toRead); err != nil {
		return nil, fmt.Errorf("failed to load space users: %w", err)
	}
	return users, nil
}

// loadSpaceUsers reads the user record of every member of the space.
func loadSpaceUsers(ctx context.Context, tx dal.ReadSession, space *dbo4spaceus.SpaceDbo, known ...dbo4userus.UserEntry) ([]dbo4userus.UserEntry, error) {
	return loadUsers(ctx, tx, spaceMemberIDs(space), known...)
}

// memberBriefSyncUpdates returns the writes that copy the space's modules,
// parentSpaceID and countryID onto each loaded member's brief of the space. Members without a
// user record, or whose record has no brief of this space, are skipped: a
// field-path write there would create a partial brief that fails validation.
// Briefs that already match produce no write.
func memberBriefSyncUpdates(
	spaceID coretypes.SpaceID,
	space *dbo4spaceus.SpaceDbo,
	users []dbo4userus.UserEntry,
	now time.Time,
) (recordUpdates []dalrecord.Updates) {
	for _, user := range users {
		if !user.Record.Exists() {
			continue
		}
		brief := user.Data.GetUserSpaceInfoByID(spaceID)
		if brief == nil {
			continue
		}
		var updates []update.Update
		if !slices.Equal(brief.Modules, space.Modules) {
			brief.Modules = slices.Clone(space.Modules)
			updates = append(updates, briefFieldUpdate(spaceID, "modules", brief.Modules, len(brief.Modules) == 0))
		}
		if brief.ParentSpaceID != space.ParentSpaceID {
			brief.ParentSpaceID = space.ParentSpaceID
			updates = append(updates, briefFieldUpdate(spaceID, "parentSpaceID", brief.ParentSpaceID, brief.ParentSpaceID == ""))
		}
		if brief.CountryID != space.CountryID {
			// countryID is stored even when empty (not omitempty).
			brief.CountryID = space.CountryID
			updates = append(updates, briefFieldUpdate(spaceID, "countryID", brief.CountryID, false))
		}
		if len(updates) == 0 {
			continue
		}
		recordUpdates = append(recordUpdates, dalrecord.Updates{
			Record:  user.Record,
			Updates: append(updates, update.ByFieldName("timestamp", now)),
		})
	}
	return recordUpdates
}

// briefFieldUpdate sets users/{uid}.spaces.{spaceID}.{field}, or deletes it
// when empty is true. Callers pass empty only for omitempty fields (modules,
// parentSpaceID); countryID is always stored, so it is never deleted.
func briefFieldUpdate(spaceID coretypes.SpaceID, field string, value any, empty bool) update.Update {
	path := []string{dbo4spaceus.SpacesFiled, string(spaceID), field}
	if empty {
		return update.ByFieldPath(path, update.DeleteField)
	}
	return update.ByFieldPath(path, value)
}

// syncMemberBriefs loads the members of the space and returns the writes that
// bring their briefs in step with it. Callers append the result to
// SpaceWorkerParams.RecordUpdates; it must run before the transaction's first
// write.
func syncMemberBriefs(
	ctx context.Context,
	tx dal.ReadSession,
	spaceID coretypes.SpaceID,
	space *dbo4spaceus.SpaceDbo,
	now time.Time,
) ([]dalrecord.Updates, error) {
	return syncMemberBriefsReusing(ctx, tx, spaceID, space, now)
}

// syncMemberBriefsReusing is syncMemberBriefs for a caller that already read
// some members' user records in this transaction (e.g. the acting user). A
// space with more than maxInlineBriefSyncMembers members is not synced here:
// its writes would exceed what one transaction allows, so it is left to
// BackfillMemberSpaceBriefs.
func syncMemberBriefsReusing(
	ctx context.Context,
	tx dal.ReadSession,
	spaceID coretypes.SpaceID,
	space *dbo4spaceus.SpaceDbo,
	now time.Time,
	known ...dbo4userus.UserEntry,
) ([]dalrecord.Updates, error) {
	ids := spaceMemberIDs(space)
	if len(ids) > maxInlineBriefSyncMembers {
		logus.Warningf(ctx, "space %s has more than %d members: their briefs are left to the backfill", spaceID, maxInlineBriefSyncMembers)
		return nil, nil
	}
	users, err := loadUsers(ctx, tx, ids, known...)
	if err != nil {
		return nil, err
	}
	return memberBriefSyncUpdates(spaceID, space, users, now), nil
}
