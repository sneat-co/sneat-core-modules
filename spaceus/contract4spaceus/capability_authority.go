// Package contract4spaceus contains the stable, storage-neutral contract that
// an extension uses to reserve authority in an ordinary Sneat Co. space.
package contract4spaceus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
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
	// TTL is zero for the two-minute default, or whole microseconds from 1µs
	// through MaxReservationTTL. Unsupported precision is rejected, not rounded.
	TTL time.Duration
}

// ReserveRoleCapabilityRequest adds a current standard Space-role requirement
// to a command-bound capability reservation. The generic capability remains
// useful for membership-gated features; products that enable a Space module,
// change its public configuration, or administer a competition should use
// this stricter request instead.
//
// RequiredRoles is an any-of set of canonical Core Space roles. It is part of
// the opaque durable reservation binding and is rechecked whenever a trusted
// adapter validates the reservation, including inside a caller transaction.
type ReserveRoleCapabilityRequest struct {
	ReserveCapabilityRequest
	RequiredRoles []string
}

// Reservation is an opaque, short-lived authority reference. It is an
// internal server-to-server value; do not serialize it to an untrusted client.
// Its binding fields are returned only so a trusted adapter can assert exactly
// what it was authorized to do. Issuance/expiry are UTC at microsecond storage
// precision. Issuance is rounded down without extending TTL; validation times
// retain their full precision and the expiry boundary remains exclusive.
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

// RoleCapabilityAuthority is the role-aware extension of CapabilityAuthority.
// It deliberately returns the same opaque Reservation shape: consumers never
// receive a mutable role assertion and must revalidate it before a protected
// write. Implementations must require both current Space membership and at
// least one configured RequiredRole.
type RoleCapabilityAuthority interface {
	CapabilityAuthority

	ReserveRoleCapability(ctx facade.ContextWithUser, request ReserveRoleCapabilityRequest) (Reservation, error)
}

// ExistingCapabilityAuthority reserves authority only when the capability is
// already enabled on the Space. Unlike CapabilityAuthority.Reserve, it never
// enables a missing capability as a side effect. Use this for operations whose
// authority must disappear when a Space module is disabled.
type ExistingCapabilityAuthority interface {
	CapabilityAuthority

	ReserveExistingCapability(ctx facade.ContextWithUser, request ReserveCapabilityRequest) (Reservation, error)
}

// ExistingRoleCapabilityAuthority combines require-existing capability
// semantics with the standard Space-role requirement.
type ExistingRoleCapabilityAuthority interface {
	RoleCapabilityAuthority
	ExistingCapabilityAuthority

	ReserveExistingRoleCapability(ctx facade.ContextWithUser, request ReserveRoleCapabilityRequest) (Reservation, error)
}

// TransactionalReservationValidator is the optional transaction-bound half of
// the capability-authority contract. A trusted extension DAL adapter uses it
// after it has opened the transaction that will commit its own record. This
// closes the gap between a successful preflight validation and a later write:
// the current Space membership, module marker, and private reservation
// evidence are read in the same serializable transaction as that write.
//
// Implementations must not open another transaction from this method or make
// external calls from the caller's transaction callback. observedAt must be
// captured once before entering a retryable transaction callback; it is
// intentionally explicit so expiry evaluation is deterministic across a
// caller's retries. A zero time fails closed.
//
// This narrow interface is deliberately separate from CapabilityAuthority so
// existing reservation issuers and fakes remain source-compatible. Production
// extensions that require an atomic follow-on write should require both
// interfaces at construction.
type TransactionalReservationValidator interface {
	ValidateReservationInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		reservation Reservation,
		observedAt time.Time,
	) error
}

// PreparedRoleCapabilityActivation is a capability-marker mutation planned
// from the same DALgo transaction snapshot as the owning domain command.
// Apply must be called only after the owning extension has completed all of
// its authorization checks and reads in that transaction.
//
// When the marker is new, Apply also updates each member's brief of the space
// (users/{uid}.spaces.{spaceID}) in tx, so the owning command must not write
// those user records itself in the same transaction: Firestore allows one
// write per document per transaction.
type PreparedRoleCapabilityActivation interface {
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// TransactionalRoleCapabilityActivator lets an owning extension explicitly
// enable its Space capability as part of an authorized domain mutation. It is
// intentionally separate from passive reads and from pre-committed
// reservations: a rejected domain command must not leave a capability marker
// behind.
type TransactionalRoleCapabilityActivator interface {
	PlanRoleCapabilityActivationInTransaction(
		ctx facade.ContextWithUser,
		tx dal.ReadwriteTransaction,
		request ReserveRoleCapabilityRequest,
		observedAt time.Time,
	) (PreparedRoleCapabilityActivation, error)
}

// TransactionalPersonalCapabilityActivator is the Personal Space counterpart
// to the ordinary-Space role activator. Core proves the authenticated actor's
// current, unique Personal Space ownership inside the caller's transaction.
// The owning extension must also verify any extension-specific owner contact
// and its domain command in that same transaction before applying the plan.
// No capability is enabled by planning alone.
type TransactionalPersonalCapabilityActivator interface {
	PlanPersonalCapabilityActivationInTransaction(
		ctx facade.ContextWithUser,
		tx dal.ReadwriteTransaction,
		request ReserveCapabilityRequest,
		observedAt time.Time,
	) (PreparedRoleCapabilityActivation, error)
}

// This contract proves only current ordinary-space membership plus a generic
// capability marker. It is not an official-association, organiser-role, or
// competition-trust authority; products requiring those rules must use their
// own stricter authority contract in addition to this prerequisite.
