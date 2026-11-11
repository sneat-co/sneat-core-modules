// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
)

// Re-export GateOwner types and functions for facade callers.
type (
	GateOwner        = contract4spaceus.GateOwner
	TrustedGateOwner = contract4spaceus.TrustedGateOwner
)

var (
	WithGateOwner                   = contract4spaceus.WithGateOwner
	GateOwnerFromContext            = contract4spaceus.GateOwnerFromContext
	ValidateModuleGateOwnership     = contract4spaceus.ValidateModuleGateOwnership
	WithIntendedParentSpaceID       = contract4spaceus.WithIntendedParentSpaceID
	IntendedParentSpaceIDFromContext = contract4spaceus.IntendedParentSpaceIDFromContext
)

// WithTrustedGateOwner attaches a new TrustedGateOwner to context.
func WithTrustedGateOwner(ctx context.Context, gate, module, creatorUserID, operationID string, systemCreator bool) context.Context {
	return WithGateOwner(ctx, TrustedGateOwner{
		GateValue:          gate,
		ModuleValue:        module,
		CreatorUserIDValue: creatorUserID,
		OperationIDValue:   operationID,
		SystemCreator:      systemCreator,
	})
}
