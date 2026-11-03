package facade4spaceus

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// DataAccessDecisionStore is the native transaction-only activation store.
// Authentication and atomic append-only audit are obligations of its trusted host.
type DataAccessDecisionStore struct{}

var _ contract4spaceus.DataAccessDecisionStore = (*DataAccessDecisionStore)(nil)

func NewDataAccessDecisionStore() *DataAccessDecisionStore { return &DataAccessDecisionStore{} }

func (s *DataAccessDecisionStore) read(ctx context.Context, session dal.ReadSession, id coretypes.SpaceID) (dbo4spaceus.SpaceEntry, contract4spaceus.DataAccessDecisionState, error) {
	var state contract4spaceus.DataAccessDecisionState
	space := dbo4spaceus.NewSpaceEntry(id)
	if s == nil || !validSpaceAccessReadSession(ctx, session, id) {
		return space, state, contract4spaceus.ErrDataAccessDecisionsUnavailable
	}
	if err := ctx.Err(); err != nil {
		return space, state, err
	}
	if err := session.Get(ctx, space.Record); err != nil {
		return space, state, err
	}
	if !space.Record.Exists() || space.Data.Validate() != nil {
		return space, state, contract4spaceus.ErrDataAccessDecisionsUnavailable
	}
	if space.Data.DataAccessDecisions != nil {
		state = *space.Data.DataAccessDecisions
		if state.Revision < 1 || state.Revision == math.MaxInt64 {
			return space, contract4spaceus.DataAccessDecisionState{}, contract4spaceus.ErrDataAccessDecisionsUnavailable
		}
	}
	if err := ctx.Err(); err != nil {
		return space, contract4spaceus.DataAccessDecisionState{}, err
	}
	return space, state, nil
}

// ReadInSession returns persisted storage state, not effective permission. The
// host must freshly verify the appropriate Space-kind, parent and native lifecycle authority
// in the same transaction before using Enabled for a protected decision.
func (s *DataAccessDecisionStore) ReadInSession(ctx context.Context, session dal.ReadSession, id coretypes.SpaceID) (contract4spaceus.DataAccessDecisionState, error) {
	_, state, err := s.read(ctx, session, id)
	return state, err
}

// CompareAndSetInSession rereads the Space on every transaction attempt and
// increments activation revision even for an unchanged value. No Space is created.
func (s *DataAccessDecisionStore) CompareAndSetInSession(ctx context.Context, tx dal.ReadwriteTransaction, id coretypes.SpaceID, expected int64, enabled bool, actorID string, at time.Time) (contract4spaceus.DataAccessDecisionState, error) {
	var zero contract4spaceus.DataAccessDecisionState
	if expected < 0 || expected >= math.MaxInt64-1 || strings.TrimSpace(actorID) != actorID || !validSpaceAccessUserID(actorID) || at.IsZero() {
		return zero, contract4spaceus.ErrDataAccessDecisionsUnavailable
	}
	space, current, err := s.read(ctx, tx, id)
	if err != nil {
		return zero, err
	}
	if current.Revision != expected {
		return zero, contract4spaceus.ErrDataAccessDecisionsConflict
	}
	if enabled && (space.Data.Status != dbmodels.StatusActive || (space.Data.ParentSpaceID == "" && dbo4spaceus.ValidateSpaceLifecycleEpoch(space.Data.LifecycleEpoch) != nil)) {
		return zero, contract4spaceus.ErrDataAccessDecisionsUnavailable
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	next := contract4spaceus.DataAccessDecisionState{Enabled: enabled, Revision: expected + 1}
	at = at.UTC()
	space.Data.IncreaseVersion(at, actorID)
	err = tx.Update(ctx, space.Key, []update.Update{
		update.ByFieldName("dataAccessDecisions", next),
		update.ByFieldName("v", space.Data.Version),
		update.ByFieldName("timestamp", at),
		update.ByFieldName("updatedAt", at),
		update.ByFieldName("updatedBy", actorID),
	})
	if err != nil {
		return zero, err
	}
	return next, nil
}
