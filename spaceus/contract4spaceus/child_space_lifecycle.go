package contract4spaceus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var (
	// ErrChildSpaceLifecycleUnavailable means the child Space is missing,
	// unreadable, not a child Space, in a non-lifecycle status, or carries a
	// missing or corrupt lifecycle epoch. Callers must fail closed.
	ErrChildSpaceLifecycleUnavailable = errors.New("child space lifecycle is unavailable")

	// ErrSpaceLineageUnavailable means the Space has no canonical original
	// lineage identifier or carries a corrupt lineage value. Callers must fail
	// closed; legacy Spaces require explicit trusted native lineage enrollment.
	ErrSpaceLineageUnavailable = errors.New("space original lineage is unavailable")

	// ErrSpaceLineageMismatch means the Space's current lineage does not match
	// the expected original Space lineage (for example after Space recreation at
	// a reused SpaceID).
	ErrSpaceLineageMismatch = errors.New("space original lineage mismatch")
)

// SpaceLifecycleAndLineageSnapshot is the typed, read-only native lifecycle and
// original-lineage snapshot read from a single supplied native transaction.
//
// LifecycleEpoch rotates on genuine active<->archived transitions and fences
// current writes and publications against archive/restore ABA.
// LineageID is minted once for a Space incarnation, preserved across
// active<->archived transitions of that incarnation, and never inherited by a
// recreated Space even when SpaceID is reused. Neither LifecycleEpoch nor
// SpaceID equality alone authorizes original history.
type SpaceLifecycleAndLineageSnapshot struct {
	SpaceID                      coretypes.SpaceID   `json:"spaceID"`
	ParentSpaceID                coretypes.SpaceID   `json:"parentSpaceID,omitempty"`
	SpaceType                    coretypes.SpaceType `json:"spaceType"`
	InviteGate                   string              `json:"inviteGate,omitempty"`
	Status                       dbmodels.Status     `json:"status"`
	LifecycleEpoch               string              `json:"lifecycleEpoch"`
	LineageID                    string              `json:"lineageId"`
	Version                      int                 `json:"v"`
	CreatedBy                    string              `json:"createdBy,omitempty"`
	CreatedByAccountContinuityID string              `json:"createdByAccountContinuityId,omitempty"`
	CreatedAt                    time.Time           `json:"createdAt,omitempty"`
	UpdatedBy                    string              `json:"updatedBy,omitempty"`
	UpdatedAt                    time.Time           `json:"updatedAt,omitempty"`
}

// Validate refuses a snapshot that is incomplete or unsafe for lifecycle or
// original-lineage checks.
func (v SpaceLifecycleAndLineageSnapshot) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid space identity")
	}
	if v.ParentSpaceID != "" && coretypes.ValidateSpaceID(v.ParentSpaceID) != nil {
		return fmt.Errorf("invalid parent space identity")
	}
	if !coretypes.IsValidSpaceType(v.SpaceType) {
		return fmt.Errorf("invalid space type")
	}
	switch v.Status {
	case dbmodels.StatusActive, dbmodels.StatusArchived:
	default:
		return fmt.Errorf("unsupported space lifecycle status %q", v.Status)
	}
	if !isCanonicalRootSpaceLifecycleEpoch(v.LifecycleEpoch) {
		return fmt.Errorf("invalid space lifecycleEpoch")
	}
	if !isCanonicalRootSpaceLifecycleEpoch(v.LineageID) {
		return fmt.Errorf("invalid space lineageId")
	}
	if v.CreatedByAccountContinuityID != "" && !IsCanonicalAccountContinuityID(v.CreatedByAccountContinuityID) {
		return fmt.Errorf("invalid createdByAccountContinuityId")
	}
	if v.Version < 1 {
		return fmt.Errorf("invalid space version")
	}
	return nil
}

// IsCanonicalSpaceLineageID reports whether lineageID is a canonical 128-bit
// lowercase hexadecimal original Space lineage identifier.
func IsCanonicalSpaceLineageID(lineageID string) bool {
	return isCanonicalRootSpaceLifecycleEpoch(lineageID)
}

// ChildSpaceStatusTransitionRequest asks native Core to transition one child
// Space between active and archived. A genuine transition rotates
// LifecycleEpoch while preserving the child Space's original LineageID.
//
// For system-owned gated child Spaces (P10/P14) that intentionally omit
// user.spaces/spaceIDs briefs, SystemPrincipal supplies the native owning
// system principal parameters verified in the same transaction.
type ChildSpaceStatusTransitionRequest struct {
	SpaceID               coretypes.SpaceID            `json:"spaceID"`
	ExpectedParentSpaceID coretypes.SpaceID            `json:"expectedParentSpaceID,omitempty"`
	ExpectedLineageID     string                       `json:"expectedLineageId,omitempty"`
	TargetStatus          dbmodels.Status              `json:"targetStatus"`
	SystemPrincipal       *VerifySystemPrincipalParams `json:"-"`
}

// Validate checks request shape before storage access.
func (v ChildSpaceStatusTransitionRequest) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid child spaceID")
	}
	if v.ExpectedParentSpaceID != "" && coretypes.ValidateSpaceID(v.ExpectedParentSpaceID) != nil {
		return fmt.Errorf("invalid expectedParentSpaceID")
	}
	if v.ExpectedLineageID != "" && !IsCanonicalSpaceLineageID(v.ExpectedLineageID) {
		return fmt.Errorf("invalid expectedLineageId")
	}
	switch v.TargetStatus {
	case dbmodels.StatusActive, dbmodels.StatusArchived:
		return nil
	default:
		return fmt.Errorf("unsupported child space lifecycle target status %q", v.TargetStatus)
	}
}

// SpaceLegacyLineageEnrollmentRequest asks native Core to enroll a legacy
// child (or root, when AllowRootSpace is true) Space that predates
// LifecycleEpoch and/or LineageID. Callers cannot supply an epoch or lineage
// value, and a guessed creator UID string alone never authorizes enrollment:
// the caller must be an authenticated native owner manager or verified system
// principal in the same transaction and prove canonical original-owner account
// continuity.
type SpaceLegacyLineageEnrollmentRequest struct {
	SpaceID                          coretypes.SpaceID            `json:"spaceID"`
	ExpectedParentSpaceID            coretypes.SpaceID            `json:"expectedParentSpaceID,omitempty"`
	ActorUID                         string                       `json:"actorUID"`
	ExpectedOwnerUID                 string                       `json:"expectedOwnerUID"`
	ExpectedOwnerAccountContinuityID string                       `json:"expectedOwnerAccountContinuityId"`
	AllowRootSpace                   bool                         `json:"allowRootSpace,omitempty"`
	SystemPrincipal                  *VerifySystemPrincipalParams `json:"-"`
}

// Validate checks enrollment parameters before storage access.
func (v SpaceLegacyLineageEnrollmentRequest) Validate() error {
	if coretypes.ValidateSpaceID(v.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	if !v.AllowRootSpace && v.ExpectedParentSpaceID != "" && coretypes.ValidateSpaceID(v.ExpectedParentSpaceID) != nil {
		return fmt.Errorf("invalid expectedParentSpaceID")
	}
	if v.AllowRootSpace && v.ExpectedParentSpaceID != "" {
		return fmt.Errorf("root space enrollment cannot specify expectedParentSpaceID")
	}
	if strings.TrimSpace(v.ActorUID) == "" {
		return fmt.Errorf("actorUID is required")
	}
	if strings.TrimSpace(v.ExpectedOwnerUID) == "" {
		return fmt.Errorf("expectedOwnerUID is required")
	}
	if !IsCanonicalAccountContinuityID(v.ExpectedOwnerAccountContinuityID) {
		return fmt.Errorf("expectedOwnerAccountContinuityId must be a canonical 128-bit lowercase hex identifier")
	}
	return nil
}

// PreparedSpaceLegacyLineageEnrollment is a two-phase read-before-write
// metadata-only enrollment plan. Prepare performs all reads in the caller's
// transaction; Apply writes only missing lifecycle/lineage metadata and never
// alters membership, roles, or status.
type PreparedSpaceLegacyLineageEnrollment interface {
	Snapshot() SpaceLifecycleAndLineageSnapshot
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// ChildSpaceLifecycleAuthority owns child Space active<->archived transitions,
// same-transaction lifecycle+lineage reads, and trusted legacy child/root
// lineage enrollment.
type ChildSpaceLifecycleAuthority interface {
	// ReadSpaceLifecycleAndLineageInSession reads canonical status,
	// LifecycleEpoch, and LineageID from the supplied native transaction only.
	// Missing, non-lifecycle, or corrupt metadata fails closed.
	ReadSpaceLifecycleAndLineageInSession(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) (SpaceLifecycleAndLineageSnapshot, error)

	// TransitionChildSpaceStatus atomically transitions a child Space between
	// active and archived, rotating LifecycleEpoch while preserving LineageID.
	TransitionChildSpaceStatus(ctx facade.ContextWithUser, request ChildSpaceStatusTransitionRequest) (SpaceLifecycleAndLineageSnapshot, error)

	// TransitionChildSpaceStatusInTransaction executes a child Space status
	// transition inside a caller-supplied read-write transaction.
	TransitionChildSpaceStatusInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, actorUID string, now time.Time, request ChildSpaceStatusTransitionRequest) (SpaceLifecycleAndLineageSnapshot, error)

	// PrepareSpaceLegacyLineageEnrollmentInTransaction plans metadata-only
	// lifecycle/lineage enrollment in the caller's transaction without performing
	// writes until Apply is invoked.
	PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, request SpaceLegacyLineageEnrollmentRequest) (PreparedSpaceLegacyLineageEnrollment, error)
}
