package contract4spaceus

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// ErrRootSpaceLifecycleUnavailable means the current native root Space
// lifecycle cannot be used as evidence: the Space is missing, unreadable, has
// no lifecycle epoch yet, or carries a corrupt epoch. Callers must fail closed.
// Trusted native enrollment is the only way a legacy root gets an epoch.
var ErrRootSpaceLifecycleUnavailable = errors.New("root Space lifecycle is unavailable")

// RootSpaceLifecycleSnapshot is the typed, read-only native root Space
// lifecycle identity a backend may compare against its current row. It is not
// a permission grant, a product role, or a membership directory.
//
// DataTug admission can bind its full identity/current-row comparison and its
// event-ack key to these fields. The lifecycle epoch changes only on a genuine
// native archive/restore transition, so a benign title/profile edit does not
// invalidate a lifecycle-based comparison. A recreated root always carries a
// fresh epoch.
type RootSpaceLifecycleSnapshot struct {
	SpaceID        coretypes.SpaceID   `json:"spaceID"`
	SpaceType      coretypes.SpaceType `json:"spaceType"`
	ParentSpaceID  string              `json:"parentSpaceID,omitempty"`
	Status         dbmodels.Status     `json:"status"`
	LifecycleEpoch string              `json:"lifecycleEpoch"`
	Version        int                 `json:"v"`
	CreatedBy      string              `json:"createdBy,omitempty"`
	CreatedAt      time.Time           `json:"createdAt,omitempty"`
	UpdatedBy      string              `json:"updatedBy,omitempty"`
	UpdatedAt      time.Time           `json:"updatedAt,omitempty"`
}

// Validate refuses a snapshot that is not safe to use as lifecycle evidence.
func (v RootSpaceLifecycleSnapshot) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid root Space identity")
	}
	if !coretypes.IsValidSpaceType(v.SpaceType) {
		return fmt.Errorf("invalid root Space type")
	}
	if !isKnownNativeSpaceStatus(v.Status) {
		return fmt.Errorf("invalid root Space status")
	}
	if !isCanonicalRootSpaceLifecycleEpoch(v.LifecycleEpoch) || v.Version < 1 {
		return fmt.Errorf("invalid root Space lifecycle evidence")
	}
	return nil
}

func isCanonicalRootSpaceLifecycleEpoch(epoch string) bool {
	if len(epoch) != 32 || epoch != strings.ToLower(epoch) {
		return false
	}
	raw, err := hex.DecodeString(epoch)
	return err == nil && len(raw) == 16
}

func isKnownNativeSpaceStatus(status dbmodels.Status) bool {
	switch status {
	case dbmodels.StatusActive, dbmodels.StatusArchived, dbmodels.StatusDeleted, dbmodels.StatusDraft:
		return true
	default:
		return false
	}
}

// RootSpaceStatusTransitionRequest asks native Core to move one root Space
// between the lifecycle statuses this command owns: active and archived.
// Callers cannot choose an epoch; Core mints and rotates it atomically only
// for a genuine transition.
type RootSpaceStatusTransitionRequest struct {
	SpaceID      coretypes.SpaceID `json:"spaceID"`
	TargetStatus dbmodels.Status   `json:"targetStatus"`
}

// Validate rejects unsupported target statuses before any storage access.
func (v RootSpaceStatusTransitionRequest) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	switch v.TargetStatus {
	case dbmodels.StatusActive, dbmodels.StatusArchived:
		return nil
	default:
		return fmt.Errorf("unsupported root Space lifecycle target status %q", v.TargetStatus)
	}
}

// RootSpaceLegacyLifecycleEnrollmentRequest asks native Core to give one
// legacy root Space its first lifecycle epoch. The caller never supplies an
// epoch; a corrupt existing epoch is refused rather than repaired.
type RootSpaceLegacyLifecycleEnrollmentRequest struct {
	SpaceID coretypes.SpaceID `json:"spaceID"`
}

// Validate validates the enrollment target.
func (v RootSpaceLegacyLifecycleEnrollmentRequest) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	return nil
}

// PreparedRootSpaceLegacyLifecycleEnrollment is a metadata-only mutation
// planned from the caller's original transaction snapshot. Prepare performs
// every read; Apply performs only the lifecycleEpoch metadata write (plus the
// row version/timestamp bookkeeping), and never changes membership, status,
// roles, or authority bindings.
//
// A caller must prepare exactly one plan per distinct root per original
// transaction (or cohort transaction), share the same plan/Snapshot with every
// member it enrolls, and Apply the plan once after all of its own reads and
// authority checks are complete. A rolled-back or retried transaction may mint
// a new uncommitted random epoch, so enrollment identity is not required to be
// stable across retries; a stored valid epoch remains stable and no-op.
//
// Apply is single-use and must be called in the same transaction that prepared
// it, after the caller has completed its own reads and authority checks. A
// retry must prepare again from the retried transaction snapshot.
type PreparedRootSpaceLegacyLifecycleEnrollment interface {
	// Snapshot is the post-enrollment lifecycle identity the plan will produce.
	// When the root already had a valid epoch this is the unchanged snapshot.
	Snapshot() RootSpaceLifecycleSnapshot

	// Apply writes the enrollment metadata. It must not be called before the
	// caller's own reads/authorization are complete.
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// RootSpaceLifecycleAuthority is the native Core contract for root Space
// lifecycle evidence. It is intended for trusted backend adapters, not browser
// requests and not extension persistence implementations.
type RootSpaceLifecycleAuthority interface {
	// ReadRootSpaceLifecycleInSession reads current lifecycle evidence from the
	// supplied session, including the caller's transaction. It fails closed on
	// a missing Space, a status invalid for lifecycle evidence, or a missing or
	// corrupt lifecycle epoch.
	ReadRootSpaceLifecycleInSession(context.Context, dal.ReadSession, coretypes.SpaceID) (RootSpaceLifecycleSnapshot, error)

	// TransitionRootSpaceStatus atomically authenticates a current Space
	// owner/admin, checks the actual current status, and rotates the lifecycle
	// epoch only for an active<->archived transition. Repeating the current
	// status is a no-op that preserves the epoch. An archived root may be
	// restored by its current owner/admin without requiring the root itself to
	// be active.
	TransitionRootSpaceStatus(facade.ContextWithUser, RootSpaceStatusTransitionRequest) (RootSpaceLifecycleSnapshot, error)

	// PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction plans the
	// metadata-only first epoch for a legacy root with no epoch. It reads
	// through the caller's transaction and writes nothing. A missing epoch is
	// replaced with a fresh cryptographically random epoch, never a value
	// derived from the Space's stable identity, so losing lifecycle metadata
	// cannot revive an earlier admission identity. If the root already has a
	// valid epoch the plan is a no-op and preserves it; a corrupt epoch fails
	// closed. Prepare once per distinct root per transaction and share the
	// returned plan with every member of the cohort, applying it once.
	PrepareRootSpaceLegacyLifecycleEnrollmentInTransaction(context.Context, dal.ReadwriteTransaction, RootSpaceLegacyLifecycleEnrollmentRequest) (PreparedRootSpaceLegacyLifecycleEnrollment, error)
}
