// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatedWritePolicyContextTransport(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "nil context", ctx: nil},
		{name: "empty background context", ctx: context.Background()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth, ok := GatedWriteAuthorizerFromContext(tt.ctx)
			assert.False(t, ok)
			assert.Nil(t, auth)
		})
	}

	authorizer := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil
	})
	ctx := WithGatedWriteAuthorizer(context.Background(), authorizer)
	extracted, ok := GatedWriteAuthorizerFromContext(ctx)
	require.True(t, ok)
	assert.NotNil(t, extracted)

	// CheckGatedWrite with empty gate returns nil without error
	assert.NoError(t, CheckGatedWrite(context.Background(), sneatcoretesting.NewMemoryDB(), GatedWriteParams{Gate: ""}))

	// nil pointer
	var nilFunc GatedWriteAuthorizerFunc
	nilCtx := WithGatedWriteAuthorizer(context.Background(), nilFunc)
	extNil, okNil := GatedWriteAuthorizerFromContext(nilCtx)
	assert.False(t, okNil)
	assert.Nil(t, extNil)
}

func TestGatedWritePolicyOptInRegistry(t *testing.T) {
	// Empty gate validation
	assert.Error(t, OptInGateWritePolicy("", nil))
	assert.False(t, IsGateOptedIn(""))

	gate := "test.unique.gate.registry"
	assert.False(t, IsGateOptedIn(gate))
	auth, ok := GetGatedWriteAuthorizer(gate)
	assert.False(t, ok)
	assert.Nil(t, auth)

	// Register gate
	customErr := errors.New("custom authorizer rejection")
	customAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		if params.Action == WriteActionCreateChildSpace {
			return nil
		}
		return customErr
	})

	err := OptInGateWritePolicy(gate, customAuth)
	require.NoError(t, err)
	assert.True(t, IsGateOptedIn(gate))

	auth, ok = GetGatedWriteAuthorizer(gate)
	require.True(t, ok)
	require.NotNil(t, auth)

	// Conflicting registration must refuse (M3)
	conflictingAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil
	})
	err = OptInGateWritePolicy(gate, conflictingAuth)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting registration")

	// Empty gate queries
	assert.False(t, IsGateOptedIn(""))
	emptyAuth, hasEmpty := GetGatedWriteAuthorizer("")
	assert.False(t, hasEmpty)
	assert.Nil(t, emptyAuth)

	// Context with opted in gate: nil ctx and chained
	var nilCtx context.Context
	ctx1 := WithOptedInGate(nilCtx, "gate1", nil)
	ctx2 := WithOptedInGate(ctx1, "gate2", customAuth)
	require.NotNil(t, ctx2)
}

func TestCheckGatedWrite(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	// 1. Ungated space: always allowed (legacy behavior)
	assert.NoError(t, CheckGatedWrite(ctx, nil, GatedWriteParams{
		SpaceID: "sp-ungated",
		Gate:    "",
		Action:  WriteActionAddMetric,
	}))

	// 2. Non-opted-in gate (e.g. DataTug): allowed as compatible legacy behavior
	assert.NoError(t, CheckGatedWrite(ctx, nil, GatedWriteParams{
		SpaceID: "sp-datatug",
		Gate:    "datatug.project_join",
		Action:  WriteActionAddMetric,
	}))

	// 3. Opted-in gate without transaction: returns error (M4: live tx required)
	ctxGated := WithOptedInGate(ctx, "test.gated", nil)
	err := CheckGatedWrite(ctxGated, nil, GatedWriteParams{
		SpaceID: "sp-cm",
		Gate:    "test.gated",
		Action:  WriteActionAddMetric,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrGatedWriteDenied)
	assert.Contains(t, err.Error(), "transaction required")

	// Run within transaction for protected checks
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		// 4. Opted-in gate: undeclared write is denied by default (M2)
		err := CheckGatedWrite(ctxGated, tx, GatedWriteParams{
			SpaceID: "sp-cm",
			Gate:    "test.gated",
			Action:  "",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrUndeclaredGatedWrite)

		// 5. Opted-in gate: generic self-leave is forbidden (no self-leave bypass)
		err = CheckGatedWrite(ctxGated, tx, GatedWriteParams{
			SpaceID:      "sp-cm",
			Gate:         "test.gated",
			Action:       WriteActionLeaveSpace,
			ActorUserID:  "user-1",
			TargetUserID: "user-1",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSelfLeaveGatedSpace)

		err = CheckGatedWrite(ctxGated, tx, GatedWriteParams{
			SpaceID:      "sp-cm",
			Gate:         "test.gated",
			Action:       WriteActionRefuseToJoinSpace,
			ActorUserID:  "user-1",
			TargetUserID: "",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSelfLeaveGatedSpace)

		// 6. Opted-in gate without authorizer denies by default (M2)
		err = CheckGatedWrite(ctxGated, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "test.gated",
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrGatedWriteDenied)

		// 7. GateOwner alone grants NO generic write permission (M2)
		owner := TrustedGateOwner{
			GateValue:   "test.gated",
			ModuleValue: "testmodule",
		}
		ctxWithOwner := WithGateOwner(ctxGated, owner)
		err = CheckGatedWrite(ctxWithOwner, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "test.gated",
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrGatedWriteDenied)

		// 8. Registered denial cannot be overridden by GateOwner (M2)
		denyingAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
			return ErrGatedWriteDenied
		})
		ctxDenying := WithOptedInGate(ctx, "test.denying.gate", denyingAuth)
		ctxDenyingWithOwner := WithGateOwner(ctxDenying, owner)
		err = CheckGatedWrite(ctxDenyingWithOwner, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "test.denying.gate",
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrGatedWriteDenied)

		// 9. Staff gate does not inherit child/group actions (M2)
		staffAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
			if params.Action == "staff_audit" {
				return nil
			}
			return ErrGatedWriteDenied
		})
		ctxStaff := WithOptedInGate(ctx, "commitius.staff", staffAuth)
		err = CheckGatedWrite(ctxStaff, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "commitius.staff",
			Action:      WriteActionCreateChildSpace,
			ActorUserID: "user-1",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrGatedWriteDenied)

		// 10. Context authorizer allows declared action
		allowMetricAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
			if params.Action == WriteActionAddMetric {
				return nil
			}
			return ErrGatedWriteDenied
		})
		ctxAllow := WithGatedWriteAuthorizer(ctxGated, allowMetricAuth)
		assert.NoError(t, CheckGatedWrite(ctxAllow, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "test.gated",
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		}))
		assert.ErrorIs(t, CheckGatedWrite(ctxAllow, tx, GatedWriteParams{
			SpaceID:     "sp-cm",
			Gate:        "test.gated",
			Action:      WriteActionRemoveMetrics,
			ActorUserID: "user-1",
		}), ErrGatedWriteDenied)

		return nil
	}))
}

func TestCheckGatedWrite_M1ProcessRegisteredDenialOverridesContextAllow(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	regDenyingGate := "test.m1.process.registered.deny"
	require.NoError(t, OptInGateWritePolicy(regDenyingGate, GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return ErrGatedWriteDenied
	})))

	allowAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil
	})

	// Route A: WithGatedWriteAuthorizer(allow) attempted
	ctxWithAllowAuth := WithGatedWriteAuthorizer(ctx, allowAuth)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctxWithAllowAuth, tx, GatedWriteParams{
			SpaceID:     "sp-m1",
			Gate:        regDenyingGate,
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		})
		assert.ErrorIs(t, err, ErrGatedWriteDenied, "WithGatedWriteAuthorizer(allow) must not override process-registered denial")
		return nil
	}))

	// Route B: WithOptedInGate(allow) attempted
	ctxWithOptedInAllow := WithOptedInGate(ctx, regDenyingGate, allowAuth)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctxWithOptedInAllow, tx, GatedWriteParams{
			SpaceID:     "sp-m1",
			Gate:        regDenyingGate,
			Action:      WriteActionAddMetric,
			ActorUserID: "user-1",
		})
		assert.ErrorIs(t, err, ErrGatedWriteDenied, "WithOptedInGate(allow) must not override process-registered denial")
		return nil
	}))

	// Registered nil authorizer denies by default
	regNilGate := "test.sol.registered.nil.authorizer"
	require.NoError(t, OptInGateWritePolicy(regNilGate, nil))
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctx, tx, GatedWriteParams{
			SpaceID: "sp-nil-auth",
			Gate:    regNilGate,
			Action:  WriteActionAddMetric,
		})
		assert.ErrorIs(t, err, ErrGatedWriteDenied)
		return nil
	}))

	// Registered allows, but context authorizer denies
	regAllowGate := "test.sol.registered.allow.context.deny"
	require.NoError(t, OptInGateWritePolicy(regAllowGate, GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil
	})))

	// Registered allows without extra restriction -> succeeds (covers return nil)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctx, tx, GatedWriteParams{
			SpaceID: "sp-reg-allow-success",
			Gate:    regAllowGate,
			Action:  WriteActionAddMetric,
		})
		assert.NoError(t, err)
		return nil
	}))

	denyAuth := GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return ErrGatedWriteDenied
	})
	ctxWithDenyAuth := WithGatedWriteAuthorizer(ctx, denyAuth)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctxWithDenyAuth, tx, GatedWriteParams{
			SpaceID: "sp-reg-allow-ctx-deny",
			Gate:    regAllowGate,
			Action:  WriteActionAddMetric,
		})
		assert.ErrorIs(t, err, ErrGatedWriteDenied)
		return nil
	}))

	// Context opt-in allows, but second context authorizer denies
	ctxOptInAllow := WithOptedInGate(ctx, "test.sol.ctx.allow.ctx.deny", GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
		return nil
	}))

	// Context opt-in allows without extra restriction -> succeeds (covers return nil)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctxOptInAllow, tx, GatedWriteParams{
			SpaceID: "sp-ctx-allow-success",
			Gate:    "test.sol.ctx.allow.ctx.deny",
			Action:  WriteActionAddMetric,
		})
		assert.NoError(t, err)
		return nil
	}))

	ctxBoth := WithGatedWriteAuthorizer(ctxOptInAllow, denyAuth)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckGatedWrite(ctxBoth, tx, GatedWriteParams{
			SpaceID: "sp-ctx-allow-ctx-deny",
			Gate:    "test.sol.ctx.allow.ctx.deny",
			Action:  WriteActionAddMetric,
		})
		assert.ErrorIs(t, err, ErrGatedWriteDenied)
		return nil
	}))
}

func TestResolveIntendedParentSpaceID(t *testing.T) {
	ctx := context.Background()

	// 1. Both empty
	p, err := ResolveIntendedParentSpaceID(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, "", p)

	// 2. Explicit request parent only
	p, err = ResolveIntendedParentSpaceID(ctx, "parent1")
	require.NoError(t, err)
	assert.Equal(t, "parent1", p)

	// 3. Context parent only
	ctxParent := WithIntendedParentSpaceID(ctx, "parent-ctx")
	p, err = ResolveIntendedParentSpaceID(ctxParent, "")
	require.NoError(t, err)
	assert.Equal(t, "parent-ctx", p)

	// 4. GateOwner parent only
	owner := TrustedGateOwner{ParentSpaceIDValue: "parent-owner"}
	ctxOwner := WithGateOwner(ctx, owner)
	p, err = ResolveIntendedParentSpaceID(ctxOwner, "")
	require.NoError(t, err)
	assert.Equal(t, "parent-owner", p)

	// 5. Matching GateOwner and request parent
	p, err = ResolveIntendedParentSpaceID(ctxOwner, "parent-owner")
	require.NoError(t, err)
	assert.Equal(t, "parent-owner", p)

	// 6. Conflicting GateOwner and request parent
	_, err = ResolveIntendedParentSpaceID(ctxOwner, "different-parent")
	require.ErrorIs(t, err, ErrMismatchedParent)

	// 7. Conflicting context parent and explicit request parent
	_, err = ResolveIntendedParentSpaceID(ctxParent, "different-explicit")
	require.ErrorIs(t, err, ErrMismatchedParent)
}
