package dal4windowus

import (
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// WindowEntry is the typed authoritative window record.
type WindowEntry = dalrecord.DataWithID[string, *dbo4windowus.WindowDbo]

// SubjectStateEntry is the typed per-subject host-side state record.
type SubjectStateEntry = dalrecord.DataWithID[string, *dbo4windowus.SubjectStateDbo]

// GrantMirrorEntry is the typed home-Space mirror of a window.
type GrantMirrorEntry = dalrecord.DataWithID[string, *dbo4windowus.WindowGrantMirrorDbo]

// NewWindowEntry builds a typed window entry, refusing a malformed address
// rather than panicking inside the key builder.
func NewWindowEntry(
	hostSpaceID coretypes.SpaceID,
	windowID string,
	dbo *dbo4windowus.WindowDbo,
) (WindowEntry, error) {
	key, err := NewWindowKey(hostSpaceID, windowID)
	if err != nil {
		return WindowEntry{}, err
	}
	if dbo == nil {
		dbo = new(dbo4windowus.WindowDbo)
	}
	return dalrecord.NewDataWithID(windowID, key, dbo), nil
}

// NewSubjectStateEntry builds a typed per-subject state entry.
func NewSubjectStateEntry(
	hostSpaceID coretypes.SpaceID,
	subjectStateID string,
	dbo *dbo4windowus.SubjectStateDbo,
) (SubjectStateEntry, error) {
	key, err := NewSubjectStateKey(hostSpaceID, subjectStateID)
	if err != nil {
		return SubjectStateEntry{}, err
	}
	if dbo == nil {
		dbo = new(dbo4windowus.SubjectStateDbo)
	}
	return dalrecord.NewDataWithID(subjectStateID, key, dbo), nil
}

// NewGrantMirrorEntry builds a typed home-Space mirror entry.
func NewGrantMirrorEntry(
	homeSpaceID coretypes.SpaceID,
	windowID string,
	dbo *dbo4windowus.WindowGrantMirrorDbo,
) (GrantMirrorEntry, error) {
	key, err := NewGrantMirrorKey(homeSpaceID, windowID)
	if err != nil {
		return GrantMirrorEntry{}, err
	}
	if dbo == nil {
		dbo = new(dbo4windowus.WindowGrantMirrorDbo)
	}
	return dalrecord.NewDataWithID(windowID, key, dbo), nil
}
