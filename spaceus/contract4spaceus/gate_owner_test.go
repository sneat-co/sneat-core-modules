// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGateOwnerContextTransport(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "nil context", ctx: nil},
		{name: "empty background context", ctx: context.Background()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner, ok := GateOwnerFromContext(tt.ctx)
			assert.False(t, ok)
			assert.Nil(t, owner)
		})
	}

	ctx := context.Background()
	owner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: "system-1",
		OperationIDValue:   "op-123",
		SystemCreator:      true,
	}

	withOwner := WithGateOwner(ctx, owner)
	extracted, ok := GateOwnerFromContext(withOwner)
	require.True(t, ok)
	assert.Equal(t, "commitius.group_join", extracted.Gate())
	assert.Equal(t, "commitius", extracted.Module())
	assert.Equal(t, "system-1", extracted.CreatorUserID())
	assert.Equal(t, "op-123", extracted.OperationID())
	assert.True(t, extracted.IsSystemCreator())
	assert.NoError(t, extracted.ValidateGateOwnership(ctx, nil))

	// Nil pointer implementation check
	var nilOwner *TrustedGateOwner
	nilCtx := WithGateOwner(ctx, nilOwner)
	extractedNil, okNil := GateOwnerFromContext(nilCtx)
	assert.False(t, okNil)
	assert.Nil(t, extractedNil)

	var nilContext context.Context
	nilParentOwnerCtx := WithGateOwner(nilContext, owner)
	assert.NotNil(t, nilParentOwnerCtx)

	// Intended parent context transport
	assert.Empty(t, IntendedParentSpaceIDFromContext(nilContext))
	assert.Empty(t, IntendedParentSpaceIDFromContext(ctx))
	withParent := WithIntendedParentSpaceID(ctx, "sp-parent-1")
	assert.Equal(t, "sp-parent-1", IntendedParentSpaceIDFromContext(withParent))
	withNilParent := WithIntendedParentSpaceID(nilContext, "sp-parent-2")
	assert.Equal(t, "sp-parent-2", IntendedParentSpaceIDFromContext(withNilParent))

	ownerWithParent := TrustedGateOwner{ParentSpaceIDValue: "sp-parent-3"}
	assert.Equal(t, "sp-parent-3", ownerWithParent.ParentSpaceID())
}

func TestTrustedGateOwner_Validator(t *testing.T) {
	expectedErr := errors.New("validator failed")
	owner := TrustedGateOwner{
		GateValue: "commitius.staff",
		Validator: func(ctx context.Context, tx dal.ReadSession) error {
			return expectedErr
		},
	}
	assert.ErrorIs(t, owner.ValidateGateOwnership(context.Background(), nil), expectedErr)
}

func TestValidateModuleGateOwnership(t *testing.T) {
	assert.NoError(t, ValidateModuleGateOwnership("", ""))
	assert.NoError(t, ValidateModuleGateOwnership("commitius.group_join", ""))
	assert.NoError(t, ValidateModuleGateOwnership("", "commitius"))
	assert.NoError(t, ValidateModuleGateOwnership("commitius.group_join", "commitius"))
	assert.NoError(t, ValidateModuleGateOwnership("commitius.staff", "commitius"))
	assert.NoError(t, ValidateModuleGateOwnership("datatug.project_join", "datatug"))

	err := ValidateModuleGateOwnership("commitius.group_join", "datatug")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrMismatchedModule)

	err = ValidateModuleGateOwnership("invalid_format", "commitius")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrMismatchedModule)
}
