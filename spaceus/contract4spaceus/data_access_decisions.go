package contract4spaceus

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

var (
	ErrDataAccessDecisionsUnavailable = errors.New("space data-access decisions unavailable")
	ErrDataAccessDecisionsConflict    = errors.New("space data-access decisions revision conflict")
)

// DataAccessDecisionState is server-owned activation metadata. An absent stored
// field alone represents OFF at revision zero. It is never operator authority
// or proof of a currently active Space or valid native lifecycle.
type DataAccessDecisionState struct {
	Enabled  bool  `json:"enabled" firestore:"enabled"`
	Revision int64 `json:"revision" firestore:"revision"`
}

// DataAccessDecisionStore uses only the caller's transaction. The trusted host
// must independently authorize the operator and append its immutable audit event
// in that same transaction before committing. This port grants no authority.
type DataAccessDecisionStore interface {
	// ReadInSession reads raw persisted state. A host consuming Enabled must
	// independently verify appropriate Space-kind, parent and native lifecycle authority
	// in this same transaction; archived roots can retain persisted ON.
	ReadInSession(context.Context, dal.ReadSession, coretypes.SpaceID) (DataAccessDecisionState, error)
	CompareAndSetInSession(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, int64, bool, string, time.Time) (DataAccessDecisionState, error)
}
