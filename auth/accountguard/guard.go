// Copyright 2026 Sneat.co

// Package accountguard provides a trusted-composition policy holder for enforcing
// immutable reserved external UID policies across Core account creation, initialization,
// SSO, and user merge lifecycle paths.
package accountguard

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// Holder manages the trusted composition external UID policy.
// An unconfigured holder preserves legacy behavior (no UIDs are reserved).
// Installation of an explicit nil or zero-value policy fails with sneatauth.ErrInvalidExternalAuthConfig.
// Same-pointer installation is idempotent; a different pointer cannot replace an installed policy.
type Holder struct {
	mu     sync.RWMutex
	policy *sneatauth.ReservedExternalUIDPolicy
}

// NewHolder creates a new isolated Holder instance.
// Tests and composition instances use this constructor to evaluate installation
// and concurrency without mutating or resetting global process state.
func NewHolder() *Holder {
	return &Holder{}
}

// Install installs the given ReservedExternalUIDPolicy into the holder.
// It fails with sneatauth.ErrInvalidExternalAuthConfig if the policy is nil or zero.
// Installing the identical policy pointer is idempotent.
// Attempting to install a different policy pointer when one is already installed fails
// with an error wrapping sneatauth.ErrInvalidExternalAuthConfig and cannot clear or replace the policy.
func (h *Holder) Install(policy *sneatauth.ReservedExternalUIDPolicy) error {
	if policy == nil {
		return sneatauth.ErrInvalidExternalAuthConfig
	}
	// Check if policy has zero-value (empty reserved set).
	// sneatauth.ReservedExternalUIDPolicy.CheckUID returns ErrInvalidExternalAuthConfig on nil or zero policy.
	if err := policy.CheckUID("__guard_probe__"); errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		return sneatauth.ErrInvalidExternalAuthConfig
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.policy != nil {
		if h.policy == policy {
			return nil // idempotent
		}
		return fmt.Errorf("%w: policy already installed with different instance", sneatauth.ErrInvalidExternalAuthConfig)
	}

	h.policy = policy
	return nil
}

// Policy returns the currently installed policy, or nil if unconfigured.
func (h *Holder) Policy() *sneatauth.ReservedExternalUIDPolicy {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.policy
}

// CheckUID checks whether uid is permitted under the installed policy.
// If unconfigured (no policy installed), legacy behavior is preserved and it returns nil.
// If an empty or whitespace-only uid is provided and a policy is installed, it returns sneatauth.ErrInvalidExternalUID.
// If the uid matches a reserved UID under the policy, it returns sneatauth.ErrReservedExternalUID.
func (h *Holder) CheckUID(uid string) error {
	h.mu.RLock()
	p := h.policy
	h.mu.RUnlock()

	if p == nil {
		return nil
	}
	return p.CheckUID(uid)
}

// CheckRequiredUID checks that a required UID is non-empty and not reserved.
// A blank or whitespace-only UID returns sneatauth.ErrInvalidExternalUID regardless of whether a policy is installed.
// When a policy is installed, reserved UIDs return sneatauth.ErrReservedExternalUID.
func (h *Holder) CheckRequiredUID(uid string) error {
	if strings.TrimSpace(uid) == "" {
		return sneatauth.ErrInvalidExternalUID
	}
	return h.CheckUID(uid)
}

var globalHolder = NewHolder()

// InstallPolicy installs the global ReservedExternalUIDPolicy for the application.
// No reset, disable, or replacement is permitted once installed.
func InstallPolicy(policy *sneatauth.ReservedExternalUIDPolicy) error {
	return globalHolder.Install(policy)
}

// CheckUID checks the UID against the global policy holder.
func CheckUID(uid string) error {
	return globalHolder.CheckUID(uid)
}

// CheckRequiredUID checks that a required UID is non-empty and not reserved under the global policy.
func CheckRequiredUID(uid string) error {
	return globalHolder.CheckRequiredUID(uid)
}

// CurrentPolicy returns the currently installed global policy, or nil if unconfigured.
func CurrentPolicy() *sneatauth.ReservedExternalUIDPolicy {
	return globalHolder.Policy()
}
