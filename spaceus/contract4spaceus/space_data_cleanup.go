package contract4spaceus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// SpaceDataCleanupRequest identifies the module data a Space deletion removes.
// The actor has already been proven to be the Space's owner and only user.
type SpaceDataCleanupRequest struct {
	SpaceID     coretypes.SpaceID
	ModuleID    coretypes.ExtID
	ActorUserID string
}

// SpaceDataCleanupParticipant is implemented by every module that stores data
// in a Space (under spaces/{id}/ext/{module} or deeper). Core Spaces refuses to
// delete a Space whose modules include one without a registered participant,
// so unknown module data is never orphaned or silently destroyed.
//
// Deletion runs in ONE read-write transaction and follows Firestore's rule
// that every read precedes the first write. Core therefore calls
// PrepareSpaceDataCleanup on every participant first (reads only), and only
// when every returned cleanup reports IsEmpty does it call DeleteSpaceData on
// each (writes only).
type SpaceDataCleanupParticipant interface {
	// PrepareSpaceDataCleanup reads, and only reads, what the module needs in
	// tx to decide whether the Space can go and which records to delete. It
	// must not write, start another transaction, or make an external call. It
	// may be called again on a transaction retry and must not keep state
	// between calls outside the returned value.
	PrepareSpaceDataCleanup(ctx context.Context, tx dal.ReadwriteTransaction, request SpaceDataCleanupRequest) (SpaceDataCleanup, error)
}

// SpaceDataCleanup is one participant's prepared plan for one transaction
// attempt.
type SpaceDataCleanup interface {
	// IsEmpty reports whether, once DeleteSpaceData has run, the module
	// would hold no data for the Space — for example, the contacts module
	// holds nothing but the actor's own contact. false makes Core refuse the
	// deletion; nothing is written.
	IsEmpty() bool

	// DeleteSpaceData deletes the module's records of the Space in tx. It
	// must only write: every read belongs in PrepareSpaceDataCleanup.
	DeleteSpaceData(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// PendingSpaceInvitesReader answers whether a Space still has live invites,
// using only the supplied read session (the caller's transaction). Core Spaces
// consumes it before deleting a Space; invitus implements it.
type PendingSpaceInvitesReader interface {
	HasPendingSpaceInvitesInSession(ctx context.Context, session dal.ReadSession, spaceID coretypes.SpaceID) (bool, error)
}

// NoSpaceData returns a participant for a module that stores no data in
// Spaces: its cleanup always reports empty and deletes nothing. Registering it
// is an explicit declaration, so a module that forgets to register anything
// still blocks Space deletion.
func NoSpaceData() SpaceDataCleanupParticipant {
	return noSpaceData{}
}

type noSpaceData struct{}

func (noSpaceData) PrepareSpaceDataCleanup(context.Context, dal.ReadwriteTransaction, SpaceDataCleanupRequest) (SpaceDataCleanup, error) {
	return noSpaceData{}, nil
}

func (noSpaceData) IsEmpty() bool { return true }

func (noSpaceData) DeleteSpaceData(context.Context, dal.ReadwriteTransaction) error { return nil }

// SpaceDataProbe reports, reading only through tx, whether a module still
// holds data for request.SpaceID.
type SpaceDataProbe func(ctx context.Context, tx dal.ReadwriteTransaction, request SpaceDataCleanupRequest) (hasData bool, err error)

// RefuseWhileDataExists returns a participant for a module that cannot yet
// clean its Space data safely (for example data that other records reference
// from outside the Space). It reports not empty, so the deletion is refused,
// whenever probe finds data, and it never deletes anything.
func RefuseWhileDataExists(probe SpaceDataProbe) SpaceDataCleanupParticipant {
	if probe == nil {
		panic("RefuseWhileDataExists: probe is nil")
	}
	return refuseWhileDataExists{probe: probe}
}

type refuseWhileDataExists struct {
	probe SpaceDataProbe
}

func (p refuseWhileDataExists) PrepareSpaceDataCleanup(ctx context.Context, tx dal.ReadwriteTransaction, request SpaceDataCleanupRequest) (SpaceDataCleanup, error) {
	hasData, err := p.probe(ctx, tx, request)
	if err != nil {
		return nil, err
	}
	if hasData {
		return dataRemains{}, nil
	}
	return noSpaceData{}, nil
}

type dataRemains struct{}

func (dataRemains) IsEmpty() bool { return false }

func (dataRemains) DeleteSpaceData(context.Context, dal.ReadwriteTransaction) error { return nil }
