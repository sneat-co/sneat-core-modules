package contract4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

const (
	// DefaultNewMemberHistoryWindow is the exact inclusive 7-day history window
	// (604,800 seconds) visible to newly admitted members for shared items.
	DefaultNewMemberHistoryWindow = 604800 * time.Second

	// DefaultHistoryRequestExpiryTTL is the exact 30-day unanswered request
	// expiry duration evaluated on-read and on-event without background sweeps.
	DefaultHistoryRequestExpiryTTL = 30 * 24 * time.Hour

	// DefaultSessionCommentWindow is the exact 7-day window from a session's
	// scheduled end during which session comments may be recorded.
	DefaultSessionCommentWindow = 7 * 24 * time.Hour

	// ErasedContributorPlaceholderText is the content-free placeholder left in
	// check-in slots after contributor erasure.
	ErasedContributorPlaceholderText = "Removed by its author"

	// DefaultHistoryPageSize is the default bounded page size for ReadHistory
	// and ReadHistoryRequests when PageSize is 0.
	DefaultHistoryPageSize = 50

	// MaxHistoryPageSize is the hard upper bound on items returned by one
	// ReadHistory or ReadHistoryRequests call.
	MaxHistoryPageSize = 100

	// DefaultHistoryCleanupBatchLimit is the default bounded batch limit per
	// DeleteHistoryResource or EraseHistoryContributor transaction.
	DefaultHistoryCleanupBatchLimit = 50

	// MaxHistoryCleanupBatchLimit is the hard upper bound on records mutated by
	// a single DeleteHistoryResource or EraseHistoryContributor transaction.
	MaxHistoryCleanupBatchLimit = 100

	// MaxPublicationResourcesPerCheck bounds the number of resources verified in
	// a single AuthorizeHistoryPublication call.
	MaxPublicationResourcesPerCheck = 100
)

var (
	// ErrHistoryNotFound is returned identically for nonexistent direct items,
	// tombstoned items, quarantined items, wrong-lineage items, and unauthorized
	// direct items so callers never leak private-item existence.
	ErrHistoryNotFound = errors.New("history resource not found")

	// ErrHistoryForbidden is returned when an authenticated caller attempts a
	// contributor-only or unauthorized group-level operation.
	ErrHistoryForbidden = fmt.Errorf("%w: history operation forbidden", facade.ErrForbidden)

	// ErrHistoryUnauthorized is returned when caller authentication or session
	// preconditions are missing.
	ErrHistoryUnauthorized = fmt.Errorf("%w: history caller unauthorized", facade.ErrUnauthorized)

	// ErrHistoryInvalidState is returned when an operation violates state
	// invariants (for example duplicate open request, expired request, self
	// request, or ended admission).
	ErrHistoryInvalidState = fmt.Errorf("%w: invalid history state", facade.ErrBadRequest)

	// ErrHistoryConflict is returned on conflicting idempotent replay, tombstone
	// resurrection attempts, or optimistic version mismatches.
	ErrHistoryConflict = fmt.Errorf("%w: history conflict", facade.ErrBadRequest)

	// ErrHistoryStaleAuthority is returned when lineage, lifecycle epoch,
	// authority version, cursor binding, transaction binding, or source
	// generation is stale.
	ErrHistoryStaleAuthority = errors.New("history authority or source generation is stale")

	// ErrHistoryContinuityQuarantined is returned during legacy/migration
	// registration when original owner or lineage continuity is missing or
	// ambiguous. Source bytes are retained and quarantined; ownership is never
	// inferred from current membership.
	ErrHistoryContinuityQuarantined = errors.New("history resource continuity is ambiguous and quarantined")

	// ErrHistoryErasureIncomplete indicates required source, comment, summary,
	// or publication cleanup could not be verified or lacks a cleanup provider.
	ErrHistoryErasureIncomplete = errors.New("history erasure or content cleanup cannot be verified")
)

// HistoryVisibility controls per-item visibility within native history authority.
type HistoryVisibility string

const (
	HistoryVisibilityShared  HistoryVisibility = "shared"
	HistoryVisibilityPrivate HistoryVisibility = "private"
)

// Validate checks that Visibility is canonical.
func (v HistoryVisibility) Validate() error {
	switch v {
	case HistoryVisibilityShared, HistoryVisibilityPrivate:
		return nil
	default:
		return fmt.Errorf("invalid history visibility %q", v)
	}
}

// HistoryResourceKind identifies a registered history resource class.
type HistoryResourceKind string

const (
	HistoryResourceKindCheckIn HistoryResourceKind = "checkin"
	HistoryResourceKindComment HistoryResourceKind = "comment"
	HistoryResourceKindSummary HistoryResourceKind = "summary"
	HistoryResourceKindGeneric HistoryResourceKind = "generic"
)

// Validate checks that ResourceKind is non-empty and canonical.
func (k HistoryResourceKind) Validate() error {
	if strings.TrimSpace(string(k)) == "" {
		return fmt.Errorf("history resource kind is required")
	}
	return nil
}

// HistoryResourceStatus tracks active vs quarantined resource authority state.
type HistoryResourceStatus string

const (
	HistoryResourceStatusActive      HistoryResourceStatus = "active"
	HistoryResourceStatusTombstoned  HistoryResourceStatus = "tombstoned"
	HistoryResourceStatusQuarantined HistoryResourceStatus = "quarantined"
)

// HistoryTombstoneKind distinguishes owner deletion (removed everywhere) from
// contributor erasure (check-in placeholder vs comment removal).
type HistoryTombstoneKind string

const (
	HistoryTombstoneDeleted           HistoryTombstoneKind = "deleted"
	HistoryTombstoneErasedContributor HistoryTombstoneKind = "erased_contributor"
)

// HistoryTombstone records irreversible deletion or contributor erasure.
type HistoryTombstone struct {
	Kind        HistoryTombstoneKind `json:"kind" firestore:"kind"`
	DeletedAt   time.Time            `json:"deletedAt" firestore:"deletedAt"`
	DeletedBy   string               `json:"deletedBy,omitempty" firestore:"deletedBy,omitempty"`
	Placeholder string               `json:"placeholder,omitempty" firestore:"placeholder,omitempty"`
}

// HistoryResourcePolicy declares trusted in-process policy for a resource kind.
// Callers never pass authorization booleans per request.
type HistoryResourcePolicy struct {
	Kind                    HistoryResourceKind `json:"kind"`
	DefaultVisibility       HistoryVisibility   `json:"defaultVisibility"`
	NewMemberHistoryWindow  time.Duration       `json:"newMemberHistoryWindow"`
	RequestExpiryTTL        time.Duration       `json:"requestExpiryTTL"`
	SessionCommentWindow    time.Duration       `json:"sessionCommentWindow,omitempty"`
	RetainErasureSlotNotice bool                `json:"retainErasureSlotNotice,omitempty"`
	AllowRoleHolderRead     bool                `json:"allowRoleHolderRead,omitempty"`
}

// Validate enforces whole-microsecond durations and valid defaults.
func (p HistoryResourcePolicy) Validate() error {
	if err := p.Kind.Validate(); err != nil {
		return err
	}
	if p.DefaultVisibility != "" {
		if err := p.DefaultVisibility.Validate(); err != nil {
			return err
		}
	}
	for name, d := range map[string]time.Duration{
		"newMemberHistoryWindow": p.NewMemberHistoryWindow,
		"requestExpiryTTL":       p.RequestExpiryTTL,
		"sessionCommentWindow":   p.SessionCommentWindow,
	} {
		if d < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
		if d%time.Microsecond != 0 {
			return fmt.Errorf("%s must be in whole microseconds", name)
		}
	}
	return nil
}

// HistoryResource is the canonical native authority projection for one history item.
type HistoryResource struct {
	SpaceID                        coretypes.SpaceID     `json:"spaceID"`
	LineageID                      string                `json:"lineageId"`
	ResourceID                     string                `json:"resourceID"`
	Kind                           HistoryResourceKind   `json:"kind"`
	ContributorUID                 string                `json:"contributorUID,omitempty"`
	ContributorAccountContinuityID string                `json:"contributorAccountContinuityId,omitempty"`
	ContributorContactID           string                `json:"contributorContactID,omitempty"`
	SourceRef                      string                `json:"sourceRef,omitempty"`
	SourceVersion                  string                `json:"sourceVersion,omitempty"`
	CreatedAt                      time.Time             `json:"createdAt"`
	UpdatedAt                      time.Time             `json:"updatedAt"`
	Visibility                     HistoryVisibility     `json:"visibility"`
	Status                         HistoryResourceStatus `json:"status"`
	Tombstone                      *HistoryTombstone     `json:"tombstone,omitempty"`
	QuarantineReason               string                `json:"quarantineReason,omitempty"`
	AuthorityVersion               int                   `json:"authorityVersion"`
}

// HistoryMigrationProvenance carries trusted legacy migration metadata for
// RegisterHistoryResource. Original contributor/account continuity must be
// proved by the owned source snapshot and live canonical UserDbo in the same
// transaction, never by a caller-asserted owner UID string. Missing or
// ambiguous continuity quarantines the resource.
type HistoryMigrationProvenance struct {
	SystemPrincipal     *VerifySystemPrincipalParams `json:"-"`
	SourceIdentity      string                       `json:"sourceIdentity"`
	AmbiguousContinuity bool                         `json:"ambiguousContinuity,omitempty"`
	QuarantineReason    string                       `json:"quarantineReason,omitempty"`
}

// RegisterHistoryResourceRequest registers a new or idempotently replayed
// history resource in the same read-write transaction as source persistence.
type RegisterHistoryResourceRequest struct {
	SpaceID              coretypes.SpaceID           `json:"spaceID"`
	ExpectedLineageID    string                      `json:"expectedLineageId,omitempty"`
	ResourceID           string                      `json:"resourceID"`
	Kind                 HistoryResourceKind         `json:"kind"`
	ActorUID             string                      `json:"actorUID"`
	ContributorUID       string                      `json:"contributorUID"`
	ContributorContactID string                      `json:"contributorContactID,omitempty"`
	SourceRef            string                      `json:"sourceRef"`
	SourceVersion        string                      `json:"sourceVersion"`
	CreatedAt            time.Time                   `json:"createdAt"`
	Now                  time.Time                   `json:"now,omitempty"`
	InitialVisibility    HistoryVisibility           `json:"initialVisibility,omitempty"`
	RoomOpenedAt         *time.Time                  `json:"roomOpenedAt,omitempty"`
	SessionScheduledEnd  *time.Time                  `json:"sessionScheduledEnd,omitempty"`
	Migration            *HistoryMigrationProvenance `json:"-"`
}

// PreparedHistoryRegistration completes a two-phase resource registration after
// all transaction reads have succeeded.
type PreparedHistoryRegistration interface {
	Resource() HistoryResource
	Quarantined() bool
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// HistoryAdmissionStatus represents whether a member admission is active or ended.
type HistoryAdmissionStatus string

const (
	HistoryAdmissionActive HistoryAdmissionStatus = "active"
	HistoryAdmissionEnded  HistoryAdmissionStatus = "ended"
)

// HistoryAdmission binds a viewer's native account incarnation, contact, and
// membership/binding generations to an exact AdmittedAt instant in one original
// Space lineage.
type HistoryAdmission struct {
	SpaceID                   coretypes.SpaceID      `json:"spaceID"`
	LineageID                 string                 `json:"lineageId"`
	AdmissionID               string                 `json:"admissionID"`
	ViewerUID                 string                 `json:"viewerUID"`
	ViewerAccountContinuityID string                 `json:"viewerAccountContinuityId"`
	ContactID                 string                 `json:"contactID"`
	MembershipGeneration      string                 `json:"membershipGeneration"`
	BindingGeneration         string                 `json:"bindingGeneration"`
	AuthorityEventID          string                 `json:"authorityEventID"`
	Status                    HistoryAdmissionStatus `json:"status"`
	AdmittedAt                time.Time              `json:"admittedAt"`
	DepartedAt                *time.Time             `json:"departedAt,omitempty"`
	AuthorityVersion          int                    `json:"authorityVersion"`
}

// BeginHistoryAdmissionRequest starts or idempotently replays a native history
// admission coordinated with trusted Contactus (T06) and reciprocal mutation
// participants in the same read-write transaction.
type BeginHistoryAdmissionRequest struct {
	SpaceID              coretypes.SpaceID            `json:"spaceID"`
	ExpectedLineageID    string                       `json:"expectedLineageId,omitempty"`
	ExpectedGate         string                       `json:"expectedGate,omitempty"`
	AdmissionID          string                       `json:"admissionID,omitempty"`
	ViewerUID            string                       `json:"viewerUID"`
	ContactID            string                       `json:"contactID"`
	SubjectKind          PrivateMembershipSubjectKind `json:"subjectKind,omitempty"`
	Roles                []string                     `json:"roles,omitempty"`
	MembershipGeneration string                       `json:"membershipGeneration"`
	BindingGeneration    string                       `json:"bindingGeneration"`
	AuthorityEventID     string                       `json:"authorityEventID,omitempty"`
	AdmittedAt           time.Time                    `json:"admittedAt"`
}

// PreparedHistoryAdmission applies a prepared admission (and its bound native
// membership participants) after all transaction reads have completed.
type PreparedHistoryAdmission interface {
	Admission() HistoryAdmission
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// EndHistoryAdmissionRequest ends a viewer's active admission, coordinates the
// native departure participants, and atomically revokes received grants and
// closes open requests in the same transaction.
type EndHistoryAdmissionRequest struct {
	SpaceID           coretypes.SpaceID `json:"spaceID"`
	ExpectedLineageID string            `json:"expectedLineageId,omitempty"`
	AdmissionID       string            `json:"admissionID,omitempty"`
	ViewerUID         string            `json:"viewerUID"`
	ContactID         string            `json:"contactID,omitempty"`
	AuthorityEventID  string            `json:"authorityEventID,omitempty"`
	DepartedAt        time.Time         `json:"departedAt"`
}

// PreparedHistoryDeparture applies a prepared departure and grant revocation
// after all transaction reads have completed.
type PreparedHistoryDeparture interface {
	Admission() HistoryAdmission
	RevokedGrantCount() int
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// SetHistoryVisibilityRequest toggles a resource between shared and private.
// Only the authenticated original contributor incarnation may invoke it.
type SetHistoryVisibilityRequest struct {
	SpaceID                  coretypes.SpaceID `json:"spaceID"`
	ExpectedLineageID        string            `json:"expectedLineageId,omitempty"`
	ResourceID               string            `json:"resourceID"`
	ActorUID                 string            `json:"actorUID"`
	TargetVisibility         HistoryVisibility `json:"targetVisibility"`
	ExpectedAuthorityVersion int               `json:"expectedAuthorityVersion,omitempty"`
	ExpectedSourceVersion    string            `json:"expectedSourceVersion,omitempty"`
	Now                      time.Time         `json:"now,omitempty"`
}

// HistoryRequestStatus tracks per-contributor history access request state.
type HistoryRequestStatus string

const (
	HistoryRequestOpen            HistoryRequestStatus = "open"
	HistoryRequestGranted         HistoryRequestStatus = "granted"
	HistoryRequestDeclined        HistoryRequestStatus = "declined"
	HistoryRequestLapsed          HistoryRequestStatus = "lapsed"
	HistoryRequestClosedDeparture HistoryRequestStatus = "closed_departure"
	HistoryRequestClosedErasure   HistoryRequestStatus = "closed_erasure"
)

// HistoryRequest represents a viewer's bounded request to a specific original
// contributor for surviving shared items older than the viewer's 7-day window.
type HistoryRequest struct {
	SpaceID           coretypes.SpaceID    `json:"spaceID"`
	LineageID         string               `json:"lineageId"`
	RequestID         string               `json:"requestID"`
	ContributorUID    string               `json:"contributorUID"`
	ViewerUID         string               `json:"viewerUID"`
	ViewerAdmissionID string               `json:"viewerAdmissionID"`
	Status            HistoryRequestStatus `json:"status"`
	RequestedAt       time.Time            `json:"requestedAt"`
	ExpiresAt         time.Time            `json:"expiresAt"`
	ResolvedAt        *time.Time           `json:"resolvedAt,omitempty"`
	AuthorityVersion  int                  `json:"authorityVersion"`
}

// RequestHistoryAccessRequest opens a per-contributor older-history request.
type RequestHistoryAccessRequest struct {
	SpaceID           coretypes.SpaceID `json:"spaceID"`
	ExpectedLineageID string            `json:"expectedLineageId,omitempty"`
	RequestID         string            `json:"requestID,omitempty"`
	ViewerUID         string            `json:"viewerUID"`
	ContributorUID    string            `json:"contributorUID"`
	Now               time.Time         `json:"now,omitempty"`
}

// HistoryRequestResolutionAction selects grant or decline.
type HistoryRequestResolutionAction string

const (
	HistoryRequestActionGrant   HistoryRequestResolutionAction = "grant"
	HistoryRequestActionDecline HistoryRequestResolutionAction = "decline"
)

// ResolveHistoryRequestInput grants or declines an open HistoryRequest. Only
// the target contributor incarnation may resolve it.
type ResolveHistoryRequestInput struct {
	SpaceID                  coretypes.SpaceID              `json:"spaceID"`
	ExpectedLineageID        string                         `json:"expectedLineageId,omitempty"`
	RequestID                string                         `json:"requestID"`
	ActorUID                 string                         `json:"actorUID"`
	Action                   HistoryRequestResolutionAction `json:"action"`
	ExpectedAuthorityVersion int                            `json:"expectedAuthorityVersion,omitempty"`
	Now                      time.Time                      `json:"now,omitempty"`
}

// HistoryGrantStatus tracks whether a contributor grant is active or revoked.
type HistoryGrantStatus string

const (
	HistoryGrantActive  HistoryGrantStatus = "active"
	HistoryGrantRevoked HistoryGrantStatus = "revoked"
)

// HistoryGrant authorizes one viewer's specific admission to read one
// contributor's surviving shared (never private) items older than the viewer's
// 7-day admission window in one original Space lineage.
type HistoryGrant struct {
	SpaceID           coretypes.SpaceID  `json:"spaceID"`
	LineageID         string             `json:"lineageId"`
	GrantID           string             `json:"grantID"`
	ContributorUID    string             `json:"contributorUID"`
	ViewerUID         string             `json:"viewerUID"`
	ViewerAdmissionID string             `json:"viewerAdmissionID"`
	RequestID         string             `json:"requestID"`
	Status            HistoryGrantStatus `json:"status"`
	GrantedAt         time.Time          `json:"grantedAt"`
	RevokedAt         *time.Time         `json:"revokedAt,omitempty"`
	RevokeReason      string             `json:"revokeReason,omitempty"`
	AuthorityVersion  int                `json:"authorityVersion"`
}

// ResolveHistoryRequestResult returns the updated request and, on grant, the
// active HistoryGrant.
type ResolveHistoryRequestResult struct {
	Request HistoryRequest `json:"request"`
	Grant   *HistoryGrant  `json:"grant,omitempty"`
}

// RevokeHistoryGrantRequest revokes an active contributor HistoryGrant. Only
// the original contributor incarnation may invoke it.
type RevokeHistoryGrantRequest struct {
	SpaceID                  coretypes.SpaceID `json:"spaceID"`
	ExpectedLineageID        string            `json:"expectedLineageId,omitempty"`
	GrantID                  string            `json:"grantID,omitempty"`
	ContributorUID           string            `json:"contributorUID,omitempty"`
	ViewerUID                string            `json:"viewerUID,omitempty"`
	ViewerAdmissionID        string            `json:"viewerAdmissionID,omitempty"`
	ActorUID                 string            `json:"actorUID"`
	ExpectedAuthorityVersion int               `json:"expectedAuthorityVersion,omitempty"`
	Now                      time.Time         `json:"now,omitempty"`
}

// HistoryReadMode selects group-history authorization vs personal-owner lineage
// authorization.
type HistoryReadMode string

const (
	HistoryReadModeGroup         HistoryReadMode = "group"
	HistoryReadModePersonalOwner HistoryReadMode = "personal_owner"
)

// ReadHistoryRequest queries either one direct ResourceID or a bounded filtered
// page in the supplied dal.ReadTransaction.
type ReadHistoryRequest struct {
	SpaceID            coretypes.SpaceID            `json:"spaceID"`
	ExpectedLineageID  string                       `json:"expectedLineageId,omitempty"`
	ViewerUID          string                       `json:"viewerUID"`
	SubjectKind        PrivateMembershipSubjectKind `json:"subjectKind,omitempty"`
	RequiredRole       string                       `json:"requiredRole,omitempty"`
	Mode               HistoryReadMode              `json:"mode,omitempty"`
	ResourceID         string                       `json:"resourceID,omitempty"`
	Kinds              []HistoryResourceKind        `json:"kinds,omitempty"`
	PageSize           int                          `json:"pageSize,omitempty"`
	Cursor             string                       `json:"cursor,omitempty"`
	AllowArchivedSpace bool                         `json:"allowArchivedSpace,omitempty"`
	Now                time.Time                    `json:"now,omitempty"`
}

// HistoryItemView is an authorized history item or content-free erasure slot
// placeholder returned by ReadHistory.
type HistoryItemView struct {
	SpaceID              coretypes.SpaceID   `json:"spaceID"`
	LineageID            string              `json:"lineageId"`
	ResourceID           string              `json:"resourceID"`
	Kind                 HistoryResourceKind `json:"kind"`
	ContributorUID       string              `json:"contributorUID,omitempty"`
	ContributorContactID string              `json:"contributorContactID,omitempty"`
	CreatedAt            time.Time           `json:"createdAt"`
	Visibility           HistoryVisibility   `json:"visibility,omitempty"`
	SourceRef            string              `json:"sourceRef,omitempty"`
	SourceVersion        string              `json:"sourceVersion,omitempty"`
	SourcePayload        any                 `json:"sourcePayload,omitempty"`
	ErasedPlaceholder    bool                `json:"erasedPlaceholder,omitempty"`
	PlaceholderText      string              `json:"placeholderText,omitempty"`
	AuthorityVersion     int                 `json:"authorityVersion"`
}

// EarlierHistoryMonthCount aggregates older ungranted shared items for a single
// contributor and UTC YYYY-MM month without exposing text or private counts.
type EarlierHistoryMonthCount struct {
	Month string `json:"month"`
	Count int    `json:"count"`
}

// EarlierHistorySummary reports metadata-only counts of surviving shared (never
// private) items older than the viewer's 7-day window per contributor.
type EarlierHistorySummary struct {
	ContributorUID string                     `json:"contributorUID"`
	TotalShared    int                        `json:"totalShared"`
	Months         []EarlierHistoryMonthCount `json:"months"`
	HasOpenRequest bool                       `json:"hasOpenRequest"`
	OpenRequestID  string                     `json:"openRequestID,omitempty"`
	CanRequest     bool                       `json:"canRequest"`
}

// ReadHistoryResult contains authorized items, metadata-only earlier-item
// summaries, and an opaque bound continuation cursor when more records remain.
type ReadHistoryResult struct {
	LineageID        string                  `json:"lineageId"`
	LifecycleEpoch   string                  `json:"lifecycleEpoch"`
	Items            []HistoryItemView       `json:"items"`
	EarlierSummaries []EarlierHistorySummary `json:"earlierSummaries,omitempty"`
	NextCursor       string                  `json:"nextCursor,omitempty"`
}

// HistoryRequestQueryRole selects contributor Pending Decisions vs viewer's own
// requests.
type HistoryRequestQueryRole string

const (
	HistoryRequestRoleContributor HistoryRequestQueryRole = "contributor"
	HistoryRequestRoleViewer      HistoryRequestQueryRole = "viewer"
)

// ReadHistoryRequestsQuery reads bounded open/resolved history requests in the
// supplied dal.ReadTransaction, evaluating 30-day expiry on-read with no sweep.
type ReadHistoryRequestsQuery struct {
	SpaceID           coretypes.SpaceID       `json:"spaceID"`
	ExpectedLineageID string                  `json:"expectedLineageId,omitempty"`
	ActorUID          string                  `json:"actorUID"`
	Role              HistoryRequestQueryRole `json:"role"`
	IncludeResolved   bool                    `json:"includeResolved,omitempty"`
	PageSize          int                     `json:"pageSize,omitempty"`
	Cursor            string                  `json:"cursor,omitempty"`
	Now               time.Time               `json:"now,omitempty"`
}

// ReadHistoryRequestsResult returns bounded history requests for the caller.
type ReadHistoryRequestsResult struct {
	LineageID  string           `json:"lineageId"`
	Requests   []HistoryRequest `json:"requests"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

// HistoryPublicationAudienceMode distinguishes broad Space projections from
// explicit verified-recipient projections.
type HistoryPublicationAudienceMode string

const (
	HistoryPublicationAudienceBroadSpace         HistoryPublicationAudienceMode = "broad_space"
	HistoryPublicationAudienceExplicitRecipients HistoryPublicationAudienceMode = "explicit_recipients"
)

// HistoryPublicationResourceExpectation pins exact expected source reference,
// source version, storage generation, and authority version for one resource
// included in a derived publication or projection. Missing expectations are
// refused; ResourceID alone can never restamp arbitrary content.
type HistoryPublicationResourceExpectation struct {
	ResourceID               string `json:"resourceID"`
	ExpectedSourceRef        string `json:"expectedSourceRef"`
	ExpectedSourceVersion    string `json:"expectedSourceVersion"`
	ExpectedStorageGen       string `json:"expectedStorageGeneration"`
	ExpectedAuthorityVersion int    `json:"expectedAuthorityVersion"`
}

// Validate checks that all exact provenance expectations are present.
func (e HistoryPublicationResourceExpectation) Validate() error {
	if strings.TrimSpace(e.ResourceID) == "" {
		return fmt.Errorf("resourceID is required")
	}
	if strings.TrimSpace(e.ExpectedSourceRef) == "" {
		return fmt.Errorf("expectedSourceRef is required for resource %q", e.ResourceID)
	}
	if strings.TrimSpace(e.ExpectedSourceVersion) == "" {
		return fmt.Errorf("expectedSourceVersion is required for resource %q", e.ResourceID)
	}
	if strings.TrimSpace(e.ExpectedStorageGen) == "" {
		return fmt.Errorf("expectedStorageGeneration is required for resource %q", e.ResourceID)
	}
	if e.ExpectedAuthorityVersion < 1 {
		return fmt.Errorf("expectedAuthorityVersion >= 1 is required for resource %q", e.ResourceID)
	}
	return nil
}

// AuthorizeHistoryPublicationRequest verifies original lineage, current
// LifecycleEpoch, resource authority, live source content/storage generation,
// and complete audience entitlement in the owning dal.ReadwriteTransaction.
type AuthorizeHistoryPublicationRequest struct {
	SpaceID                coretypes.SpaceID                       `json:"spaceID"`
	ExpectedLineageID      string                                  `json:"expectedLineageId"`
	ExpectedLifecycleEpoch string                                  `json:"expectedLifecycleEpoch"`
	AudienceMode           HistoryPublicationAudienceMode          `json:"audienceMode"`
	RecipientUIDs          []string                                `json:"recipientUIDs,omitempty"`
	Resources              []HistoryPublicationResourceExpectation `json:"resources"`
	Now                    time.Time                               `json:"now,omitempty"`
}

// HistoryPublicationResourceBinding records the verified state of one resource
// inside a Core-minted HistoryPublicationProof.
type HistoryPublicationResourceBinding struct {
	ResourceID        string `json:"resourceID"`
	SourceRef         string `json:"sourceRef"`
	SourceVersion     string `json:"sourceVersion"`
	StorageGeneration string `json:"storageGeneration"`
	AuthorityVersion  int    `json:"authorityVersion"`
}

// HistoryPublicationProofClaims carries the canonical publication fields sealed
// into an immutable, transaction-bound HistoryPublicationProof by CoreProofMinter.
type HistoryPublicationProofClaims struct {
	SpaceID           coretypes.SpaceID                   `json:"spaceID"`
	LineageID         string                              `json:"lineageId"`
	LifecycleEpoch    string                              `json:"lifecycleEpoch"`
	AudienceMode      HistoryPublicationAudienceMode      `json:"audienceMode"`
	AudienceDigest    string                              `json:"audienceDigest"`
	RecipientUIDs     []string                            `json:"recipientUIDs,omitempty"`
	Resources         []HistoryPublicationResourceBinding `json:"resources"`
	IssuedAt          time.Time                           `json:"issuedAt"`
	OwningTransaction dal.ReadwriteTransaction            `json:"-"`
}

// ValidateShape checks structural invariants of HistoryPublicationProofClaims.
func (c HistoryPublicationProofClaims) ValidateShape() error {
	if coretypes.ValidateSpaceID(c.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	if !IsCanonicalSpaceLineageID(c.LineageID) {
		return fmt.Errorf("invalid lineageId")
	}
	if !isCanonicalRootSpaceLifecycleEpoch(c.LifecycleEpoch) {
		return fmt.Errorf("invalid lifecycleEpoch")
	}
	switch c.AudienceMode {
	case HistoryPublicationAudienceBroadSpace:
		if len(c.RecipientUIDs) > 0 {
			return fmt.Errorf("broad_space publication proof cannot carry recipientUIDs")
		}
	case HistoryPublicationAudienceExplicitRecipients:
		if len(c.RecipientUIDs) == 0 {
			return fmt.Errorf("explicit_recipients publication proof requires recipientUIDs")
		}
		for _, u := range c.RecipientUIDs {
			if strings.TrimSpace(u) == "" {
				return fmt.Errorf("empty recipientUID in publication proof")
			}
		}
	default:
		return fmt.Errorf("invalid audienceMode %q", c.AudienceMode)
	}
	if strings.TrimSpace(c.AudienceDigest) == "" {
		return fmt.Errorf("audienceDigest is required")
	}
	if len(c.Resources) == 0 {
		return fmt.Errorf("at least one resource binding is required")
	}
	for _, r := range c.Resources {
		if strings.TrimSpace(r.ResourceID) == "" ||
			strings.TrimSpace(r.SourceRef) == "" ||
			strings.TrimSpace(r.SourceVersion) == "" ||
			strings.TrimSpace(r.StorageGeneration) == "" ||
			r.AuthorityVersion < 1 {
			return fmt.Errorf("incomplete resource binding for %q", r.ResourceID)
		}
	}
	if c.IssuedAt.IsZero() {
		return fmt.Errorf("issuedAt is required")
	}
	return nil
}

type sealedHistoryPublicationProof struct {
	spaceID        coretypes.SpaceID
	lineageID      string
	lifecycleEpoch string
	audienceMode   HistoryPublicationAudienceMode
	audienceDigest string
	recipientUIDs  []string
	resources      []HistoryPublicationResourceBinding
	issuedAt       time.Time
	owningTx       dal.ReadwriteTransaction
	seal           *coreProofSeal
}

func (s *sealedHistoryPublicationProof) toClaims() HistoryPublicationProofClaims {
	if s == nil {
		return HistoryPublicationProofClaims{}
	}
	return HistoryPublicationProofClaims{
		SpaceID:        s.spaceID,
		LineageID:      s.lineageID,
		LifecycleEpoch: s.lifecycleEpoch,
		AudienceMode:   s.audienceMode,
		AudienceDigest: s.audienceDigest,
		RecipientUIDs:  slices.Clone(s.recipientUIDs),
		Resources:      slices.Clone(s.resources),
		IssuedAt:       s.issuedAt,
	}
}

// SealHistoryPublicationProof mints an immutable, transaction-bound
// HistoryPublicationProof using the Core-exclusive minter.
func (m CoreProofMinter) SealHistoryPublicationProof(claims HistoryPublicationProofClaims) (HistoryPublicationProof, error) {
	if m.seal != activeCoreProofSeal {
		return HistoryPublicationProof{}, fmt.Errorf("%w: uninitialized CoreProofMinter", facade.ErrForbidden)
	}
	if err := validateHistoryPublicationClaims(claims, claims.OwningTransaction); err != nil {
		return HistoryPublicationProof{}, err
	}
	return HistoryPublicationProof{
		canonical: &sealedHistoryPublicationProof{
			spaceID:        claims.SpaceID,
			lineageID:      claims.LineageID,
			lifecycleEpoch: claims.LifecycleEpoch,
			audienceMode:   claims.AudienceMode,
			audienceDigest: claims.AudienceDigest,
			recipientUIDs:  slices.Clone(claims.RecipientUIDs),
			resources:      slices.Clone(claims.Resources),
			issuedAt:       claims.IssuedAt,
			owningTx:       claims.OwningTransaction,
			seal:           m.seal,
		},
	}, nil
}

func validateHistoryPublicationClaims(claims HistoryPublicationProofClaims, tx dal.ReadwriteTransaction) error {
	if tx == nil || isNilReflectValue(reflect.ValueOf(tx)) {
		return fmt.Errorf("%w: owning write transaction is required to seal publication proof", ErrHistoryStaleAuthority)
	}
	return claims.ValidateShape()
}

// HistoryPublicationProof is an immutable, transaction-bound Core-minted proof
// authorizing a specific derived publication for a verified lineage, epoch,
// audience, and exact set of resource/source/storage versions inside the
// exact write transaction that authorized it.
type HistoryPublicationProof struct {
	canonical *sealedHistoryPublicationProof
}

func (p HistoryPublicationProof) SpaceID() coretypes.SpaceID {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.spaceID
}

func (p HistoryPublicationProof) LineageID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.lineageID
}

func (p HistoryPublicationProof) LifecycleEpoch() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.lifecycleEpoch
}

func (p HistoryPublicationProof) AudienceMode() HistoryPublicationAudienceMode {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.audienceMode
}

func (p HistoryPublicationProof) AudienceDigest() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.audienceDigest
}

func (p HistoryPublicationProof) RecipientUIDs() []string {
	if p.canonical == nil {
		return nil
	}
	return slices.Clone(p.canonical.recipientUIDs)
}

func (p HistoryPublicationProof) Resources() []HistoryPublicationResourceBinding {
	if p.canonical == nil {
		return nil
	}
	return slices.Clone(p.canonical.resources)
}

func (p HistoryPublicationProof) IssuedAt() time.Time {
	if p.canonical == nil {
		return time.Time{}
	}
	return p.canonical.issuedAt
}

// Claims returns a defensive copy of the publication proof's claims (excluding
// the unexportable owning transaction handle).
func (p HistoryPublicationProof) Claims() HistoryPublicationProofClaims {
	return p.canonical.toClaims()
}

// IsVerifiedByCore reports whether the publication proof was genuinely minted
// by Core for an owning write transaction.
func (p HistoryPublicationProof) IsVerifiedByCore() bool {
	return p.canonical != nil &&
		p.canonical.seal == activeCoreProofSeal &&
		p.canonical.owningTx != nil &&
		!isNilReflectValue(reflect.ValueOf(p.canonical.owningTx)) &&
		p.canonical.toClaims().ValidateShape() == nil
}

// Validate checks Core minting seal, owning-transaction presence, and structural fields.
func (p HistoryPublicationProof) Validate() error {
	if p.canonical == nil || p.canonical.seal != activeCoreProofSeal {
		return fmt.Errorf("%w: unverified history publication proof", ErrHistoryForbidden)
	}
	return validateHistoryPublicationClaims(p.canonical.toClaims(), p.canonical.owningTx)
}

// ValidateForTransaction verifies the proof and confirms that tx is the exact
// ReadwriteTransaction instance for which the proof was minted.
func (p HistoryPublicationProof) ValidateForTransaction(tx dal.ReadwriteTransaction) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if !sameTransactionIdentity(p.canonical.owningTx, tx) {
		return fmt.Errorf("%w: history publication proof cannot be reused across transactions", ErrHistoryStaleAuthority)
	}
	return nil
}

// ValidateShape checks structural invariants of the proof's claims.
func (p HistoryPublicationProof) ValidateShape() error {
	return p.canonical.toClaims().ValidateShape()
}

// MarshalJSON serializes a Core-verified publication proof's claims for inspection.
func (p HistoryPublicationProof) MarshalJSON() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(p.canonical.toClaims())
}

// UnmarshalJSON always clears any existing seal on the receiver and rejects
// deserialization so JSON payloads can never mint or mutate a Core proof.
func (p *HistoryPublicationProof) UnmarshalJSON(_ []byte) error {
	if p != nil {
		*p = HistoryPublicationProof{}
	}
	return fmt.Errorf("%w: history publication proof cannot be unmarshaled", ErrHistoryForbidden)
}

// DeleteHistoryResourceRequest deletes one contributor-owned history resource,
// writes a permanent tombstone, and coordinates bounded derived-copy cleanup.
type DeleteHistoryResourceRequest struct {
	SpaceID                  coretypes.SpaceID `json:"spaceID"`
	ExpectedLineageID        string            `json:"expectedLineageId,omitempty"`
	ResourceID               string            `json:"resourceID"`
	ActorUID                 string            `json:"actorUID"`
	Mode                     HistoryReadMode   `json:"mode,omitempty"`
	ExpectedAuthorityVersion int               `json:"expectedAuthorityVersion,omitempty"`
	ExpectedSourceVersion    string            `json:"expectedSourceVersion,omitempty"`
	CleanupBatchLimit        int               `json:"cleanupBatchLimit,omitempty"`
	Now                      time.Time         `json:"now,omitempty"`
}

// DeleteHistoryResourceResult reports tombstone status and whether all source
// and derived copies have been deleted.
type DeleteHistoryResourceResult struct {
	ResourceID            string `json:"resourceID"`
	Tombstoned            bool   `json:"tombstoned"`
	CleanupComplete       bool   `json:"cleanupComplete"`
	RemainingCleanupCount int    `json:"remainingCleanupCount"`
	AuthorityVersion      int    `json:"authorityVersion"`
}

// EraseHistoryContributorRequest executes bounded contributor erasure across
// resources, comments, saved summary lines, grants, requests, and derived
// copies. Complete is never true while required copies remain.
type EraseHistoryContributorRequest struct {
	// Explicit original incarnation; self-erasure derives and cross-checks it.
	TargetAccountContinuityID string `json:"targetAccountContinuityId,omitempty"`
	// System erasure must identify a persisted native admission proving the target.
	TargetAdmissionID string                       `json:"targetAdmissionID,omitempty"`
	SpaceID           coretypes.SpaceID            `json:"spaceID"`
	ExpectedLineageID string                       `json:"expectedLineageId,omitempty"`
	ContributorUID    string                       `json:"contributorUID"`
	ActorUID          string                       `json:"actorUID"`
	SystemPrincipal   *VerifySystemPrincipalParams `json:"-"`
	BatchLimit        int                          `json:"batchLimit,omitempty"`
	Now               time.Time                    `json:"now,omitempty"`
}

// EraseHistoryContributorResult reports bounded erasure progress and completion.
type EraseHistoryContributorResult struct {
	LineageID             string `json:"lineageId"`
	ContributorUID        string `json:"contributorUID"`
	ErasedResourceCount   int    `json:"erasedResourceCount"`
	RevokedGrantCount     int    `json:"revokedGrantCount"`
	ClosedRequestCount    int    `json:"closedRequestCount"`
	RemainingCleanupCount int    `json:"remainingCleanupCount"`
	Complete              bool   `json:"complete"`
}

// HistorySourceSnapshot represents live owned source metadata read in the same
// dal.ReadTransaction through a trusted source participant so registration,
// reads, and publication cross-check original contributor/account continuity,
// lineage, kind, privacy, and authoritative creation/session timestamps.
type HistorySourceSnapshot struct {
	SpaceID                      coretypes.SpaceID   `json:"spaceID"`
	LineageID                    string              `json:"lineageId"`
	ResourceID                   string              `json:"resourceID"`
	Kind                         HistoryResourceKind `json:"kind"`
	OriginalContributorUID       string              `json:"originalContributorUID"`
	OriginalAccountContinuityID  string              `json:"originalAccountContinuityId"`
	OriginalContributorContactID string              `json:"originalContributorContactID,omitempty"`
	SourceIdentity               string              `json:"sourceIdentity,omitempty"`
	SourceRef                    string              `json:"sourceRef"`
	SourceVersion                string              `json:"sourceVersion"`
	StorageGeneration            string              `json:"storageGeneration"`
	CreatedAt                    time.Time           `json:"createdAt"`
	Visibility                   HistoryVisibility   `json:"visibility"`
	RoomOpenedAt                 *time.Time          `json:"roomOpenedAt,omitempty"`
	SessionScheduledEnd          *time.Time          `json:"sessionScheduledEnd,omitempty"`
	Payload                      any                 `json:"payload,omitempty"`
	StagingOrUnproven            bool                `json:"stagingOrUnproven,omitempty"`
	AmbiguousContinuity          bool                `json:"ambiguousContinuity,omitempty"`
}

// PreparedHistoryContentMutation applies source/summary/publication mutations
// prepared during the read phase of a ReadwriteTransaction.
type PreparedHistoryContentMutation interface {
	UpdatedSourceVersion() string
	RemainingCopies() int
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// PreparedHistoryResourceVersionUpdates may be implemented by a
// PreparedHistoryContentMutation (such as contributor erasure scrubbing a
// multi-author session summary) so surviving native HistoryResource records
// advance their SourceVersion and AuthorityVersion atomically in the same transaction.
type PreparedHistoryResourceVersionUpdates interface {
	UpdatedResourceSourceVersions() map[string]string
}

// HistoryContributorErasureTarget is the verified immutable contributor
// incarnation whose source, saved summary lines and publication copies may be
// erased. A source owner must filter by BOTH fields before bounding a batch.
type HistoryContributorErasureTarget struct {
	ContributorUID      string `json:"contributorUID"`
	AccountContinuityID string `json:"accountContinuityId"`
}

// HistorySourceParticipant is injected by trusted composition so real source
// content versions, ownership/privacy/time provenance, derived summaries,
// comments, and publication projections participate in the same transaction
// without Core importing product schemas.
type HistorySourceParticipant interface {
	ReadSourceVersionInSession(
		ctx context.Context,
		tx dal.ReadTransaction,
		spaceID coretypes.SpaceID,
		lineageID string,
		resourceID string,
		sourceRef string,
	) (HistorySourceSnapshot, error)

	PrepareVisibilityChangeInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		spaceID coretypes.SpaceID,
		lineageID string,
		resource HistoryResource,
		targetVisibility HistoryVisibility,
	) (PreparedHistoryContentMutation, error)

	PrepareGrantInvalidationInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		spaceID coretypes.SpaceID,
		lineageID string,
		contributorUID string,
		viewerUID string,
	) (PreparedHistoryContentMutation, error)

	PrepareDeleteResourceContentInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		spaceID coretypes.SpaceID,
		lineageID string,
		resource HistoryResource,
		batchLimit int,
	) (PreparedHistoryContentMutation, error)

	PrepareEraseContributorContentInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		spaceID coretypes.SpaceID,
		lineageID string,
		target HistoryContributorErasureTarget,
		batchLimit int,
	) (PreparedHistoryContentMutation, error)
}

// NativeHistoryAccess is the neutral Core history resource authority, grant,
// admission, read, publication, and deletion/erasure port owned by spaceus.
type NativeHistoryAccess interface {
	PrepareRegisterHistoryResourceInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request RegisterHistoryResourceRequest,
	) (PreparedHistoryRegistration, error)

	RegisterHistoryResource(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request RegisterHistoryResourceRequest,
	) (HistoryResource, error)

	PrepareBeginHistoryAdmissionInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request BeginHistoryAdmissionRequest,
	) (PreparedHistoryAdmission, error)

	BeginHistoryAdmission(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request BeginHistoryAdmissionRequest,
	) (HistoryAdmission, error)

	PrepareEndHistoryAdmissionInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request EndHistoryAdmissionRequest,
	) (PreparedHistoryDeparture, error)

	EndHistoryAdmission(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request EndHistoryAdmissionRequest,
	) (HistoryAdmission, error)

	SetItemVisibility(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request SetHistoryVisibilityRequest,
	) (HistoryResource, error)

	RequestHistoryAccess(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request RequestHistoryAccessRequest,
	) (HistoryRequest, error)

	ResolveHistoryRequest(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request ResolveHistoryRequestInput,
	) (ResolveHistoryRequestResult, error)

	RevokeHistoryGrant(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request RevokeHistoryGrantRequest,
	) (HistoryGrant, error)

	ReadHistory(
		ctx context.Context,
		tx dal.ReadTransaction,
		request ReadHistoryRequest,
	) (ReadHistoryResult, error)

	ReadHistoryRequests(
		ctx context.Context,
		tx dal.ReadTransaction,
		query ReadHistoryRequestsQuery,
	) (ReadHistoryRequestsResult, error)

	AuthorizeHistoryPublication(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request AuthorizeHistoryPublicationRequest,
	) (HistoryPublicationProof, error)

	VerifyHistoryPublicationInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		proof HistoryPublicationProof,
		now time.Time,
	) error

	DeleteHistoryResource(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request DeleteHistoryResourceRequest,
	) (DeleteHistoryResourceResult, error)

	EraseHistoryContributor(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request EraseHistoryContributorRequest,
	) (EraseHistoryContributorResult, error)
}
