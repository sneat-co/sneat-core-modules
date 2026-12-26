package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// RootSpaceLifecycleAuthority is the production native Core implementation of
// contract4spaceus.RootSpaceLifecycleAuthority.
type RootSpaceLifecycleAuthority struct {
	now      func() time.Time
	newEpoch func() (string, error)
}

var _ contract4spaceus.RootSpaceLifecycleAuthority = (*RootSpaceLifecycleAuthority)(nil)

// NewRootSpaceLifecycleAuthority returns the native root Space lifecycle
// authority. It uses crypto/rand epochs and the current clock.
func NewRootSpaceLifecycleAuthority() *RootSpaceLifecycleAuthority {
	return &RootSpaceLifecycleAuthority{
		now:      time.Now,
		newEpoch: dbo4spaceus.NewSpaceLifecycleEpoch,
	}
}

// ReadRootSpaceLifecycleInSession reads current lifecycle evidence from the
// supplied read session. It never falls back to the context database.
func (a *RootSpaceLifecycleAuthority) ReadRootSpaceLifecycleInSession(
	ctx context.Context,
	session dal.ReadSession,
	spaceID coretypes.SpaceID,
) (snapshot contract4spaceus.RootSpaceLifecycleSnapshot, err error) {
	if a == nil || !validSpaceAccessReadSession(ctx, session, spaceID) {
		return snapshot, fmt.Errorf("%w: invalid root Space lifecycle request", contract4spaceus.ErrRootSpaceLifecycleUnavailable)
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err = session.Get(ctx, space.Record); err != nil {
		return snapshot, fmt.Errorf("%w: root Space cannot be read: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	return rootSpaceLifecycleSnapshotFromSpace(space)
}

// TransitionRootSpaceStatus authenticates the current owner/admin and rotates
// the lifecycle epoch atomically only for a genuine active<->archived
// transition. A no-op status preserves both status and epoch. It applies the
// rules of checkSpaceStatusTransition and brings the members' briefs in step.
func (a *RootSpaceLifecycleAuthority) TransitionRootSpaceStatus(
	ctx facade.ContextWithUser,
	request contract4spaceus.RootSpaceStatusTransitionRequest,
) (snapshot contract4spaceus.RootSpaceLifecycleSnapshot, err error) {
	if a == nil || a.now == nil || a.newEpoch == nil {
		return snapshot, errors.New("root Space lifecycle authority is not configured")
	}
	if ctx == nil || ctx.User() == nil {
		return snapshot, fmt.Errorf("%w: authentication is required", facade.ErrUnauthorized)
	}
	if err = request.Validate(); err != nil {
		return snapshot, err
	}
	actorID := ctx.User().GetUserID()
	observedAt := a.now().UTC()
	err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) (txErr error) {
		snapshot, txErr = a.transitionRootSpaceStatusTx(txCtx, tx, request, actorID, observedAt, false)
		return txErr
	})
	return snapshot, err
}

// transitionRootSpaceStatusTx makes every read and check, then writes the Space
// and its members' briefs. With enrolLegacy, a Space that has no lifecycle epoch
// yet gets its first one from this transition: the transition mints a fresh
// epoch anyway, and an absent one never admitted anybody.
func (a *RootSpaceLifecycleAuthority) transitionRootSpaceStatusTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RootSpaceStatusTransitionRequest,
	actorID string,
	observedAt time.Time,
	enrolLegacy bool,
) (snapshot contract4spaceus.RootSpaceLifecycleSnapshot, err error) {
	space, actor, err := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, request.SpaceID, actorID)
	if err != nil {
		return snapshot, err
	}
	if !enrolLegacy || space.Data.LifecycleEpoch != "" {
		if err = validateRootSpaceLifecycleEvidence(space); err != nil {
			return snapshot, err
		}
	}
	if space.Data.Status == request.TargetStatus {
		return rootSpaceLifecycleSnapshot(space), nil
	}
	if !dbo4spaceus.IsRootSpaceLifecycleStatus(space.Data.Status) {
		return snapshot, fmt.Errorf("%w: current root Space status %q is not transitionable",
			facade.ErrBadRequest, space.Data.Status)
	}
	if err = checkSpaceStatusTransition(ctx, tx, space, request.TargetStatus); err != nil {
		return snapshot, err
	}
	nextEpoch, err := a.newEpoch()
	if err != nil {
		return snapshot, fmt.Errorf("failed to mint root Space lifecycle epoch: %w", err)
	}
	if err = dbo4spaceus.ValidateSpaceLifecycleEpoch(nextEpoch); err != nil {
		return snapshot, err
	}
	if nextEpoch == space.Data.LifecycleEpoch {
		return snapshot, errors.New("root Space lifecycle epoch did not rotate")
	}
	space.Data.Status = request.TargetStatus
	space.Data.LifecycleEpoch = nextEpoch
	space.Data.IncreaseVersion(observedAt, actorID)
	if err = space.Data.Validate(); err != nil {
		return snapshot, fmt.Errorf("root Space is invalid before lifecycle transition: %w", err)
	}
	briefUpdates, err := syncMemberBriefsReusing(ctx, tx, space.ID, space.Data, observedAt, actor)
	if err != nil {
		return snapshot, err
	}
	if err = tx.Update(ctx, space.Key, []update.Update{
		update.ByFieldName("status", request.TargetStatus),
		update.ByFieldName("lifecycleEpoch", nextEpoch),
		update.ByFieldName("v", space.Data.Version),
		update.ByFieldName("timestamp", observedAt),
		update.ByFieldName("updatedAt", observedAt),
		update.ByFieldName("updatedBy", actorID),
	}); err != nil {
		return snapshot, fmt.Errorf("failed to transition root Space status: %w", err)
	}
	for _, u := range briefUpdates {
		if err = tx.Update(ctx, u.Record.Key(), u.Updates); err != nil {
			return snapshot, fmt.Errorf("failed to update a member's brief of the Space: %w", err)
		}
	}
	return rootSpaceLifecycleSnapshotFromSpace(space)
}

// PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction plans the first
// lifecycle epoch for a legacy root. Every read happens here; Apply performs
// only the metadata write after the caller has finished its own reads and
// authority checks.
//
// A missing epoch is replaced with a fresh cryptographically random epoch
// minted by native Core. Callers must prepare exactly one plan per distinct
// root per original transaction (cohort), share its Snapshot with every member,
// and Apply it once. No caller-supplied or historically derived value is
// reused, so re-enrollment after lifecycle metadata loss cannot revive an old
// admission identity.
func (a *RootSpaceLifecycleAuthority) PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest,
) (contract4spaceus.PreparedRootSpaceLegacyLifecycleEnrollment, error) {
	if a == nil || a.now == nil || a.newEpoch == nil {
		return nil, errors.New("root Space lifecycle authority is not configured")
	}
	if ctx == nil || tx == nil {
		return nil, errors.New("root Space lifecycle enrollment transaction is required")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	if err := tx.Get(ctx, space.Record); err != nil || !space.Record.Exists() {
		return nil, fmt.Errorf("%w: root Space cannot be read: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	if err := space.Data.Validate(); err != nil {
		return nil, fmt.Errorf("%w: root Space is invalid: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	observedAt := a.now().UTC()
	if space.Data.LifecycleEpoch != "" {
		// A valid stored epoch is stable: the plan is a no-op that preserves it.
		return &preparedRootSpaceLegacyLifecycleEnrollment{
			space:      space,
			snapshot:   rootSpaceLifecycleSnapshot(space),
			observedAt: observedAt,
			tx:         tx,
		}, nil
	}
	nextEpoch, mintErr := a.newEpoch()
	if mintErr != nil {
		return nil, fmt.Errorf("failed to mint root Space lifecycle epoch: %w", mintErr)
	}
	if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(nextEpoch); err != nil {
		return nil, err
	}
	snapshot := rootSpaceLifecycleSnapshot(space)
	snapshot.LifecycleEpoch = nextEpoch
	snapshot.Version++
	snapshot.UpdatedAt = observedAt
	return &preparedRootSpaceLegacyLifecycleEnrollment{
		space:      space,
		snapshot:   snapshot,
		epoch:      nextEpoch,
		observedAt: observedAt,
		changed:    true,
		tx:         tx,
	}, nil
}

type preparedRootSpaceLegacyLifecycleEnrollment struct {
	space      dbo4spaceus.SpaceEntry
	snapshot   contract4spaceus.RootSpaceLifecycleSnapshot
	epoch      string
	observedAt time.Time
	changed    bool
	tx         dal.ReadwriteTransaction
	mu         sync.Mutex
	applied    bool
}

func (p *preparedRootSpaceLegacyLifecycleEnrollment) Snapshot() contract4spaceus.RootSpaceLifecycleSnapshot {
	if p == nil {
		return contract4spaceus.RootSpaceLifecycleSnapshot{}
	}
	return p.snapshot
}

func (p *preparedRootSpaceLegacyLifecycleEnrollment) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if p == nil || p.space.Data == nil || ctx == nil || tx == nil || p.tx == nil || p.observedAt.IsZero() {
		return errors.New("prepared root Space lifecycle enrollment is invalid")
	}
	if !sameRootSpaceLifecycleTransaction(p.tx, tx) {
		return errors.New("prepared root Space lifecycle enrollment must be applied to the transaction that prepared it")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared root Space lifecycle enrollment has already been applied")
	}
	p.applied = true
	if !p.changed {
		return nil
	}
	p.space.Data.LifecycleEpoch = p.epoch
	p.space.Data.IncreaseVersion(p.observedAt, p.space.Data.UpdatedBy)
	if err := p.space.Data.Validate(); err != nil {
		return fmt.Errorf("root Space is invalid before lifecycle enrollment: %w", err)
	}
	return tx.Update(ctx, p.space.Key, []update.Update{
		update.ByFieldName("lifecycleEpoch", p.epoch),
		update.ByFieldName("v", p.space.Data.Version),
		update.ByFieldName("timestamp", p.observedAt),
		update.ByFieldName("updatedAt", p.observedAt),
	})
}

func sameRootSpaceLifecycleTransaction(left, right dal.ReadwriteTransaction) bool {
	lv, rv := reflect.ValueOf(left), reflect.ValueOf(right)
	return lv.Type() == rv.Type() && lv.Comparable() && rv.Comparable() && lv.Interface() == rv.Interface()
}

func validateRootSpaceLifecycleEvidence(space dbo4spaceus.SpaceEntry) error {
	if !space.Record.Exists() || space.Data == nil {
		return fmt.Errorf("%w: root Space does not exist", contract4spaceus.ErrRootSpaceLifecycleUnavailable)
	}
	if err := space.Data.Validate(); err != nil {
		return fmt.Errorf("%w: root Space is invalid: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(space.Data.LifecycleEpoch); err != nil {
		return fmt.Errorf("%w: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	return nil
}

func rootSpaceLifecycleSnapshotFromSpace(space dbo4spaceus.SpaceEntry) (contract4spaceus.RootSpaceLifecycleSnapshot, error) {
	if err := validateRootSpaceLifecycleEvidence(space); err != nil {
		return contract4spaceus.RootSpaceLifecycleSnapshot{}, err
	}
	snapshot := rootSpaceLifecycleSnapshot(space)
	if err := snapshot.Validate(); err != nil {
		return contract4spaceus.RootSpaceLifecycleSnapshot{}, fmt.Errorf("%w: %v", contract4spaceus.ErrRootSpaceLifecycleUnavailable, err)
	}
	return snapshot, nil
}

func rootSpaceLifecycleSnapshot(space dbo4spaceus.SpaceEntry) contract4spaceus.RootSpaceLifecycleSnapshot {
	return contract4spaceus.RootSpaceLifecycleSnapshot{
		SpaceID:        space.ID,
		SpaceType:      coretypes.CanonicalSpaceType(space.Data.Type),
		ParentSpaceID:  space.Data.ParentSpaceID,
		Status:         space.Data.Status,
		LifecycleEpoch: space.Data.LifecycleEpoch,
		Version:        space.Data.Version,
		CreatedBy:      space.Data.CreatedBy,
		CreatedAt:      space.Data.CreatedAt,
		UpdatedBy:      space.Data.UpdatedBy,
		UpdatedAt:      space.Data.UpdatedAt,
	}
}
