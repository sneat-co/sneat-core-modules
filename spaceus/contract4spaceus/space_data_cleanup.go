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
