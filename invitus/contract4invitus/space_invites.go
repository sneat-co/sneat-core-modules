// Package contract4invitus is the storage-neutral contract other modules use
// to act on a Space's invites without importing invitus internals. The host
// application wires the invitus implementation
// (facade4invitus.NewSpaceInvites()) into the modules that need it. The
// pending-invites reader Core Spaces consumes is consumer-owned and lives in
// spaceus/contract4spaceus.
package contract4invitus

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// SpaceInviteRevoker revokes a Space's still-live invites.
type SpaceInviteRevoker interface {
	// RevokePendingSpaceInvites revokes every pending-like invite (pending,
	// sending, sent, and legacy "active" or empty status) of the Space and returns how many it revoked. The actor is the
	// authenticated user in ctx, who must be an owner of the Space. Accepted,
	// declined, expired and already revoked invites are left untouched, and no
	// invite record is ever deleted: a revoked invite keeps its audit trail.
	RevokePendingSpaceInvites(ctx facade.ContextWithUser, spaceID coretypes.SpaceID) (revoked int, err error)
}
