// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

var (
	// ErrSystemRoleLossIntended indicates that a system principal lost its required
	// role, accompanied by valid owner pause evidence. Neither permits system writes.
	ErrSystemRoleLossIntended = errors.New("system role loss: intended by valid owner pause evidence")

	// ErrSystemRoleLossUnexplained indicates that a system principal lost its required
	// role with no valid owner pause evidence. Neither permits system writes.
	ErrSystemRoleLossUnexplained = errors.New("system role loss: unexplained role loss")

	// ErrGenerationProofLost indicates that the contact's private authority generation
	// does not match the generation proof required for this transaction attempt.
	ErrGenerationProofLost = errors.New("system principal generation proof lost")

	// ErrReservedSpaceBootstrapInvalid indicates that a bootstrap request does not match
	// the required owned gate, company type, or capability marker.
	ErrReservedSpaceBootstrapInvalid = errors.New("reserved space bootstrap invalid")

	// ErrSquatterRejected indicates that an unmarked pre-existing Space or UID was
	// detected and rejected without adopting or altering it.
	ErrSquatterRejected = errors.New("unmarked space or user rejected")

	// ErrUnauthorizedReservedRole indicates that an operation attempted an unauthorized
	// assignment, change, invite grant or claim, or rebinding of a reserved role.
	ErrUnauthorizedReservedRole = errors.New("unauthorized reserved role operation")

	// ErrPolicyConflict indicates an attempt to overwrite an existing gate or space policy.
	ErrPolicyConflict = errors.New("conflicting role policy registration")
)

// SpaceRolePolicy defines generic native role and bootstrap policy keyed to an owning Space gate.
type SpaceRolePolicy struct {
	Gate                string
	ReservedSpaceIDs    []coretypes.SpaceID
	RequiredSpaceType   coretypes.SpaceType
	RequiredMarker      string
	ReservedRoles       []string
	RoleOnlyInviteRoles []string
}

// Clone creates a deep defensive copy of SpaceRolePolicy.
func (p SpaceRolePolicy) Clone() SpaceRolePolicy {
	return SpaceRolePolicy{
		Gate:                p.Gate,
		ReservedSpaceIDs:    slices.Clone(p.ReservedSpaceIDs),
		RequiredSpaceType:   p.RequiredSpaceType,
		RequiredMarker:      p.RequiredMarker,
		ReservedRoles:       slices.Clone(p.ReservedRoles),
		RoleOnlyInviteRoles: slices.Clone(p.RoleOnlyInviteRoles),
	}
}

// OwnerPauseReceipt carries transactional evidence of deliberate owner revocation or pause.
type OwnerPauseReceipt struct {
	OwnerUserID string
	SpaceEpoch  string
	SignedAt    time.Time
	Reason      string
}

// Validate verifies that the owner pause receipt contains all required fields.
func (r *OwnerPauseReceipt) Validate() error {
	if r == nil {
		return errors.New("owner pause receipt is nil")
	}
	if r.OwnerUserID == "" {
		return errors.New("owner user ID is required")
	}
	if r.SpaceEpoch == "" {
		return errors.New("space epoch is required")
	}
	if r.SignedAt.IsZero() {
		return errors.New("signed at is required")
	}
	if r.Reason == "" {
		return errors.New("reason is required")
	}
	return nil
}

// OwnerPauseVerifier validates transactional owner pause or role revocation evidence against storage.
type OwnerPauseVerifier func(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, receipt *OwnerPauseReceipt) error

// VerifySystemPrincipalParams provides parameters for validating a trusted principal
// and generation proof in an owning mutation transaction.
type VerifySystemPrincipalParams struct {
	SpaceID                      coretypes.SpaceID
	ContactID                    string
	ExpectedUserID               string
	RequiredRole                 string
	ExpectedMembershipGeneration string
	ExpectedBindingGeneration    string
	Gate                         string
	OwnerPauseReceipt            *OwnerPauseReceipt
	OwnerPauseVerifier           OwnerPauseVerifier
}

var (
	policiesMu         sync.RWMutex
	registeredPolicies = make(map[string]SpaceRolePolicy)
	reservedSpaceIDs   = make(map[coretypes.SpaceID]string)
)

// RegisterSpaceRolePolicy registers a validated, immutable native role policy keyed to policy.Gate.
// Registration is nonreplaceable: conflicts on gate or reserved space IDs are rejected.
func RegisterSpaceRolePolicy(policy SpaceRolePolicy) error {
	if policy.Gate == "" {
		return fmt.Errorf("%w: gate is required", ErrReservedSpaceBootstrapInvalid)
	}
	if policy.RequiredSpaceType != coretypes.SpaceTypeCompany {
		return fmt.Errorf("%w: required space type must be company, got %q", ErrReservedSpaceBootstrapInvalid, policy.RequiredSpaceType)
	}
	if policy.RequiredMarker == "" {
		return fmt.Errorf("%w: required marker is required", ErrReservedSpaceBootstrapInvalid)
	}
	if len(policy.ReservedSpaceIDs) == 0 {
		return fmt.Errorf("%w: at least one reserved space ID is required", ErrReservedSpaceBootstrapInvalid)
	}
	for _, id := range policy.ReservedSpaceIDs {
		if err := coretypes.ValidateSpaceID(id); err != nil {
			return fmt.Errorf("%w: invalid reserved space ID %q: %v", ErrReservedSpaceBootstrapInvalid, id, err)
		}
	}
	if len(policy.ReservedRoles) == 0 {
		return fmt.Errorf("%w: at least one reserved role is required", ErrReservedSpaceBootstrapInvalid)
	}
	for _, role := range policy.RoleOnlyInviteRoles {
		if !slices.Contains(policy.ReservedRoles, role) {
			return fmt.Errorf("%w: role-only invite role %q must be declared in reserved roles", ErrReservedSpaceBootstrapInvalid, role)
		}
	}

	policiesMu.Lock()
	defer policiesMu.Unlock()

	if existing, exists := registeredPolicies[policy.Gate]; exists {
		if !samePolicy(existing, policy) {
			return fmt.Errorf("%w: gate %q already registered with different policy", ErrPolicyConflict, policy.Gate)
		}
		return nil
	}

	for _, id := range policy.ReservedSpaceIDs {
		if existingGate, exists := reservedSpaceIDs[id]; exists && existingGate != policy.Gate {
			return fmt.Errorf("%w: reserved space ID %q already registered under gate %q", ErrPolicyConflict, id, existingGate)
		}
	}

	cloned := policy.Clone()
	registeredPolicies[cloned.Gate] = cloned
	for _, id := range cloned.ReservedSpaceIDs {
		reservedSpaceIDs[id] = cloned.Gate
	}
	return nil
}

func samePolicy(a, b SpaceRolePolicy) bool {
	if a.Gate != b.Gate || a.RequiredSpaceType != b.RequiredSpaceType || a.RequiredMarker != b.RequiredMarker {
		return false
	}
	if !slices.Equal(a.ReservedSpaceIDs, b.ReservedSpaceIDs) {
		return false
	}
	if !slices.Equal(a.ReservedRoles, b.ReservedRoles) {
		return false
	}
	if !slices.Equal(a.RoleOnlyInviteRoles, b.RoleOnlyInviteRoles) {
		return false
	}
	return true
}

// GetSpaceRolePolicy retrieves a defensive copy of a registered policy for the given gate.
func GetSpaceRolePolicy(gate string) (SpaceRolePolicy, bool) {
	if gate == "" {
		return SpaceRolePolicy{}, false
	}
	policiesMu.RLock()
	defer policiesMu.RUnlock()
	p, ok := registeredPolicies[gate]
	if !ok {
		return SpaceRolePolicy{}, false
	}
	return p.Clone(), true
}

// IsReservedSpaceID reports whether spaceID is registered as a reserved Space ID under any policy.
func IsReservedSpaceID(spaceID coretypes.SpaceID) bool {
	if spaceID == "" {
		return false
	}
	policiesMu.RLock()
	defer policiesMu.RUnlock()
	_, ok := reservedSpaceIDs[spaceID]
	return ok
}

// GetPolicyForReservedSpace returns a defensive copy of the policy registered for the given reserved space ID.
func GetPolicyForReservedSpace(spaceID coretypes.SpaceID) (SpaceRolePolicy, bool) {
	if spaceID == "" {
		return SpaceRolePolicy{}, false
	}
	policiesMu.RLock()
	defer policiesMu.RUnlock()
	gate, ok := reservedSpaceIDs[spaceID]
	if !ok {
		return SpaceRolePolicy{}, false
	}
	p, ok := registeredPolicies[gate]
	if !ok {
		return SpaceRolePolicy{}, false
	}
	return p.Clone(), true
}

// IsReservedRoleForGate reports whether role is declared as a reserved role for the gate.
func IsReservedRoleForGate(gate string, role string) bool {
	if gate == "" || role == "" {
		return false
	}
	policiesMu.RLock()
	defer policiesMu.RUnlock()
	if policy, ok := registeredPolicies[gate]; ok {
		return slices.Contains(policy.ReservedRoles, role)
	}
	return false
}

// IsRoleOnlyInviteRoleForGate reports whether role is declared as a role-only invite role for the gate.
func IsRoleOnlyInviteRoleForGate(gate string, role string) bool {
	if gate == "" || role == "" {
		return false
	}
	policiesMu.RLock()
	defer policiesMu.RUnlock()
	if policy, ok := registeredPolicies[gate]; ok {
		return slices.Contains(policy.RoleOnlyInviteRoles, role)
	}
	return false
}

// resetPoliciesForTest resets the internal registry for unit tests within this package.
func resetPoliciesForTest() {
	policiesMu.Lock()
	defer policiesMu.Unlock()
	registeredPolicies = make(map[string]SpaceRolePolicy)
	reservedSpaceIDs = make(map[coretypes.SpaceID]string)
}
