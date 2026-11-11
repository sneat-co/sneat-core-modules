// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

func setupGatedWriteTestContext(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntry(userID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Test", LastName: "User"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.app", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		}))

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	return ctx, db
}

func seedSpaceWithGate(t *testing.T, db dal.DB, id string, title string, spaceType coretypes.SpaceType, gate string, userIDs []string) {
	t.Helper()
	seedSpace(t, db, id, title, spaceType, "", userIDs)
	if gate != "" {
		space := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(id))
		require.NoError(t, db.Get(context.Background(), space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, space.Record)
		}))
	}
}

func TestGatedWrite_AddMetric(t *testing.T) {
	userID := "user-metric-tester"
	ctx, db := setupGatedWriteTestContext(t, userID)

	metric := dbo4spaceus.SpaceMetric{
		Title: "Test Metric",
		Type:  "int",
		Mode:  "space",
	}

	t.Run("ungated space: add metric succeeds", func(t *testing.T) {
		spID := coretypes.SpaceID("spungatedmetric")
		seedSpaceWithGate(t, db, string(spID), "Ungated Space", coretypes.SpaceTypeGroup, "", []string{userID})

		err := AddMetric(ctx, AddSpaceMetricRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metric:       metric,
		})
		require.NoError(t, err)

		space := dbo4spaceus.NewSpaceEntry(spID)
		require.NoError(t, db.Get(ctx, space.Record))
		assert.Len(t, space.Data.Metrics, 1)
	})

	t.Run("non-opted-in gate (DataTug): add metric succeeds (legacy compatible)", func(t *testing.T) {
		spID := coretypes.SpaceID("spdatatugmetric")
		seedSpaceWithGate(t, db, string(spID), "DataTug Project", coretypes.SpaceTypeGroup, "datatug.project_join", []string{userID})

		err := AddMetric(ctx, AddSpaceMetricRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metric:       metric,
		})
		require.NoError(t, err)

		space := dbo4spaceus.NewSpaceEntry(spID)
		require.NoError(t, db.Get(ctx, space.Record))
		assert.Len(t, space.Data.Metrics, 1)
	})

	t.Run("opted-in gate: add metric without authorizer is denied (M2)", func(t *testing.T) {
		gate := "test.gated.addmetric"
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), userID)
		spID := coretypes.SpaceID("spcmmetricdenied")
		seedSpaceWithGate(t, db, string(spID), "Gated Group", coretypes.SpaceTypeGroup, gate, []string{userID})

		err := AddMetric(ctxGated, AddSpaceMetricRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metric:       metric,
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})

	t.Run("opted-in gate: GateOwner alone does NOT grant mutation permission (M2)", func(t *testing.T) {
		gate := "test.gated.addmetric.owner"
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), userID)
		spID := coretypes.SpaceID("spcmmetricownerdenied")
		seedSpaceWithGate(t, db, string(spID), "Gated Group", coretypes.SpaceTypeGroup, gate, []string{userID})

		ctxWithOwner := facade.NewContextWithUserID(WithTrustedGateOwner(ctxGated, gate, "commitius", userID, "op-1", false), userID)
		err := AddMetric(ctxWithOwner, AddSpaceMetricRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metric:       metric,
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})

	t.Run("opted-in gate: explicit authorizer allows add metric", func(t *testing.T) {
		gate := "test.gated.addmetric.allowed"
		authorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionAddMetric {
				return nil
			}
			return contract4spaceus.ErrGatedWriteDenied
		})
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, authorizer), userID)
		spID := coretypes.SpaceID("spcmmetricallowed")
		seedSpaceWithGate(t, db, string(spID), "Gated Group", coretypes.SpaceTypeGroup, gate, []string{userID})

		err := AddMetric(ctxGated, AddSpaceMetricRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metric:       metric,
		})
		require.NoError(t, err)

		space := dbo4spaceus.NewSpaceEntry(spID)
		require.NoError(t, db.Get(ctx, space.Record))
		assert.Len(t, space.Data.Metrics, 1)
	})
}

func TestGatedWrite_RemoveMetrics(t *testing.T) {
	userID := "user-metric-remover"
	ctx, db := setupGatedWriteTestContext(t, userID)

	seedWithMetric := func(spID coretypes.SpaceID, gate string) {
		seedSpaceWithGate(t, db, string(spID), "Space With Metrics", coretypes.SpaceTypeGroup, gate, []string{userID})
		space := dbo4spaceus.NewSpaceEntry(spID)
		require.NoError(t, db.Get(ctx, space.Record))
		space.Data.Metrics = []*dbo4spaceus.SpaceMetric{
			{ID: "m1", Title: "Metric 1", Type: "int"},
		}
		require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))
	}

	t.Run("ungated space: remove metric succeeds", func(t *testing.T) {
		spID := coretypes.SpaceID("spungatedrem")
		seedWithMetric(spID, "")

		err := RemoveMetrics(ctx, dto4spaceus.SpaceMetricsRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metrics:      []string{"m1"},
		})
		require.NoError(t, err)

		space := dbo4spaceus.NewSpaceEntry(spID)
		require.NoError(t, db.Get(ctx, space.Record))
		assert.Empty(t, space.Data.Metrics)
	})

	t.Run("non-opted-in gate: remove metric succeeds", func(t *testing.T) {
		spID := coretypes.SpaceID("spdatatugrem")
		seedWithMetric(spID, "datatug.project_join")

		err := RemoveMetrics(ctx, dto4spaceus.SpaceMetricsRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metrics:      []string{"m1"},
		})
		require.NoError(t, err)
	})

	t.Run("opted-in gate: remove metric without authorizer is denied (M2)", func(t *testing.T) {
		gate := "test.gated.remmetric"
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), userID)
		spID := coretypes.SpaceID("spcmremdenied")
		seedWithMetric(spID, gate)

		err := RemoveMetrics(ctxGated, dto4spaceus.SpaceMetricsRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metrics:      []string{"m1"},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})

	t.Run("opted-in gate: GateOwner alone does NOT grant remove permission (M2)", func(t *testing.T) {
		gate := "test.gated.remmetric.owner"
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), userID)
		spID := coretypes.SpaceID("spcmremownerdenied")
		seedWithMetric(spID, gate)

		ctxWithOwner := facade.NewContextWithUserID(WithTrustedGateOwner(ctxGated, gate, "commitius", userID, "op-1", false), userID)
		err := RemoveMetrics(ctxWithOwner, dto4spaceus.SpaceMetricsRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metrics:      []string{"m1"},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})

	t.Run("opted-in gate: explicit authorizer allows remove metrics", func(t *testing.T) {
		gate := "test.gated.remmetric.allowed"
		authorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionRemoveMetrics {
				return nil
			}
			return contract4spaceus.ErrGatedWriteDenied
		})
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, authorizer), userID)
		spID := coretypes.SpaceID("spcmremallowed")
		seedWithMetric(spID, gate)

		err := RemoveMetrics(ctxGated, dto4spaceus.SpaceMetricsRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			Metrics:      []string{"m1"},
		})
		require.NoError(t, err)
	})

	t.Run("facade forwarding functions", func(t *testing.T) {
		const fGate = "test.facade.forwarder.gate"
		dummyAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
			return nil
		})
		require.NoError(t, OptInGateWritePolicy(fGate, dummyAuth))
		assert.True(t, IsGateOptedIn(fGate))
		gotAuth, ok := GetGatedWriteAuthorizer(fGate)
		assert.True(t, ok)
		assert.NotNil(t, gotAuth)

		ctxAuth := WithGatedWriteAuthorizer(context.Background(), dummyAuth)
		extracted, hasAuth := GatedWriteAuthorizerFromContext(ctxAuth)
		assert.True(t, hasAuth)
		assert.NotNil(t, extracted)

		ctxGate := WithOptedInGate(context.Background(), "ctx.opted.gate", dummyAuth)
		assert.NotNil(t, ctxGate)

		require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			err := CheckGatedWrite(ctxAuth, tx, GatedWriteParams{
				SpaceID: "sp1",
				Gate:    fGate,
				Action:  WriteActionAddMetric,
			})
			assert.NoError(t, err)

			err = CheckSpaceGatedWrite(ctxAuth, tx, "sp1", fGate, WriteActionAddMetric, userID, nil)
			assert.NoError(t, err)
			return nil
		}))
	})
}

func TestGatedWrite_ProcessRegisteredDenyOverridesContextAllow_PublicMetricMutation(t *testing.T) {
	userID := "user-metric-proc-deny"
	ctx, db := setupGatedWriteTestContext(t, userID)

	denyGate := "test.process.reg.deny.metric"
	require.NoError(t, OptInGateWritePolicy(denyGate, GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
			return contract4spaceus.ErrGatedWriteDenied
		},
	)))

	spID := coretypes.SpaceID("spmetricprocdeny")
	seedSpaceWithGate(t, db, string(spID), "Process Deny Space", coretypes.SpaceTypeGroup, denyGate, []string{userID})

	// Pre-seed an existing metric in space
	space := dbo4spaceus.NewSpaceEntry(spID)
	require.NoError(t, db.Get(ctx, space.Record))
	space.Data.Metrics = []*dbo4spaceus.SpaceMetric{
		{ID: "initial_metric", Title: "Initial Metric", Type: "int", Mode: "space"},
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, space.Record)
	}))

	allowAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil // attempt to allow
	})

	// Attempt Route A: WithGatedWriteAuthorizer(allow)
	ctxRouteA := facade.NewContextWithUserID(WithGatedWriteAuthorizer(ctx, allowAuth), userID)

	// Attempt Route B: WithOptedInGate(allow)
	ctxRouteB := facade.NewContextWithUserID(WithOptedInGate(ctx, denyGate, allowAuth), userID)

	// Attempt Route C: BOTH WithGatedWriteAuthorizer AND WithOptedInGate
	ctxRouteBoth := facade.NewContextWithUserID(WithGatedWriteAuthorizer(WithOptedInGate(ctx, denyGate, allowAuth), allowAuth), userID)

	newMetric := dbo4spaceus.SpaceMetric{Title: "New Metric", Type: "int", Mode: "space"}

	// 1. AddMetric fails on Route A, Route B, and Route Both
	errA := AddMetric(ctxRouteA, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metric:       newMetric,
	})
	require.ErrorIs(t, errA, contract4spaceus.ErrGatedWriteDenied)

	errB := AddMetric(ctxRouteB, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metric:       newMetric,
	})
	require.ErrorIs(t, errB, contract4spaceus.ErrGatedWriteDenied)

	errBoth := AddMetric(ctxRouteBoth, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metric:       newMetric,
	})
	require.ErrorIs(t, errBoth, contract4spaceus.ErrGatedWriteDenied)

	// Readback: persisted metrics UNCHANGED
	require.NoError(t, db.Get(ctx, space.Record))
	require.Len(t, space.Data.Metrics, 1)
	assert.Equal(t, "initial_metric", space.Data.Metrics[0].ID)

	// 2. RemoveMetrics fails on Route A, Route B, and Route Both
	errRemA := RemoveMetrics(ctxRouteA, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metrics:      []string{"initial_metric"},
	})
	require.ErrorIs(t, errRemA, contract4spaceus.ErrGatedWriteDenied)

	errRemB := RemoveMetrics(ctxRouteB, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metrics:      []string{"initial_metric"},
	})
	require.ErrorIs(t, errRemB, contract4spaceus.ErrGatedWriteDenied)

	errRemBoth := RemoveMetrics(ctxRouteBoth, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
		Metrics:      []string{"initial_metric"},
	})
	require.ErrorIs(t, errRemBoth, contract4spaceus.ErrGatedWriteDenied)

	// Readback: persisted metrics STILL UNCHANGED
	require.NoError(t, db.Get(ctx, space.Record))
	require.Len(t, space.Data.Metrics, 1)
	assert.Equal(t, "initial_metric", space.Data.Metrics[0].ID)
}
