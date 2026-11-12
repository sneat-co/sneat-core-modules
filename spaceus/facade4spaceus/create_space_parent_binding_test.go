// Copyright 2026 Sneat.app
package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

const stagedParentID coretypes.SpaceID = "staged_parent"
const stagedCreatorID = "staged_system_creator"

func stagedChildContext(t *testing.T) (facade.ContextWithUser, dal.DB, *mockContributor) {
	t.Helper()
	ctx, db := setupGateOwnerTestContext(t, stagedCreatorID)
	seedSpace(t, db, string(stagedParentID), "Staged parent", coretypes.SpaceTypeCompany, "", []string{stagedCreatorID})
	seedParentModules(t, ctx, stagedParentID, []string{"contactus", "module_a"})
	contributor := &mockContributor{}
	RegisterContactusSpaceContributor(contributor)
	owner := c.TrustedGateOwner{GateValue: "stagedtest.private", ModuleValue: "stagedtest", CreatorUserIDValue: stagedCreatorID, OperationIDValue: "staged-child-operation", ParentSpaceIDValue: string(stagedParentID), SystemCreator: true}
	scoped := c.WithOptedInGate(c.WithGateOwner(ctx, owner), owner.Gate(), c.GatedWriteAuthorizerFunc(func(_ context.Context, _ dal.ReadSession, p c.GatedWriteParams) error {
		if p.Action != c.WriteActionCreateChildSpace || p.SpaceID != stagedParentID || p.ActorUserID != stagedCreatorID {
			return c.ErrGatedWriteDenied
		}
		return nil
	}))
	return facade.NewContextWithUserID(scoped, stagedCreatorID), db, contributor
}
func stageAndApplyChild(t *testing.T, ctx facade.ContextWithUser, db dal.DB, request dto4spaceus.CreateSpaceRequest, abort error) (CreateSpaceParams, error) {
	t.Helper()
	var result CreateSpaceParams
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(stagedCreatorID)
		if e := tx.Get(ctx, user.Record); e != nil {
			return e
		}
		result = CreateSpaceParams{User: user, Changes: new(record.Changes)}
		// This is the PUBLIC staged worker used by owning participant composition.
		if e := CreateSpaceTxWorker(ctx, tx, time.Now().UTC().Truncate(time.Microsecond), request, &result); e != nil {
			return e
		}
		require.Equal(t, string(stagedParentID), result.Space.Data.ParentSpaceID, "parent binding must exist before any staged records are applied")
		require.Equal(t, []string{"contactus", "module_a"}, result.Space.Data.Modules)
		require.Empty(t, result.UserUpdates, "system creator must not gain personal indexes")
		if e := dal.ApplyChanges(ctx, tx, result.Changes); e != nil {
			return e
		}
		return abort
	})
	return result, err
}
func TestStagedCreateSpaceBindsIntendedParentBeforeApply(t *testing.T) {
	for _, kind := range []coretypes.SpaceType{coretypes.SpaceTypeGroup, coretypes.SpaceTypeTeam} {
		t.Run(string(kind), func(t *testing.T) {
			ctx, db, contributor := stagedChildContext(t)
			request := dto4spaceus.CreateSpaceRequest{Type: kind, Title: "Native staged child", RequestID: "staged-child-request"}
			created, e := stageAndApplyChild(t, ctx, db, request, nil)
			require.NoError(t, e)
			require.True(t, created.Created)
			require.True(t, contributor.called)
			saved := dbo4spaceus.NewSpaceEntry(created.Space.ID)
			require.NoError(t, db.Get(ctx, saved.Record))
			require.Equal(t, string(stagedParentID), saved.Data.ParentSpaceID)
			require.Equal(t, []string{"contactus", "module_a"}, saved.Data.Modules)
			replay, e := stageAndApplyChild(t, ctx, db, request, nil)
			require.NoError(t, e)
			require.False(t, replay.Created)
			require.Equal(t, created.Space.ID, replay.Space.ID)
			require.Equal(t, created.Space.Data.LineageID, replay.Space.Data.LineageID)
			if kind == coretypes.SpaceTypeTeam {
				// Existing generic phase2 must be an idempotent link when phase1 already
				// committed the exact same parent/module configuration.
				response, e := CreateChildSpace(ctx, dto4spaceus.CreateChildSpaceRequest{SpaceID: stagedParentID, Title: request.Title, RequestID: request.RequestID})
				require.NoError(t, e)
				require.Equal(t, created.Space.ID, response.Space.ID)
				// A legacy partially linked receipt can still finish its original link.
				require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, saved.Record.Key(), []update.Update{update.ByFieldName("parentSpaceID", "")})
				}))
				response, e = CreateChildSpace(ctx, dto4spaceus.CreateChildSpaceRequest{SpaceID: stagedParentID, Title: request.Title, RequestID: request.RequestID})
				require.NoError(t, e)
				require.Equal(t, created.Space.ID, response.Space.ID)
			}
		})
	}
}
func TestStagedCreateSpaceParentBindingRollbackAndConflict(t *testing.T) {
	ctx, db, _ := stagedChildContext(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Rollback child", RequestID: "staged-rollback-request"}
	failure := errors.New("participant failed after applying prepared records")
	pending, e := stageAndApplyChild(t, ctx, db, request, failure)
	require.ErrorIs(t, e, failure)
	missing := dbo4spaceus.NewSpaceEntry(pending.Space.ID)
	require.True(t, record.IsNotFound(db.Get(ctx, missing.Record)))
	created, e := stageAndApplyChild(t, ctx, db, request, nil)
	require.NoError(t, e)
	require.True(t, created.Created)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, created.Space.Record.Key(), []update.Update{update.ByFieldName("parentSpaceID", "foreign_parent")})
	}))
	// Receipt identity alone cannot bless a conflicting current native parent.
	_, e = stageAndApplyChild(t, ctx, db, request, nil)
	require.ErrorIs(t, e, c.ErrMismatchedParent)
	changed := facade.NewContextWithUserID(c.WithIntendedParentSpaceID(ctx, "foreign_parent"), stagedCreatorID)
	_, e = CreateSpace(changed, request)
	require.ErrorIs(t, e, c.ErrMismatchedParent)
}
func TestStagedCreateSpaceParentlessCompatibility(t *testing.T) {
	ctx, db := setupGateOwnerTestContext(t, stagedCreatorID)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Ordinary parentless", RequestID: "parentless-compatible"}
	created, e := CreateSpace(ctx, request)
	require.NoError(t, e)
	require.Empty(t, created.Space.Data.ParentSpaceID)
	require.Empty(t, created.Space.Data.Modules)
	replay, e := CreateSpace(ctx, request)
	require.NoError(t, e)
	require.Equal(t, created.Space.ID, replay.Space.ID)
	user := dbo4userus.NewUserEntry(stagedCreatorID)
	require.NoError(t, db.Get(ctx, user.Record))
	require.NotNil(t, user.Data.GetUserSpaceInfoByID(created.Space.ID), "ordinary behavior remains unchanged")
}
