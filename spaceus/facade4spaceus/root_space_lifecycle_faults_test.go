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
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type lifecycleFaultDB struct {
	dal.DB
	wrap func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
}

func (f lifecycleFaultDB) RunReadwriteTransaction(
	ctx context.Context,
	worker dal.RWTxWorker,
	opts ...dal.TransactionOption,
) error {
	return f.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, f.wrap(tx))
	}, opts...)
}

type lifecycleFaultTx struct {
	dal.ReadwriteTransaction
	getErr    error
	updateErr error
}

// lifecycleInvalidCall models an intentionally invalid lifecycle invocation whose
// caller-supplied inputs are absent. The zero value keeps Context and Tx nil so the
// fail-closed guards for a missing context and a missing transaction are exercised
// explicitly instead of by passing a nil literal at the call site.
type lifecycleInvalidCall struct {
	Context context.Context
	Tx      dal.ReadwriteTransaction
}

func (t lifecycleFaultTx) Get(ctx context.Context, rec dalrecord.Record) error {
	if t.getErr != nil {
		return t.getErr
	}
	return t.ReadwriteTransaction.Get(ctx, rec)
}

func (t lifecycleFaultTx) Update(
	ctx context.Context,
	key *dalrecord.Key,
	updates []update.Update,
	preconditions ...dal.Precondition,
) error {
	if t.updateErr != nil {
		return t.updateErr
	}
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func TestRootSpaceLifecycleReadRejectsUnavailableRequests(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	authority := NewRootSpaceLifecycleAuthority()

	var nilAuthority *RootSpaceLifecycleAuthority
	_, err := nilAuthority.ReadRootSpaceLifecycleInSession(context.Background(), f.db, f.space.ID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	_, err = authority.ReadRootSpaceLifecycleInSession(context.Background(), nil, f.space.ID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	// Caller supplied no context: the fail-closed guard must still reject the read.
	noContext := lifecycleInvalidCall{}
	_, err = authority.ReadRootSpaceLifecycleInSession(noContext.Context, f.db, f.space.ID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	_, err = authority.ReadRootSpaceLifecycleInSession(context.Background(), f.db, "missing_space")
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)
}

func TestRootSpaceStatusTransitionRejectsUnconfiguredAuthorityAndMissingUser(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	request := contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	}

	var nilAuthority *RootSpaceLifecycleAuthority
	_, err := nilAuthority.TransitionRootSpaceStatus(f.ctx, request)
	require.Error(t, err)

	_, err = (&RootSpaceLifecycleAuthority{}).TransitionRootSpaceStatus(f.ctx, request)
	require.ErrorContains(t, err, "not configured")

	_, err = NewRootSpaceLifecycleAuthority().TransitionRootSpaceStatus(nil, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestRootSpaceStatusTransitionFailsWhenMintingIsUnavailableOrInvalid(t *testing.T) {
	mintErr := errors.New("simulated entropy failure")
	for _, tt := range []struct {
		name string
		mint func(string) (string, error)
		want string
	}{
		{
			name: "entropy_failure",
			mint: func(string) (string, error) { return "", mintErr },
			want: "failed to mint",
		},
		{
			name: "invalid_minted_epoch",
			mint: func(string) (string, error) { return "not-an-epoch", nil },
			want: "lowercase hexadecimal",
		},
		{
			name: "epoch_did_not_rotate",
			mint: func(current string) (string, error) { return current, nil },
			want: "did not rotate",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
			before := f.reloadSpace(t)
			authority := NewRootSpaceLifecycleAuthority()
			authority.newEpoch = func() (string, error) { return tt.mint(before.Data.LifecycleEpoch) }

			_, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
				SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
			})
			require.ErrorContains(t, err, tt.want)
			after := f.reloadSpace(t)
			require.Equal(t, before.Data.Status, after.Data.Status)
			require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
			require.Equal(t, before.Data.Version, after.Data.Version)
		})
	}
}

func TestRootSpaceStatusTransitionRejectsInvalidMutationBeforeWrite(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	before := f.reloadSpace(t)
	authority := NewRootSpaceLifecycleAuthority()
	authority.now = func() time.Time { return time.Time{} }

	_, err := authority.TransitionRootSpaceStatus(f.ctx, contract4spaceus.RootSpaceStatusTransitionRequest{
		SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived,
	})
	require.ErrorContains(t, err, "invalid before lifecycle transition")
	after := f.reloadSpace(t)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Version, after.Data.Version)
}

func TestRootSpaceStatusTransitionWrapsUpdateFailure(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	before := f.reloadSpace(t)
	updateErr := errors.New("simulated transition update failure")
	db := lifecycleFaultDB{DB: f.db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return lifecycleFaultTx{ReadwriteTransaction: tx, updateErr: updateErr}
	}}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), lifecycleActorID)

	_, err := NewRootSpaceLifecycleAuthority().TransitionRootSpaceStatus(ctx,
		contract4spaceus.RootSpaceStatusTransitionRequest{SpaceID: f.space.ID, TargetStatus: dbmodels.StatusArchived})
	require.ErrorIs(t, err, updateErr)
	after := f.reloadSpace(t)
	require.Equal(t, before.Data.Status, after.Data.Status)
	require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
}

func TestRootSpaceLegacyEnrollmentRejectsUnconfiguredAuthorityAndMissingTransaction(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	request := contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID}

	var nilAuthority *RootSpaceLifecycleAuthority
	_, err := nilAuthority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(context.Background(), nil, request)
	require.ErrorContains(t, err, "not configured")

	_, err = (&RootSpaceLifecycleAuthority{}).PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(context.Background(), nil, request)
	require.ErrorContains(t, err, "not configured")

	authority := NewRootSpaceLifecycleAuthority()
	_, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(context.Background(), nil, request)
	require.ErrorContains(t, err, "transaction is required")

	// Caller supplied neither a context nor a transaction: the transaction guard
	// must reject the enrollment before any context-dependent work happens.
	noInputs := lifecycleInvalidCall{}
	_, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(noInputs.Context, noInputs.Tx, request)
	require.ErrorContains(t, err, "transaction is required")

	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, invalidErr := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{})
		require.Error(t, invalidErr)

		_, missingErr := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: "missing_space"})
		require.ErrorIs(t, missingErr, contract4spaceus.ErrRootSpaceLifecycleUnavailable)
		return nil
	}))
}

func TestRootSpaceLegacyEnrollmentFailsWhenMintingIsUnavailableOrInvalid(t *testing.T) {
	mintErr := errors.New("simulated entropy failure")
	for _, tt := range []struct {
		name string
		mint func() (string, error)
		want string
	}{
		{
			name: "entropy_failure",
			mint: func() (string, error) { return "", mintErr },
			want: "failed to mint",
		},
		{
			name: "invalid_minted_epoch",
			mint: func() (string, error) { return "not-an-epoch", nil },
			want: "lowercase hexadecimal",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
			clearLifecycleEpoch(t, f.db, f.space.Key)
			before := f.reloadSpace(t)
			authority := NewRootSpaceLifecycleAuthority()
			authority.newEpoch = tt.mint

			require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				_, err := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
					contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
				require.ErrorContains(t, err, tt.want)
				return nil
			}))
			after := f.reloadSpace(t)
			require.Empty(t, after.Data.LifecycleEpoch)
			require.Equal(t, before.Data.Version, after.Data.Version)
		})
	}
}

func TestRootSpaceLegacyEnrollmentApplyRejectsInvalidPlanAndWrongTransaction(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)
	authority := NewRootSpaceLifecycleAuthority()

	var nilPlan *preparedRootSpaceLegacyLifecycleEnrollment
	require.Empty(t, nilPlan.Snapshot())
	require.ErrorContains(t, nilPlan.Apply(context.Background(), nil), "is invalid")

	var plan contract4spaceus.PreparedRootSpaceLegacyLifecycleEnrollment
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		plan, err = authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		return err
	}))

	var applyErr error
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		applyErr = plan.Apply(ctx, tx)
		return nil
	}))
	require.ErrorContains(t, applyErr, "must be applied to the transaction")
	require.Empty(t, f.reloadSpace(t).Data.LifecycleEpoch)
}

func TestRootSpaceLegacyEnrollmentApplyRejectsCorruptPreparedSpace(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)
	authority := NewRootSpaceLifecycleAuthority()

	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, err)
		prepared := plan.(*preparedRootSpaceLegacyLifecycleEnrollment)
		prepared.space.Data.Type = ""
		require.ErrorContains(t, plan.Apply(ctx, tx), "invalid before lifecycle enrollment")
		return nil
	}))
	require.Empty(t, f.reloadSpace(t).Data.LifecycleEpoch)
}

func TestRootSpaceLegacyEnrollmentApplyWrapsUpdateFailure(t *testing.T) {
	f := newLifecycleFixture(t, dbmodels.StatusActive, const4contactus.SpaceMemberRoleOwner)
	clearLifecycleEpoch(t, f.db, f.space.Key)
	before := f.reloadSpace(t)
	updateErr := errors.New("simulated enrollment update failure")
	db := lifecycleFaultDB{DB: f.db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return lifecycleFaultTx{ReadwriteTransaction: tx, updateErr: updateErr}
	}}

	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, prepareErr := NewRootSpaceLifecycleAuthority().PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(ctx, tx,
			contract4spaceus.RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: f.space.ID})
		require.NoError(t, prepareErr)
		return plan.Apply(ctx, tx)
	})
	require.ErrorIs(t, err, updateErr)
	after := f.reloadSpace(t)
	require.Empty(t, after.Data.LifecycleEpoch)
	require.Equal(t, before.Data.Version, after.Data.Version)
}

func TestRootSpaceLifecycleSnapshotFromSpaceRejectsMissingAndInvalidEvidence(t *testing.T) {
	missing := dbo4spaceus.NewSpaceEntry("missing_space")
	missing.Record.SetError(dal.NewErrNotFoundByKey(missing.Key, nil))
	_, err := rootSpaceLifecycleSnapshotFromSpace(missing)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)

	invalidID := dbo4spaceus.NewSpaceEntryWithDbo("valid_space", newValidSpaceDbo([]string{"user"}))
	epoch, epochErr := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, epochErr)
	invalidID.Data.LifecycleEpoch = epoch
	invalidID.ID = "bad id!"
	_, err = rootSpaceLifecycleSnapshotFromSpace(invalidID)
	require.ErrorIs(t, err, contract4spaceus.ErrRootSpaceLifecycleUnavailable)
}

func TestCreateSpacePropagatesCreationAuthorityGateReadFailure(t *testing.T) {
	withLifecycleContributor(t)
	db := sneatcoretesting.NewMemoryDB()
	user := newLifecycleCreationUser(t)
	insertRenameFixtures(t, db, user.Record)
	getErr := errors.New("simulated principal claim read failure")
	faultDB := lifecycleFaultDB{DB: db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return lifecycleFaultTx{ReadwriteTransaction: tx, getErr: getErr}
	}}

	err := faultDB.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params := &CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
		return CreateSpaceTxWorker(ctx, tx, time.Now(), dto4spaceus.CreateSpaceRequest{
			Type: coretypes.SpaceTypeGroup, Title: "Gate failure", RequestID: "gate-failure",
		}, params)
	})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestCreateSpaceFailsAtomicallyWhenLifecycleEpochMintingFails(t *testing.T) {
	withLifecycleContributor(t)
	db := sneatcoretesting.NewMemoryDB()
	user := newLifecycleCreationUser(t)
	insertRenameFixtures(t, db, user.Record)
	beforeSpaceIDs := append([]string(nil), user.Data.SpaceIDs...)

	previous := newSpaceLifecycleEpoch
	t.Cleanup(func() { newSpaceLifecycleEpoch = previous })
	mintErr := errors.New("simulated creation entropy failure")
	newSpaceLifecycleEpoch = func() (string, error) { return "", mintErr }

	var params *CreateSpaceParams
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params = &CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
		return CreateSpaceTxWorker(ctx, tx, time.Now(), dto4spaceus.CreateSpaceRequest{
			Type: coretypes.SpaceTypeGroup, Title: "Mint failure", RequestID: "mint-failure",
		}, params)
	})
	require.ErrorIs(t, err, mintErr)
	require.Nil(t, params.Space.Data, "no Space data is built when minting fails")

	persisted := dbo4userus.NewUserEntry(user.ID)
	require.NoError(t, db.Get(context.Background(), persisted.Record))
	require.Equal(t, beforeSpaceIDs, persisted.Data.SpaceIDs)
}
