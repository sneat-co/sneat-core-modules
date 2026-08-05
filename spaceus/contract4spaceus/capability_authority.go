// Package contract4spaceus contains the stable, storage-neutral contract that
// an extension uses to reserve authority in an ordinary Sneat Co. space.
package contract4spaceus

import (
	"context"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// MaxReservationTTL is the largest authority window a core-space reservation
// may grant. Callers should normally use a materially shorter TTL.
const MaxReservationTTL = 5 * time.Minute

// ReserveCapabilityRequest identifies one idempotent, server-side command.
// Actor identity deliberately does not appear here: it is always taken from
// the authenticated ContextWithUser supplied to Reserve.
type ReserveCapabilityRequest struct {
	SpaceID    coretypes.SpaceID
	Capability string
	Purpose    string
	Stage      string
	CommandID  string
	TTL        time.Duration
}

// Reservation is an opaque, short-lived authority reference. It is an
// internal server-to-server value; do not serialize it to an untrusted client.
// Its binding fields are returned only so a trusted adapter can assert exactly
// what it was authorized to do.
type Reservation struct {
	ID            string
	EvidenceID    string
	CommandDigest string
	SpaceID       coretypes.SpaceID
	ActorID       string
	Capability    string
	Purpose       string
	Stage         string
	IssuedAt      time.Time
	ExpiresAt     time.Time
	TTL           time.Duration
	SpaceRevision int
}

// CapabilityAuthority is implemented by Core Spaces. Applications inject this
// interface into trusted extension adapters; extensions import this contract
// package and never need the Core Spaces persistence implementation.
type CapabilityAuthority interface {
	// Reserve atomically verifies the current authenticated actor's membership
	// in an ordinary active space, records the capability marker, and returns a
	// bounded reservation. Replaying the same command and binding is idempotent.
	Reserve(ctx facade.ContextWithUser, request ReserveCapabilityRequest) (Reservation, error)

	// ValidateReservation resolves an opaque reservation for a trusted adapter.
	// It fails closed if the reservation is unknown, expired, or malformed.
	ValidateReservation(ctx context.Context, reservation Reservation) error
}

// This contract proves only current ordinary-space membership plus a generic
// capability marker. It is not an official-association, organiser-role, or
// competition-trust authority; products requiring those rules must use their
// own stricter authority contract in addition to this prerequisite.
