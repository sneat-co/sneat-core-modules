// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
)

var (
	// ErrMismatchedGate indicates that the invite gate does not match the bound gate.
	ErrMismatchedGate = fmt.Errorf("%w: gate owner: mismatched gate", facade.ErrUnauthorized)

	// ErrMismatchedModule indicates that the gate does not belong to the declaring module.
	ErrMismatchedModule = fmt.Errorf("%w: gate owner: mismatched module", facade.ErrUnauthorized)

	// ErrMismatchedCreator indicates that the creator does not match the bound creator.
	ErrMismatchedCreator = fmt.Errorf("%w: gate owner: mismatched creator", facade.ErrUnauthorized)

	// ErrMismatchedOperation indicates that the operation does not match the bound operation.
	ErrMismatchedOperation = fmt.Errorf("%w: gate owner: mismatched operation", facade.ErrUnauthorized)

	// ErrGateOwnerRequired indicates that trusted in-process gate-owner composition is required.
	ErrGateOwnerRequired = fmt.Errorf("%w: gate owner: trusted in-process gate owner required", facade.ErrUnauthorized)

	// ErrMismatchedParent indicates that the gate owner's parent binding conflicts with the context/request parent binding.
	ErrMismatchedParent = fmt.Errorf("%w: gate owner: mismatched parent space ID", facade.ErrUnauthorized)
)

// GateOwner represents trusted in-process authority for supplying and validating
// invite gate, module ownership, creator identity, and operation binding for
// Space creation, child Space creation, and replay paths.
// Browser and HTTP DTOs can never choose, supply, or gain this authority.
type GateOwner interface {
	Gate() string
	Module() string
	CreatorUserID() string
	OperationID() string
	IsSystemCreator() bool
	ParentSpaceID() string
	ValidateGateOwnership(ctx context.Context, tx dal.ReadSession) error
}

type gateOwnerContextKey struct{}
type intendedParentSpaceIDContextKey struct{}

// WithGateOwner attaches a GateOwner to the context.
func WithGateOwner(ctx context.Context, owner GateOwner) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, gateOwnerContextKey{}, owner)
}

// WithIntendedParentSpaceID attaches an intended parent space ID to the context for atomic creation binding.
func WithIntendedParentSpaceID(ctx context.Context, parentSpaceID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, intendedParentSpaceIDContextKey{}, parentSpaceID)
}

// IntendedParentSpaceIDFromContext extracts the intended parent space ID from context if present.
func IntendedParentSpaceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(intendedParentSpaceIDContextKey{}).(string)
	return v
}

// ResolveIntendedParentSpaceID normalizes and validates the intended parent binding between
// the GateOwner (if present) and an explicit context/request parent space ID.
// If both are nonempty and different, it returns ErrMismatchedParent.
// If one is nonempty, it returns that parent.
// If both are empty, it returns "".
func ResolveIntendedParentSpaceID(ctx context.Context, explicitParent string) (string, error) {
	var ownerParent string
	if owner, ok := GateOwnerFromContext(ctx); ok {
		ownerParent = owner.ParentSpaceID()
	}
	contextParent := IntendedParentSpaceIDFromContext(ctx)

	reqParent := explicitParent
	if reqParent == "" {
		reqParent = contextParent
	} else if contextParent != "" && contextParent != reqParent {
		return "", fmt.Errorf("%w: context parent %q != explicit parent %q", ErrMismatchedParent, contextParent, reqParent)
	}

	if ownerParent != "" && reqParent != "" && ownerParent != reqParent {
		return "", fmt.Errorf("%w: gate owner parent %q != request parent %q", ErrMismatchedParent, ownerParent, reqParent)
	}

	if ownerParent != "" {
		return ownerParent, nil
	}
	return reqParent, nil
}

// GateOwnerFromContext extracts the GateOwner from context if present.
func GateOwnerFromContext(ctx context.Context) (GateOwner, bool) {
	if ctx == nil {
		return nil, false
	}
	owner, ok := ctx.Value(gateOwnerContextKey{}).(GateOwner)
	if !ok || owner == nil {
		return nil, false
	}
	v := reflect.ValueOf(owner)
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Func || v.Kind() == reflect.Interface) && v.IsNil() {
		return nil, false
	}
	return owner, true
}

// ValidateModuleGateOwnership checks that gate belongs to module based on dotted namespace.
func ValidateModuleGateOwnership(gate, module string) error {
	if gate == "" {
		return nil
	}
	if module == "" {
		return nil
	}
	parts := strings.Split(gate, ".")
	if parts[0] != module {
		return fmt.Errorf("%w: gate %q does not belong to module %q", ErrMismatchedModule, gate, module)
	}
	return nil
}

// TrustedGateOwner is an in-process GateOwner implementation for trusted composition.
type TrustedGateOwner struct {
	GateValue          string
	ModuleValue        string
	CreatorUserIDValue string
	OperationIDValue   string
	ParentSpaceIDValue string
	SystemCreator      bool
	Validator          func(ctx context.Context, tx dal.ReadSession) error
}

func (o TrustedGateOwner) Gate() string          { return o.GateValue }
func (o TrustedGateOwner) Module() string        { return o.ModuleValue }
func (o TrustedGateOwner) CreatorUserID() string { return o.CreatorUserIDValue }
func (o TrustedGateOwner) OperationID() string   { return o.OperationIDValue }
func (o TrustedGateOwner) IsSystemCreator() bool { return o.SystemCreator }
func (o TrustedGateOwner) ParentSpaceID() string { return o.ParentSpaceIDValue }

func (o TrustedGateOwner) ValidateGateOwnership(ctx context.Context, tx dal.ReadSession) error {
	if o.Validator != nil {
		return o.Validator(ctx, tx)
	}
	return nil
}
