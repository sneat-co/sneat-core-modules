package facade4notificator

import (
	"sort"
	"time"

	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
)

// Pruning of finished events (approved storage sheet proposals/notificator-pruning.md,
// option A): finished events are removed from the per-user document inside the
// existing SendUserNotifications transaction, using the same single write.
const (
	// finishedEventMaxAge is how long after its scheduled time a finished event is kept.
	finishedEventMaxAge = 35 * 24 * time.Hour

	// finishedEventsCap is the most finished events kept per user document
	// once the age prune has run; the oldest are pruned first.
	finishedEventsCap = 300
)

// eventPath addresses one event inside NotificatorUserDbo.Extensions.
type eventPath struct {
	ext, subjType, subjID, eventID string
}

type finishedEvent struct {
	path eventPath
	at   time.Time
}

// isFinishedStatus reports whether status is terminal: sent, muted or error.
// Delayed, queued and sending events are unfinished and are never pruned.
func isFinishedStatus(status const4notificator.NotificationStatus) bool {
	switch status {
	case const4notificator.NotificationStatusSent,
		const4notificator.NotificationStatusMuted,
		const4notificator.NotificationStatusError:
		return true
	}
	return false
}

// eventScheduledAt is NotBefore, or CreatedAt when NotBefore is missing.
func eventScheduledAt(event *models4notificator.NotificationEvent) time.Time {
	if !event.NotBefore.IsZero() {
		return event.NotBefore
	}
	return event.CreatedAt
}

// selectEventsToPrune is a pure function. It returns the finished events that are
// scheduled more than finishedEventMaxAge before now, plus the oldest of the
// remaining finished events so that at most finishedEventsCap are kept.
// An event with no scheduled time at all is never age-pruned (its age is unknown)
// but counts towards the cap as the oldest.
func selectEventsToPrune(extensions map[string]models4notificator.SubjectsByType, now time.Time) []eventPath {
	var kept []finishedEvent
	var pruned []eventPath
	cutoff := now.Add(-finishedEventMaxAge)
	for ext, subjectsByType := range extensions {
		for subjType, subjects := range subjectsByType {
			for subjID, subject := range subjects {
				for eventID, event := range subject {
					if event == nil || !isFinishedStatus(event.Status) {
						continue
					}
					fe := finishedEvent{
						path: eventPath{ext: ext, subjType: subjType, subjID: subjID, eventID: eventID},
						at:   eventScheduledAt(event),
					}
					if !fe.at.IsZero() && fe.at.Before(cutoff) {
						pruned = append(pruned, fe.path)
					} else {
						kept = append(kept, fe)
					}
				}
			}
		}
	}
	if excess := len(kept) - finishedEventsCap; excess > 0 {
		sort.Slice(kept, func(i, j int) bool {
			if !kept[i].at.Equal(kept[j].at) {
				return kept[i].at.Before(kept[j].at)
			}
			return lessPath(kept[i].path, kept[j].path)
		})
		for _, fe := range kept[:excess] {
			pruned = append(pruned, fe.path)
		}
	}
	return pruned
}

func lessPath(a, b eventPath) bool {
	if a.ext != b.ext {
		return a.ext < b.ext
	}
	if a.subjType != b.subjType {
		return a.subjType < b.subjType
	}
	if a.subjID != b.subjID {
		return a.subjID < b.subjID
	}
	return a.eventID < b.eventID
}

// pruneFinishedEvents removes the selected events from extensions in memory and
// returns the field deletes for the same write. Emptied parents (subject, type,
// extension) are deleted as one field at the highest emptied level, because a
// stored document must not hold empty subject or type maps, and so that no
// delete path is a prefix of another.
func pruneFinishedEvents(extensions map[string]models4notificator.SubjectsByType, now time.Time) []update.Update {
	paths := selectEventsToPrune(extensions, now)
	if len(paths) == 0 {
		return nil
	}
	sort.Slice(paths, func(i, j int) bool { return lessPath(paths[i], paths[j]) })

	type subjectKey struct{ ext, subjType, subjID string }
	type typeKey struct{ ext, subjType string }
	removed := make(map[subjectKey][]string)
	var subjectKeys []subjectKey
	for _, p := range paths {
		k := subjectKey{p.ext, p.subjType, p.subjID}
		if _, ok := removed[k]; !ok {
			subjectKeys = append(subjectKeys, k)
		}
		removed[k] = append(removed[k], p.eventID)
		delete(extensions[p.ext][p.subjType][p.subjID], p.eventID)
	}

	var updates []update.Update
	deletedExt := make(map[string]bool)
	deletedType := make(map[typeKey]bool)
	for _, k := range subjectKeys { // sorted, so parents are visited consistently
		subjects := extensions[k.ext][k.subjType]
		if len(subjects[k.subjID]) == 0 {
			delete(subjects, k.subjID)
		}
		if len(subjects) == 0 {
			delete(extensions[k.ext], k.subjType)
		}
		if len(extensions[k.ext]) == 0 {
			delete(extensions, k.ext)
		}
	}
	for _, k := range subjectKeys {
		switch {
		case extensions[k.ext] == nil:
			if !deletedExt[k.ext] {
				deletedExt[k.ext] = true
				updates = append(updates, update.DeleteByFieldPath("extensions", k.ext))
			}
		case extensions[k.ext][k.subjType] == nil:
			tk := typeKey{k.ext, k.subjType}
			if !deletedType[tk] {
				deletedType[tk] = true
				updates = append(updates, update.DeleteByFieldPath("extensions", k.ext, k.subjType))
			}
		case extensions[k.ext][k.subjType][k.subjID] == nil:
			updates = append(updates, update.DeleteByFieldPath("extensions", k.ext, k.subjType, k.subjID))
		default:
			for _, eventID := range removed[k] {
				updates = append(updates, update.DeleteByFieldPath("extensions", k.ext, k.subjType, k.subjID, eventID))
			}
		}
	}
	return updates
}
