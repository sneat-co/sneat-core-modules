package facade4spaceus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Every member's user record holds a brief of each of their spaces
// (users/{uid}.spaces.{spaceID}). Apps list a user's spaces from that one
// record, so the brief must carry what a list shows: besides the title, the
// space's module markers (which product a space was registered for, e.g. a
// GameTable venue) and its parent space (a team inside a company).
//
// Storage layout approved by the founder on 2026-12-10 ("1. yes"): copy each
// space's modules and parentSpaceID onto every member's brief and keep them in
// step when they change, plus a one-off backfill for existing spaces.

// loadSpaceUsers reads the user record of every member of the space. It only
// reads, so a caller runs it before the transaction's first write.
func loadSpaceUsers(ctx context.Context, tx dal.ReadSession, space *dbo4spaceus.SpaceDbo) ([]dbo4userus.UserEntry, error) {
	users := make([]dbo4userus.UserEntry, len(space.UserIDs))
	if len(users) == 0 {
		return users, nil
	}
	userRecords := make([]dalrecord.Record, len(users))
	for i, userID := range space.UserIDs {
		users[i] = dbo4userus.NewUserEntry(userID)
		userRecords[i] = users[i].Record
	}
	if err := tx.GetMulti(ctx, userRecords); err != nil {
		return nil, fmt.Errorf("failed to load space users: %w", err)
	}
	return users, nil
}

// memberBriefSyncUpdates returns the writes that copy the space's modules and
// parentSpaceID onto each loaded member's brief of the space. Members without a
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
// when the value is empty (both fields are omitempty on the brief).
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
	users, err := loadSpaceUsers(ctx, tx, space)
	if err != nil {
		return nil, err
	}
	return memberBriefSyncUpdates(spaceID, space, users, now), nil
}
