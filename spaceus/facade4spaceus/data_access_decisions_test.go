package facade4spaceus

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

type decisionFailTx struct {
	dal.ReadwriteTransaction
	getErr, updateErr error
	cancel            context.CancelFunc
}

func (s *decisionFailTx) Get(ctx context.Context, r dalrecord.Record) error {
	if s.getErr != nil {
		return s.getErr
	}
	err := s.ReadwriteTransaction.Get(ctx, r)
	if s.cancel != nil {
		s.cancel()
	}
	return err
}
func (s *decisionFailTx) Update(ctx context.Context, k *dalrecord.Key, u []update.Update, o ...dal.Precondition) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.ReadwriteTransaction.Update(ctx, k, u, o...)
}

func TestDataAccessDecisionCAS(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	store := NewDataAccessDecisionStore()
	at := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	before := f.reloadSpace(t)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		state, err := store.ReadInSession(ctx, tx, f.space.ID)
		require.NoError(t, err)
		require.Equal(t, contract4spaceus.DataAccessDecisionState{}, state)
		state, err = store.CompareAndSetInSession(ctx, tx, f.space.ID, 0, true, lifecycleActorID, at)
		require.Equal(t, contract4spaceus.DataAccessDecisionState{Enabled: true, Revision: 1}, state)
		return err
	}))
	after := f.reloadSpace(t)
	require.Equal(t, before.Data.Title, after.Data.Title)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.UserIDs, after.Data.UserIDs)
	require.Equal(t, before.Data.Version+1, after.Data.Version)
	require.Equal(t, lifecycleActorID, after.Data.UpdatedBy)
	require.Equal(t, at, after.Data.UpdatedAt)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, 0, false, lifecycleActorID, at)
		require.ErrorIs(t, err, contract4spaceus.ErrDataAccessDecisionsConflict)
		state, err := store.ReadInSession(ctx, tx, f.space.ID)
		require.NoError(t, err)
		require.True(t, state.Enabled)
		require.EqualValues(t, 1, state.Revision)
		return nil
	}))
	// A downstream audit failure must roll back the CAS together with its transaction.
	auditErr := errors.New("audit rejected")
	require.ErrorIs(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, 1, false, lifecycleActorID, at)
		require.NoError(t, err)
		return auditErr
	}), auditErr)
	require.True(t, f.reloadSpace(t).Data.DataAccessDecisions.Enabled)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		state, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, 1, false, lifecycleActorID, at)
		require.False(t, state.Enabled)
		require.EqualValues(t, 2, state.Revision)
		return err
	}))
}

func TestDataAccessDecisionInvalidEvidence(t *testing.T) {
	for _, test := range []struct {
		name    string
		field   string
		value   any
		enabled bool
	}{
		{"present zero", "dataAccessDecisions", contract4spaceus.DataAccessDecisionState{}, false},
		{"negative", "dataAccessDecisions", contract4spaceus.DataAccessDecisionState{Revision: -1}, false},
		{"overflow", "dataAccessDecisions", contract4spaceus.DataAccessDecisionState{Revision: math.MaxInt64}, false},
		{"archived", "status", dbmodels.StatusArchived, true},
		{"root missing epoch", "lifecycleEpoch", "", true},
		{"malformed epoch", "lifecycleEpoch", "invalid", true},
		{"invalid space", "status", "corrupt", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(ctx, f.space.Key, []update.Update{update.ByFieldName(test.field, test.value)})
			}))
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				_, err := NewDataAccessDecisionStore().CompareAndSetInSession(ctx, tx, f.space.ID, 0, test.enabled, lifecycleActorID, time.Now())
				require.Error(t, err)
				return nil
			}))
		})
	}
	// Disabling an archived root remains possible.
	f := newLifecycleFixture(t, dbmodels.StatusArchived, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := NewDataAccessDecisionStore().CompareAndSetInSession(ctx, tx, f.space.ID, 0, false, lifecycleActorID, time.Now())
		return err
	}))
}

func TestDataAccessDecisionInvalidInputsAndFailures(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	store := NewDataAccessDecisionStore()
	at := time.Now()
	var nilStore *DataAccessDecisionStore
	var nilTx *decisionFailTx
	var unavailableContext context.Context
	_, err := store.ReadInSession(unavailableContext, nil, "bad")
	require.Error(t, err)
	_, err = store.ReadInSession(context.Background(), nilTx, f.space.ID)
	require.Error(t, err)
	_, err = nilStore.ReadInSession(context.Background(), nilTx, f.space.ID)
	require.Error(t, err)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for _, input := range []struct {
			revision int64
			actor    string
			at       time.Time
		}{{-1, lifecycleActorID, at}, {math.MaxInt64, lifecycleActorID, at}, {0, "", at}, {0, " bad ", at}, {0, lifecycleActorID, time.Time{}}} {
			_, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, input.revision, false, input.actor, input.at)
			require.Error(t, err)
		}
		_, err := store.ReadInSession(ctx, tx, "missing_space")
		require.Error(t, err)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = store.ReadInSession(canceled, tx, f.space.ID)
		require.ErrorIs(t, err, context.Canceled)
		failure := errors.New("storage failed")
		_, err = store.ReadInSession(ctx, &decisionFailTx{ReadwriteTransaction: tx, getErr: failure}, f.space.ID)
		require.ErrorIs(t, err, failure)
		_, err = store.CompareAndSetInSession(ctx, &decisionFailTx{ReadwriteTransaction: tx, updateErr: failure}, f.space.ID, 0, false, lifecycleActorID, at)
		require.ErrorIs(t, err, failure)
		canceled, cancel = context.WithCancel(ctx)
		_, err = store.CompareAndSetInSession(canceled, &decisionFailTx{ReadwriteTransaction: tx, cancel: cancel}, f.space.ID, 0, false, lifecycleActorID, at)
		require.ErrorIs(t, err, context.Canceled)
		return nil
	}))
}

// decisionExpiryContext models cancellation between the final storage read
// check and the mutation's own final cancellation guard.
type decisionExpiryContext struct {
	context.Context
	calls int
}

func (c *decisionExpiryContext) Err() error {
	c.calls++
	if c.calls >= 3 {
		return context.Canceled
	}
	return nil
}

func TestDataAccessDecisionRawStoredStateAndCanceledRead(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	store := NewDataAccessDecisionStore()
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, 0, true, lifecycleActorID, time.Now())
		return err
	}))
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		canceled, cancel := context.WithCancel(ctx)
		state, err := store.ReadInSession(canceled, &decisionFailTx{ReadwriteTransaction: tx, cancel: cancel}, f.space.ID)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, contract4spaceus.DataAccessDecisionState{}, state)
		_, err = store.CompareAndSetInSession(&decisionExpiryContext{Context: ctx}, tx, f.space.ID, 1, false, lifecycleActorID, time.Now())
		require.ErrorIs(t, err, context.Canceled)
		return nil
	}))
	for _, test := range []struct {
		name, field string
		value       any
	}{
		{"archived", "status", dbmodels.StatusArchived},
		{"missing epoch", "lifecycleEpoch", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(ctx, f.space.Key, []update.Update{update.ByFieldName(test.field, test.value)})
			}))
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				state, err := store.ReadInSession(ctx, tx, f.space.ID)
				require.NoError(t, err)
				require.Equal(t, contract4spaceus.DataAccessDecisionState{Enabled: true, Revision: 1}, state)
				return nil
			}))
		})
	}
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		state, err := store.CompareAndSetInSession(ctx, tx, f.space.ID, 1, false, lifecycleActorID, time.Now())
		require.False(t, state.Enabled)
		return err
	}))
}

func TestDataAccessDecisionActivationSpaceKinds(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   coretypes.SpaceType
		parent string
		legacy bool
	}{
		{"personal root", coretypes.SpaceTypePersonal, "", false},
		// Current CreateChildSpace creates a team through CreateSpace (with epoch),
		// then attaches ParentSpaceID. This fixture retains both those fields.
		{"current linked team shape", coretypes.SpaceTypeTeam, "parent_space", false},
		// Empty epoch is a valid older/raw child shape, not current creation output.
		{"legacy linked team without root epoch", coretypes.SpaceTypeTeam, "parent_space", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				updates := []update.Update{update.ByFieldName("type", test.kind), update.ByFieldName("parentSpaceID", test.parent)}
				if test.legacy {
					updates = append(updates, update.ByFieldName("lifecycleEpoch", ""))
				}
				return tx.Update(ctx, f.space.Key, updates)
			}))
			before := f.reloadSpace(t)
			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				state, err := NewDataAccessDecisionStore().CompareAndSetInSession(ctx, tx, f.space.ID, 0, true, lifecycleActorID, time.Now())
				require.Equal(t, contract4spaceus.DataAccessDecisionState{Enabled: true, Revision: 1}, state)
				return err
			}))
			after := f.reloadSpace(t)
			require.Equal(t, before.Data.Type, after.Data.Type)
			require.Equal(t, before.Data.ParentSpaceID, after.Data.ParentSpaceID)
			require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
		})
	}
}
