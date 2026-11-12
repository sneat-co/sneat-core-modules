// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// Declared mutation actions for generic Core routes and facades.
const (
	WriteActionCreateChildSpace           = "create_child_space"
	WriteActionTransitionChildSpaceStatus = "transition_child_space_status"
	WriteActionEnrollSpaceLegacyLineage   = "enroll_space_legacy_lineage"
	WriteActionAddMetric                  = "add_metric"
	WriteActionRemoveMetrics              = "remove_metrics"
	WriteActionUpdateRelated              = "update_related"
	WriteActionRefuseToJoinSpace          = "refuse_to_join_space"
	WriteActionLeaveSpace                 = "leave_space"
	WriteActionDeleteSpace                = "delete_space"
	WriteActionCreateInvite               = "create_invite"
	WriteActionCreateInviteLink           = "create_invite_link"
	WriteActionCreateMassInvite           = "create_mass_invite"
	WriteActionRevokeInvites              = "revoke_invites"
	WriteActionUpdateSpaceTitle           = "update_space_title"
	WriteActionClaimPublicSlug            = "claim_public_slug"
	WriteActionRenamePublicSlug           = "rename_public_slug"
	WriteActionRegisterSpace              = "register_space"
	WriteActionSetSpaceTimezone           = "set_space_timezone"
	WriteActionSetInviteStatus            = "set_invite_status"
	WriteActionLinkSpace                  = "link_space"
	WriteActionUnlinkSpace                = "unlink_space"
)

var (
	// ErrGatedWriteDenied indicates that a write operation on a gated Space was denied.
	ErrGatedWriteDenied = errors.New("gated write policy: write operation denied")

	// ErrUndeclaredGatedWrite indicates that an undeclared write on a gated Space was denied by default.
	ErrUndeclaredGatedWrite = errors.New("gated write policy: undeclared write operation denied by default")

	// ErrSelfLeaveGatedSpace indicates that self-leave through generic aliases is forbidden on a gated Space.
	ErrSelfLeaveGatedSpace = errors.New("gated write policy: self-leave forbidden on product-governed space")
)

// SpaceLinkPayload carries parameters for link_space and unlink_space gated write actions.
type SpaceLinkPayload struct {
	Action      string            `json:"action"`
	SourceSpace coretypes.SpaceID `json:"source_space"`
	TargetSpace coretypes.SpaceID `json:"target_space"`
	SourceRole  string            `json:"source_role,omitempty"`
	TargetRole  string            `json:"target_role,omitempty"`
}

// ChildSpaceLifecycleWritePayload carries parameters for gated child lifecycle
// and legacy lineage enrollment write policy checks.
type ChildSpaceLifecycleWritePayload struct {
	Action        string            `json:"action"`
	SpaceID       coretypes.SpaceID `json:"space_id"`
	ParentSpaceID coretypes.SpaceID `json:"parent_space_id,omitempty"`
	LineageID     string            `json:"lineage_id,omitempty"`
	CurrentStatus string            `json:"current_status,omitempty"`
	TargetStatus  string            `json:"target_status,omitempty"`
	ViaSystem     bool              `json:"via_system,omitempty"`
}

// GatedWriteParams describes the write operation being checked against gate policy.
type GatedWriteParams struct {
	SpaceID      coretypes.SpaceID
	Gate         string
	Action       string
	ActorUserID  string
	TargetUserID string
	Payload      any
}

// GatedWriteAuthorizer checks if a declared mutation action is allowed on a gated Space.
type GatedWriteAuthorizer interface {
	AuthorizeWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error
}

// GatedWriteAuthorizerFunc allows using a plain function as a GatedWriteAuthorizer.
type GatedWriteAuthorizerFunc func(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error

func (f GatedWriteAuthorizerFunc) AuthorizeWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
	return f(ctx, tx, params)
}

type gatedWriteAuthorizerContextKey struct{}

// WithGatedWriteAuthorizer attaches a GatedWriteAuthorizer to the context.
func WithGatedWriteAuthorizer(ctx context.Context, auth GatedWriteAuthorizer) context.Context {
	return context.WithValue(ctx, gatedWriteAuthorizerContextKey{}, auth)
}

// GatedWriteAuthorizerFromContext extracts the GatedWriteAuthorizer from context if present.
func GatedWriteAuthorizerFromContext(ctx context.Context) (GatedWriteAuthorizer, bool) {
	if ctx == nil {
		return nil, false
	}
	auth, ok := ctx.Value(gatedWriteAuthorizerContextKey{}).(GatedWriteAuthorizer)
	if !ok || auth == nil {
		return nil, false
	}
	v := reflect.ValueOf(auth)
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Func || v.Kind() == reflect.Interface) && v.IsNil() {
		return nil, false
	}
	return auth, true
}

var (
	gatedWriteMu sync.RWMutex
	optedInGates = make(map[string]GatedWriteAuthorizer)
)

type contextOptedInGatesKey struct{}

// WithOptedInGate attaches an opted-in gate to the context with its authorizer (which may be nil for deny-by-default).
// This allows callers and tests to supply isolated gate policies without mutating global state.
func WithOptedInGate(ctx context.Context, gate string, authorizer GatedWriteAuthorizer) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	existing, _ := ctx.Value(contextOptedInGatesKey{}).(map[string]GatedWriteAuthorizer)
	m := make(map[string]GatedWriteAuthorizer, len(existing)+1)
	for k, v := range existing {
		m[k] = v
	}
	m[gate] = authorizer
	return context.WithValue(ctx, contextOptedInGatesKey{}, m)
}

func getGatePolicy(gate string) (authorizer GatedWriteAuthorizer, optedIn bool) {
	if gate == "" {
		return nil, false
	}
	// Process registry is authoritative and cannot be overridden by context
	gatedWriteMu.RLock()
	auth, exists := optedInGates[gate]
	gatedWriteMu.RUnlock()
	return auth, exists
}

// OptInGateWritePolicy registers a gate as opted in to the gated-write policy enforcement.
// Registration is neutral, immutable startup composition: conflicting replacement is rejected.
func OptInGateWritePolicy(gate string, authorizer GatedWriteAuthorizer) error {
	if gate == "" {
		return errors.New("gate is required")
	}
	gatedWriteMu.Lock()
	defer gatedWriteMu.Unlock()
	if _, exists := optedInGates[gate]; exists {
		return fmt.Errorf("conflicting registration for gate %q: already opted in", gate)
	}
	optedInGates[gate] = authorizer
	return nil
}

// IsGateOptedIn reports whether a gate has opted into gated write policy enforcement.
func IsGateOptedIn(gate string) bool {
	_, exists := getGatePolicy(gate)
	return exists
}

// GetGatedWriteAuthorizer returns the registered authorizer for a gate, if any.
func GetGatedWriteAuthorizer(gate string) (GatedWriteAuthorizer, bool) {
	return getGatePolicy(gate)
}

// CheckGatedWrite consults the gated write policy for the given parameters in the current session.
// - Ungated spaces return nil (ordinary legacy behavior).
// - Non-opted-in gates return nil (compatible legacy behavior, e.g. DataTug).
// - Opted-in gates deny undeclared writes by default.
// - Generic self-leave is forbidden (no self-leave bypass).
// - For protected mutation checks on opted-in gates, a live non-nil transaction is required.
// - Gate creation authority alone grants no mutation/write permission.
// - Registered denial cannot be overridden.
// - Undeclared or unauthorized writes deny by default.
func CheckGatedWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
	return checkGatedWrite(ctx, tx, params, false)
}

// CheckExplicitGatedWrite executes the same authoritative registry/context policy
// as CheckGatedWrite, but requires a non-nil gate-specific policy. It is for
// exceptional authority transitions that cannot use legacy non-opted-in allow.
// A general context authorizer may restrict it, never replace a missing policy.
func CheckExplicitGatedWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams) error {
	return checkGatedWrite(ctx, tx, params, true)
}
func checkGatedWrite(ctx context.Context, tx dal.ReadSession, params GatedWriteParams, explicit bool) error {
	if params.Gate == "" && !explicit {
		return nil // ungated space: ordinary legacy behavior stays compatible
	}
	gatedWriteMu.RLock()
	regAuth, inReg := optedInGates[params.Gate]
	gatedWriteMu.RUnlock()

	var authorizer GatedWriteAuthorizer
	optedIn := inReg

	if inReg {
		authorizer = regAuth
	} else if ctx != nil {
		if m, ok := ctx.Value(contextOptedInGatesKey{}).(map[string]GatedWriteAuthorizer); ok {
			if a, exists := m[params.Gate]; exists {
				authorizer = a
				optedIn = true
			}
		}
	}

	if explicit {
		if !optedIn || authorizer == nil {
			return fmt.Errorf("%w: explicit gate policy required", ErrGatedWriteDenied)
		}
		v := reflect.ValueOf(authorizer)
		if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Func || v.Kind() == reflect.Interface) && v.IsNil() {
			return fmt.Errorf("%w: non-nil explicit gate policy required", ErrGatedWriteDenied)
		}
	}

	if !optedIn {
		return nil // non-opted-in gate: ordinary legacy behavior stays compatible
	}

	// For protected mutation checks on opted-in gates, non-nil transaction is required
	if tx == nil {
		return fmt.Errorf("%w: transaction required for gated write check", ErrGatedWriteDenied)
	}

	// For opted-in gates: undeclared write is denied
	if params.Action == "" {
		return fmt.Errorf("%w: undeclared write on gated space %q", ErrUndeclaredGatedWrite, params.SpaceID)
	}

	// No self-leave bypass: generic self-removal or leave on product-governed space is refused
	if params.Action == WriteActionLeaveSpace || params.Action == WriteActionRefuseToJoinSpace {
		if params.TargetUserID == "" || params.TargetUserID == params.ActorUserID {
			return fmt.Errorf("%w: self-leave on gated space %q", ErrSelfLeaveGatedSpace, params.SpaceID)
		}
	}

	// Authoritative process registry check: registered denial cannot be overridden by context
	if inReg {
		if authorizer == nil {
			return fmt.Errorf("%w: action %q not permitted on gated space %q", ErrGatedWriteDenied, params.Action, params.SpaceID)
		}
		if err := authorizer.AuthorizeWrite(ctx, tx, params); err != nil {
			return err
		}
		// Registered policy permitted; context authorizer may add additional restriction only
		if ctxAuth, ok := GatedWriteAuthorizerFromContext(ctx); ok && ctxAuth != nil {
			if err := ctxAuth.AuthorizeWrite(ctx, tx, params); err != nil {
				return err
			}
		}
		return nil
	}

	// Unregistered gate, but opted in via context:
	if authorizer != nil {
		if err := authorizer.AuthorizeWrite(ctx, tx, params); err != nil {
			return err
		}
		if ctxAuth, ok := GatedWriteAuthorizerFromContext(ctx); ok && ctxAuth != nil {
			if err := ctxAuth.AuthorizeWrite(ctx, tx, params); err != nil {
				return err
			}
		}
		return nil
	}

	// Opted in via context with nil authorizer: context authorizer may authorize
	if ctxAuth, ok := GatedWriteAuthorizerFromContext(ctx); ok && ctxAuth != nil {
		return ctxAuth.AuthorizeWrite(ctx, tx, params)
	}

	return fmt.Errorf("%w: action %q not permitted on gated space %q", ErrGatedWriteDenied, params.Action, params.SpaceID)
}
