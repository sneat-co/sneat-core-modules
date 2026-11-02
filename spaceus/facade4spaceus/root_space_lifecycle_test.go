package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

const lifecycleActorID = "lifecycle-actor"

type lifecycleFixture struct {
	db    dal.DB
	space dbo4spaceus.SpaceEntry
	user  dbo4userus.UserEntry
	ctx   facade.ContextWithUser
}

func newLifecycleFixture(t *testing.T, status dbmodels.Status, role string) *lifecycleFixture {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := dbo4spaceus.NewSpaceEntryWithDbo("lifecycle_space", newValidSpaceDbo([]string{lifecycleActorID}))
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Title = "Lifecycle root"
	space.Data.Status = status
	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	space.Data.LifecycleEpoch = epoch
	user := newUserForRename(lifecycleActorID, space, role)
	insertRenameFixtures(t, db, space.Record, user.Record)
	return &lifecycleFixture{
		db:    db,
		space: space,
		user:  user,
		ctx:   facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), lifecycleActorID),
	}
}

func (f *lifecycleFixture) reloadSpace(t *testing.T) dbo4spaceus.SpaceEntry {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(f.space.ID)
	require.NoError(t, f.db.Get(context.Background(), space.Record))
	return space
}

func (f *lifecycleFixture) reloadUser(t *testing.T) dbo4userus.UserEntry {
	t.Helper()
	user := dbo4userus.NewUserEntry(f.user.ID)
	require.NoError(t, f.db.Get(context.Background(), user.Record))
	return user
}

// clearLifecycleEpoch removes only the lifecycle metadata, the bounded
// corruption fixture used to model a legacy root whose epoch was lost.
func clearLifecycleEpoch(t *testing.T, db dal.DB, key *dalrecord.Key) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, key, []update.Update{update.ByFieldName("lifecycleEpoch", "")})
	}))
}

func TestRootSpaceStatusTransitionABARotatesEpochWithoutIntermediateReads(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	authority := NewRootSpaceLifecycleAuthority()
	before := f.reloadSpace(t)

	archived, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusArchived, archived.Status)
	require.NotEqual(t, before.Data.LifecycleEpoch, archived.LifecycleEpoch)

	restored, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusActive,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusActive, restored.Status)
	require.NotEqual(t, archived.LifecycleEpoch, restored.LifecycleEpoch)
	require.NotEqual(t, before.Data.LifecycleEpoch, restored.LifecycleEpoch)

	persisted := f.reloadSpace(t)
	require.Equal(t, dbmodels.StatusActive, persisted.Data.Status)
	require.Equal(t, restored.LifecycleEpoch, persisted.Data.LifecycleEpoch)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(persisted.Data.LifecycleEpoch))
}

func TestRootSpaceStatusNoOpPreservesEpochAndWritesNothing(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	authority := NewRootSpaceLifecycleAuthority()
	before := f.reloadSpace(t)

	for i := 0; i < 2; i++ {
		got, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
			SpaceID: f.space.ID, TargetStatus: dbmodels.StatusActive,
		})
		require.NoError(t, err)
		require.Equal(t, before.Data.LifecycleEpoch, got.LifecycleEpoch)
		require.Equal(t, before.Data.Version, got.Version)
		require.Equal(t, before.Data.UpdatedAt, got.UpdatedAt)
	}
	persisted := f.reloadSpace(t)
	require.Equal(t, before.Data.LifecycleEpoch, persisted.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Version, persisted.Data.Version)
	require.Equal(t, before.Data.UpdatedAt, persisted.Data.UpdatedAt)
}

func TestRootSpaceTitleEditDoesNotChangeLifecycleEpoch(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	before := f.reloadSpace(t)

	_, err := UpdateSpaceTitle(f.ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: f.space.ID},
		Title:        "A benign rename",
	})
	require.NoError(t, err)

	after := f.reloadSpace(t)
	require.Equal(t, "A benign rename", after.Data.Title)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Status, after.Data.Status)
}

func TestRootSpaceArchivedRestoreAcceptsCurrentAdmin(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusArchived, const4contactus.SpaceMemberRoleAdmin)
	authority := NewRootSpaceLifecycleAuthority()
	before := f.reloadSpace(t)

	got, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusActive,
	})
	require.NoError(t, err)
	require.Equal(t, dbmodels.StatusActive, got.Status)
	require.NotEqual(t, before.Data.LifecycleEpoch, got.LifecycleEpoch)
}

func TestRootSpaceStatusTransitionRejectsUnauthorizedActorWithoutWrites(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleMember)
	authority := NewRootSpaceLifecycleAuthority()
	before := f.reloadSpace(t)

	_, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.ErrorIs(t, err, facade.ErrForbidden)
	require.True(t, dal4spaceus.IsNotSpaceManager(err))

	after := f.reloadSpace(t)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Version, after.Data.Version)
}

func TestRootSpaceStatusTransitionRejectsUnsupportedStatusesWithoutWrites(t *testing.T) {
	for _, tt := range []struct {
		name    string
		current dbmodels.Status
		target  dbmodels.Status
	}{
		{name: "target_draft", current: dbmodels.StatusActive, target: dbmodels.StatusDraft},
		{name: "target_deleted", current: dbmodels.StatusActive, target: dbmodels.StatusDeleted},
		{name: "target_unknown", current: dbmodels.StatusActive, target: "suspended"},
		{name: "current_draft", current: dbmodels.StatusDraft, target: dbmodels.StatusActive},
		{name: "current_deleted", current: dbmodels.StatusDeleted, target: dbmodels.StatusActive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLifecycleFixture(t, tt.current, const4contactus.SpaceMemberRoleOwner)
			authority := NewRootSpaceLifecycleAuthority()
			before := f.reloadSpace(t)

			_, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
				SpaceID: f.space.ID, TargetStatus: tt.target,
			})
			require.Error(t, err)

			after := f.reloadSpace(t)
			require.Equal(t, before.Data.Status, after.Data.Status)
			require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
			require.Equal(t, before.Data.Version, after.Data.Version)
		})
	}
}

func TestRootSpaceStatusTransitionMissingEpochFailsClosed(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, f.space.Key, []update.Update{update.ByFieldName("lifecycleEpoch", "")})
	}))
	before := f.reloadSpace(t)

	_, err := NewRootSpaceLifecycleAuthority().TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	after := f.reloadSpace(t)
	require.Empty(t, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.Version, after.Data.Version)
}

func TestRootSpaceReadLifecycleFailsClosedWithoutEpoch(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, f.space.Key, []update.Update{update.ByFieldName("lifecycleEpoch", "")})
	}))

	_, err := NewRootSpaceLifecycleAuthority().ReadRootSpaceLifecycleInSession(context.Background(), f.db, f.space.ID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)
}

type corruptLifecycleData struct {
	data *dbo4spaceus.SpaceDbo
}

func (c corruptLifecycleData) fill(rec dalrecord.Record) error {
	*rec.Data().(*dbo4spaceus.SpaceDbo) = *c.data
	rec.SetError(nil)
	return nil
}

type corruptLifecycleReadSession struct {
	dal.ReadSession
	data *dbo4spaceus.SpaceDbo
}

func (c corruptLifecycleReadSession) Get(_ context.Context, rec dalrecord.Record) error {
	return corruptLifecycleData{data: c.data}.fill(rec)
}

type corruptLifecycleTx struct {
	dal.ReadwriteTransaction
	data *dbo4spaceus.SpaceDbo
}

func (c corruptLifecycleTx) Get(_ context.Context, rec dalrecord.Record) error {
	return corruptLifecycleData{data: c.data}.fill(rec)
}

func TestRootSpaceCorruptEpochFailsClosed(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	corrupt := *f.space.Data
	corrupt.LifecycleEpoch = "corrupt"

	authority := NewRootSpaceLifecycleAuthority()
	_, err := authority.ReadRootSpaceLifecycleInSession(context.Background(),
		corruptLifecycleReadSession{ReadSession: f.db, data: &corrupt}, f.space.ID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	_, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(context.Background(),
		corruptLifecycleTx{ReadwriteTransaction: nil, data: &corrupt},
		contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)
}

type lifecycleObservedTx struct {
	dal.ReadwriteTransaction
	ops     []string
	updates map[string][]update.Update
}

func (t *lifecycleObservedTx) Get(ctx context.Context, rec dalrecord.Record) error {
	t.ops = append(t.ops, "get:"+rec.Key().String())
	return t.ReadwriteTransaction.Get(ctx, rec)
}

func (t *lifecycleObservedTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.ops = append(t.ops, "update:"+key.String())
	if t.updates == nil {
		t.updates = make(map[string][]update.Update)
	}
	t.updates[key.String()] = append(t.updates[key.String()], updates...)
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func TestRootSpaceLegacyEnrollmentIsMetadataOnlyAndReadBeforeWrite(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, f.space.Key, []update.Update{
			update.ByFieldName("lifecycleEpoch", ""),
		})
	}))
	before := f.reloadSpace(t)
	beforeUser := f.reloadUser(t)

	authority := NewRootSpaceLifecycleAuthority()
	var plan contract4spaceus.PreparedRootSpaceLegacyLifecycleEnrollment
	var observed *lifecycleObservedTx
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		observed = &lifecycleObservedTx{ReadwriteTransaction: tx}
		var err error
		plan, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, observed,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		require.Equal(t, []string{"get:" + f.space.Key.String()}, observed.ops, "prepare performs all reads")
		require.Empty(t, observed.updates, "prepare writes nothing")
		require.NoError(t, plan.Apply(ctx, observed))
		require.Equal(t, []string{"get:" + f.space.Key.String(), "update:" + f.space.Key.String()}, observed.ops,
			"apply performs only the metadata write after the read")
		return nil
	}))

	after := f.reloadSpace(t)
	afterUser := f.reloadUser(t)
	require.NotEmpty(t, after.Data.LifecycleEpoch)
	require.Equal(t, plan.Snapshot().LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, plan.Snapshot().Version, after.Data.Version)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.UserIDs, after.Data.UserIDs)
	require.Equal(t, before.Data.InviteGate, after.Data.InviteGate)
	require.Equal(t, beforeUser.Data.SpaceIDs, afterUser.Data.SpaceIDs)
	require.Equal(t, beforeUser.Data.Spaces[string(f.space.ID)].Roles, afterUser.Data.Spaces[string(f.space.ID)].Roles)

	require.Len(t, observed.updates, 1)
	var fields []string
	for _, u := range observed.updates[f.space.Key.String()] {
		fields = append(fields, u.FieldName())
	}
	require.ElementsMatch(t, []string{"lifecycleEpoch", "v", "timestamp", "updatedAt"}, fields)
	require.NotContains(t, fields, "status")
	require.NotContains(t, fields, "userIDs")
	require.NotContains(t, fields, "roles")

	// Apply is single-use.
	require.Error(t, plan.Apply(context.Background(), observed))
}

func TestRootSpaceLegacyEnrollmentOnePlanIsSharedAcrossCohortMembers(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)

	authority := NewRootSpaceLifecycleAuthority()
	var plan contract4spaceus.PreparedRootSpaceLegacyLifecycleEnrollment
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		plan, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		// The caller shares this one snapshot with every cohort member.
		shared := plan.Snapshot()
		for i := 0; i < 3; i++ {
			require.Equal(t, shared, plan.Snapshot())
		}
		return plan.Apply(ctx, tx)
	}))
	after := f.reloadSpace(t)
	require.Equal(t, plan.Snapshot().LifecycleEpoch, after.Data.LifecycleEpoch)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(after.Data.LifecycleEpoch))
}

func TestRootSpaceLegacyEnrollmentIsRetrySafeAndKeepsStoredEpoch(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusArchived, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)

	authority := NewRootSpaceLifecycleAuthority()
	var epoch string
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		epoch = plan.Snapshot().LifecycleEpoch
		return plan.Apply(ctx, tx)
	}))
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(epoch))

	beforeSecond := f.reloadSpace(t)
	observed := &lifecycleObservedTx{ReadwriteTransaction: nil}
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		observed = &lifecycleObservedTx{ReadwriteTransaction: tx}
		plan, err := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, observed,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		require.Equal(t, epoch, plan.Snapshot().LifecycleEpoch, "a later member of the same cohort reuses the root epoch")
		require.Equal(t, beforeSecond.Data.Version, plan.Snapshot().Version)
		require.NoError(t, plan.Apply(ctx, observed))
		require.Empty(t, observed.updates, "an existing valid epoch is a no-op")
		return nil
	}))
	after := f.reloadSpace(t)
	require.Equal(t, epoch, after.Data.LifecycleEpoch)
	require.Equal(t, beforeSecond.Data.Version, after.Data.Version)
}

func TestRootSpaceLegacyEnrollmentRollbackLeavesNoEpochAndRetryMintsFreshPlan(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)
	before := f.reloadSpace(t)

	authority := NewRootSpaceLifecycleAuthority()
	commitErr := errors.New("simulated enrollment commit failure")
	failingDB := failingLifecycleCommitDB{DB: f.db, err: commitErr}
	var failedEpoch string
	err := failingDB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, prepareErr := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, prepareErr)
		failedEpoch = plan.Snapshot().LifecycleEpoch
		return plan.Apply(ctx, tx)
	})
	require.ErrorIs(t, err, commitErr)

	afterRollback := f.reloadSpace(t)
	require.Empty(t, afterRollback.Data.LifecycleEpoch, "a failed enrollment transaction must not persist an epoch")
	require.Equal(t, before.Data.Version, afterRollback.Data.Version)
	require.Equal(t, before.Data.UpdatedAt, afterRollback.Data.UpdatedAt)

	var retryEpoch string
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, prepareErr := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, prepareErr)
		retryEpoch = plan.Snapshot().LifecycleEpoch
		require.NotEqual(t, failedEpoch, retryEpoch, "a retry must prepare a fresh plan, not reuse a rolled-back plan")
		return plan.Apply(ctx, tx)
	}))
	afterRetry := f.reloadSpace(t)
	require.Equal(t, retryEpoch, afterRetry.Data.LifecycleEpoch)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(afterRetry.Data.LifecycleEpoch))
}

func TestRootSpaceLegacyEnrollmentAfterMetadataLossCannotReviveAdmissionEpoch(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)
	authority := NewRootSpaceLifecycleAuthority()

	// Legacy root enrollment commits epoch E0.
	var e0 string
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		e0 = plan.Snapshot().LifecycleEpoch
		return plan.Apply(ctx, tx)
	}))

	// A native archive/restore rotates the epoch to E1 and then E2.
	archived, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	e1 := archived.LifecycleEpoch
	restored, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusActive,
	})
	require.NoError(t, err)
	e2 := restored.LifecycleEpoch
	require.NotEqual(t, e0, e1)
	require.NotEqual(t, e1, e2)
	require.NotEqual(t, e0, e2)

	beforeLoss := f.reloadSpace(t)
	beforeLossUser := f.reloadUser(t)
	oldAdmission := lifecycleAdmissionTuple{
		SpaceID: f.space.ID,
		Epoch:   e2,
		Version: beforeLoss.Data.Version,
	}

	// Bounded corruption fixture: remove ONLY lifecycle metadata.
	clearLifecycleEpoch(t, f.db, f.space.Key)
	afterLoss := f.reloadSpace(t)
	require.Empty(t, afterLoss.Data.LifecycleEpoch)
	require.Equal(t, beforeLoss.Data.Status, afterLoss.Data.Status)
	require.Equal(t, beforeLoss.Data.UserIDs, afterLoss.Data.UserIDs)

	// Re-enrollment commits a fresh E3 that cannot equal any earlier epoch.
	var e3 string
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, prepareErr := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, prepareErr)
		e3 = plan.Snapshot().LifecycleEpoch
		require.NotEqual(t, e0, e3)
		require.NotEqual(t, e1, e3)
		require.NotEqual(t, e2, e3)
		return plan.Apply(ctx, tx)
	}))
	require.Equal(t, e3, f.reloadSpace(t).Data.LifecycleEpoch)

	after := f.reloadSpace(t)
	afterUser := f.reloadUser(t)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(after.Data.LifecycleEpoch))
	require.Equal(t, beforeLoss.Data.Status, after.Data.Status)
	require.Equal(t, beforeLoss.Data.UserIDs, after.Data.UserIDs)
	require.Equal(t, beforeLossUser.Data.Spaces[string(f.space.ID)].Roles,
		afterUser.Data.Spaces[string(f.space.ID)].Roles)

	snapshot, err := authority.ReadRootSpaceLifecycleInSession(context.Background(), f.db, f.space.ID)
	require.NoError(t, err)
	currentAdmission := lifecycleAdmissionTuple{
		SpaceID: snapshot.SpaceID,
		Epoch:   snapshot.LifecycleEpoch,
		Version: snapshot.Version,
	}
	require.NotEqual(t, oldAdmission, currentAdmission, "an admission tuple built from a prior epoch stays invalid")
	require.NotEqual(t, oldAdmission.Epoch, currentAdmission.Epoch,
		"the revoked admission epoch itself must never match the re-enrolled root")
}

// lifecycleAdmissionTuple models the identity comparison a backend admission
// record would store; it must not compare equal after a lifecycle re-enrollment.
type lifecycleAdmissionTuple struct {
	SpaceID coretypes.SpaceID
	Epoch   string
	Version int
}

type failingLifecycleCommitDB struct {
	dal.DB
	err error
}

func (f failingLifecycleCommitDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := worker(ctx, tx); err != nil {
			return err
		}
		return f.err
	}, opts...)
}

func TestRootSpaceStatusTransitionRollsBackOnFailedTransaction(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	before := f.reloadSpace(t)
	commitErr := errors.New("simulated commit failure")
	failingDB := failingLifecycleCommitDB{DB: f.db, err: commitErr}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), failingDB), lifecycleActorID)

	_, err := NewRootSpaceLifecycleAuthority().TransitionRootSpaceStatus(ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.ErrorIs(t, err, commitErr)

	after := f.reloadSpace(t)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Version, after.Data.Version)
}

func newLifecycleCreationUser(t *testing.T) dbo4userus.UserEntry {
	t.Helper()
	data := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderUnknown,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Creator"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	data.CountryID = with.UnknownCountryID
	return dbo4userus.NewUserEntryWithDbo("creator", data)
}

func withLifecycleContributor(t *testing.T) {
	t.Helper()
	previous := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(previous) })
}

func TestRootSpaceCreationOverwritesForgedLifecycleMetadata(t *testing.T) {
	withLifecycleContributor(t)
	db := sneatcoretesting.NewMemoryDB()
	seed := dbo4spaceus.NewSpaceEntryWithDbo("seed", newValidSpaceDbo([]string{"creator"}))
	user := newUserForRename("creator", seed, const4contactus.SpaceMemberRoleOwner)
	insertRenameFixtures(t, db, user.Record)

	ctx := context.Background()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params := &CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
		params.Space.Data = &dbo4spaceus.SpaceDbo{LifecycleEpoch: "forged-client-epoch"}
		require.NoError(t, CreateSpaceTxWorker(ctx, tx, time.Now(), dto4spaceus.CreateSpaceRequest{
			Type: coretypes.SpaceTypeGroup, Title: "Forged", RequestID: "forged-create",
		}, params))
		require.NotEqual(t, "forged-client-epoch", params.Space.Data.LifecycleEpoch)
		require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(params.Space.Data.LifecycleEpoch))
		return nil
	}))
}

func TestRecreatedRootSpaceMintsFreshLifecycleEpoch(t *testing.T) {
	withLifecycleContributor(t)
	db := sneatcoretesting.NewMemoryDB()
	user := newLifecycleCreationUser(t)
	insertRenameFixtures(t, db, user.Record)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), user.ID)
	request := dto4spaceus.CreateSpaceRequest{
		Type: coretypes.SpaceTypeGroup, Title: "Recreated root", RequestID: "recreate-root",
	}

	first, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.True(t, first.Created)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(first.Space.Data.LifecycleEpoch))

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, first.Space.Key)
	}))

	second, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.True(t, second.Created)
	require.Equal(t, first.Space.ID, second.Space.ID)
	require.NotEqual(t, first.Space.Data.LifecycleEpoch, second.Space.Data.LifecycleEpoch)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(second.Space.Data.LifecycleEpoch))
}

func TestRootSpaceStatusTransitionReturnsTypedSnapshot(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	got, err := NewRootSpaceLifecycleAuthority().TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.NoError(t, err)
	require.Equal(t, f.space.ID, got.SpaceID)
	require.Equal(t, coretypes.SpaceTypeGroup, got.SpaceType)
	require.Equal(t, dbmodels.StatusArchived, got.Status)
	require.NoError(t, got.Validate())
	assert.NotEmpty(t, got.LifecycleEpoch)
}
