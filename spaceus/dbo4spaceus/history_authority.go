package dbo4spaceus

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

const (
	// HistoryLineagesCollection stores per-incarnation original lineage anchors
	// under spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}.
	HistoryLineagesCollection = "historyLineages"

	// Subcollections nested under one lineage anchor so Space recreation at a
	// reused SpaceID remains isolated at the storage key level and queries use
	// single-field indexes only.
	HistoryResourcesCollection        = "resources"
	HistorySourceLinksCollection      = "sourceLinks"
	HistoryAdmissionsCollection       = "admissions"
	HistoryActiveAdmissionsCollection = "activeAdmissions"
	HistoryRequestsCollection         = "requests"
	HistoryOpenRequestSlotsCollection = "openRequestSlots"
	HistoryGrantsCollection           = "grants"
	HistoryCleanupsCollection         = "cleanups"
)

// ValidateHistoryDocToken ensures a storage key component cannot traverse or
// spoof Firestore path segments.
func ValidateHistoryDocToken(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed != value {
		return fmt.Errorf("%s must be a non-empty trimmed identifier", field)
	}
	if strings.ContainsRune(value, '/') || strings.ContainsRune(value, 0) || value == "." || value == ".." {
		return fmt.Errorf("%s contains invalid path characters", field)
	}
	return nil
}

// HistoryOrderKey encodes (createdAt, resourceID) into a strictly monotonic
// lexicographic key using sign-bit-flipped UTC microseconds so single-field
// ascending queries return exact chronological order across all int64 instants.
func HistoryOrderKey(createdAt time.Time, resourceID string) string {
	micros := createdAt.UTC().UnixMicro()
	sortable := uint64(micros) ^ (uint64(1) << 63)
	return fmt.Sprintf("%016x:%s", sortable, resourceID)
}

// HistorySlotDigest computes a collision-resistant deterministic 64-hex digest
// over length-prefixed components so distinct tuples never alias.
func HistorySlotDigest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// HistoryPairAdmissionSlotID returns the deterministic slot ID for
// (contributorUID, viewerUID, viewerAdmissionID) within a lineage.
func HistoryPairAdmissionSlotID(contributorUID, viewerUID, viewerAdmissionID string) string {
	return HistorySlotDigest("pair-admission-v1", contributorUID, viewerUID, viewerAdmissionID)
}

// HistorySourceLinkID returns the deterministic key ID for a legacy migration
// sourceIdentity within a lineage.
func HistorySourceLinkID(sourceIdentity string) string {
	return HistorySlotDigest("source-link-v1", sourceIdentity)
}

// HistoryResourceCleanupID returns the deterministic cleanup key ID for one
// deleted resource.
func HistoryResourceCleanupID(resourceID string) string {
	return HistorySlotDigest("resource-cleanup-v1", resourceID)
}

// HistoryContributorErasureCleanupID returns the deterministic cleanup key ID
// for contributor erasure within a lineage.
func HistoryContributorErasureCleanupID(contributorUID, accountContinuityID string) string {
	return HistorySlotDigest("contributor-erasure-v2", contributorUID, accountContinuityID)
}

// NewSpaceusExtensionKey returns spaces/{spaceID}/ext/spaceus.
func NewSpaceusExtensionKey(spaceID coretypes.SpaceID) *dalrecord.Key {
	return NewSpaceModuleKey(spaceID, const4spaceus.ExtensionID)
}

// NewHistoryLineageKey returns spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}.
func NewHistoryLineageKey(spaceID coretypes.SpaceID, lineageID string) *dalrecord.Key {
	return dalrecord.NewKeyWithParentAndID(NewSpaceusExtensionKey(spaceID), HistoryLineagesCollection, lineageID)
}

// NewHistorySubcollectionItemKey returns
// spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}/{collection}/{id}.
func NewHistorySubcollectionItemKey(spaceID coretypes.SpaceID, lineageID, collection, id string) *dalrecord.Key {
	return dalrecord.NewKeyWithParentAndID(NewHistoryLineageKey(spaceID, lineageID), collection, id)
}

// HistoryLineageDbo anchors immutable original lineage provenance under
// spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}.
type HistoryLineageDbo struct {
	Version                        int                 `json:"v" firestore:"v"`
	SpaceID                        coretypes.SpaceID   `json:"spaceID" firestore:"spaceID"`
	ParentSpaceID                  coretypes.SpaceID   `json:"parentSpaceID,omitempty" firestore:"parentSpaceID,omitempty"`
	SpaceType                      coretypes.SpaceType `json:"spaceType,omitempty" firestore:"spaceType,omitempty"`
	InviteGate                     string              `json:"inviteGate,omitempty" firestore:"inviteGate,omitempty"`
	LineageID                      string              `json:"lineageId" firestore:"lineageId"`
	OriginOwnerUID                 string              `json:"originOwnerUID" firestore:"originOwnerUID"`
	OriginOwnerAccountContinuityID string              `json:"originOwnerAccountContinuityId,omitempty" firestore:"originOwnerAccountContinuityId,omitempty"`
	EnrollmentMode                 string              `json:"enrollmentMode" firestore:"enrollmentMode"`
	CreatedAt                      time.Time           `json:"createdAt" firestore:"createdAt"`
}

// Validate checks stored lineage anchor integrity.
func (d *HistoryLineageDbo) Validate() error {
	if d == nil || d.Version < 1 {
		return fmt.Errorf("invalid history lineage version")
	}
	if err := ValidateSpaceID(d.SpaceID); err != nil {
		return err
	}
	if d.ParentSpaceID != "" {
		if err := ValidateSpaceID(d.ParentSpaceID); err != nil {
			return err
		}
	}
	if d.SpaceType != "" && !coretypes.IsValidSpaceType(coretypes.CanonicalSpaceType(d.SpaceType)) {
		return fmt.Errorf("invalid history lineage spaceType %q", d.SpaceType)
	}
	if err := ValidateSpaceLineageID(d.LineageID); err != nil {
		return err
	}
	if strings.TrimSpace(d.OriginOwnerUID) == "" {
		return fmt.Errorf("originOwnerUID is required")
	}
	if d.OriginOwnerAccountContinuityID != "" && !contract4spaceus.IsCanonicalAccountContinuityID(d.OriginOwnerAccountContinuityID) {
		return fmt.Errorf("invalid originOwnerAccountContinuityId")
	}
	switch d.EnrollmentMode {
	case "created", "legacy_enrolled":
	default:
		return fmt.Errorf("invalid enrollmentMode %q", d.EnrollmentMode)
	}
	if d.CreatedAt.IsZero() {
		return fmt.Errorf("createdAt is required")
	}
	return nil
}

// HistoryResourceDbo persists server-only resource authority under
// spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}/resources/{resourceID}.
type HistoryResourceDbo struct {
	SpaceID                        coretypes.SpaceID                      `json:"spaceID" firestore:"spaceID"`
	LineageID                      string                                 `json:"lineageId" firestore:"lineageId"`
	ResourceID                     string                                 `json:"resourceID" firestore:"resourceID"`
	OrderKey                       string                                 `json:"orderKey" firestore:"orderKey"`
	Kind                           contract4spaceus.HistoryResourceKind   `json:"kind" firestore:"kind"`
	ContributorUID                 string                                 `json:"contributorUID,omitempty" firestore:"contributorUID,omitempty"`
	ContributorAccountContinuityID string                                 `json:"contributorAccountContinuityId,omitempty" firestore:"contributorAccountContinuityId,omitempty"`
	ContributorContactID           string                                 `json:"contributorContactID,omitempty" firestore:"contributorContactID,omitempty"`
	SourceRef                      string                                 `json:"sourceRef,omitempty" firestore:"sourceRef,omitempty"`
	SourceVersion                  string                                 `json:"sourceVersion,omitempty" firestore:"sourceVersion,omitempty"`
	SourceIdentity                 string                                 `json:"sourceIdentity,omitempty" firestore:"sourceIdentity,omitempty"`
	CreatedAt                      time.Time                              `json:"createdAt" firestore:"createdAt"`
	UpdatedAt                      time.Time                              `json:"updatedAt" firestore:"updatedAt"`
	Visibility                     contract4spaceus.HistoryVisibility     `json:"visibility" firestore:"visibility"`
	Status                         contract4spaceus.HistoryResourceStatus `json:"status" firestore:"status"`
	Tombstone                      *contract4spaceus.HistoryTombstone     `json:"tombstone,omitempty" firestore:"tombstone,omitempty"`
	QuarantineReason               string                                 `json:"quarantineReason,omitempty" firestore:"quarantineReason,omitempty"`
	AuthorityVersion               int                                    `json:"authorityVersion" firestore:"authorityVersion"`
}

// Validate checks stored resource authority invariants.
func (d *HistoryResourceDbo) Validate() error {
	if d == nil {
		return fmt.Errorf("nil history resource")
	}
	if err := ValidateSpaceID(d.SpaceID); err != nil {
		return err
	}
	if err := ValidateSpaceLineageID(d.LineageID); err != nil {
		return err
	}
	if err := ValidateHistoryDocToken("resourceID", d.ResourceID); err != nil {
		return err
	}
	if strings.TrimSpace(d.OrderKey) == "" {
		return fmt.Errorf("orderKey is required")
	}
	if err := d.Kind.Validate(); err != nil {
		return err
	}
	if err := d.Visibility.Validate(); err != nil {
		return err
	}
	switch d.Status {
	case contract4spaceus.HistoryResourceStatusActive:
		if strings.TrimSpace(d.ContributorUID) == "" {
			return fmt.Errorf("contributorUID is required for active history resource")
		}
		if !contract4spaceus.IsCanonicalAccountContinuityID(d.ContributorAccountContinuityID) {
			return fmt.Errorf("canonical contributorAccountContinuityId is required for active history resource")
		}
		if d.Tombstone != nil {
			return fmt.Errorf("active history resource cannot carry tombstone")
		}
	case contract4spaceus.HistoryResourceStatusTombstoned:
		if d.Tombstone == nil {
			return fmt.Errorf("tombstoned history resource requires tombstone")
		}
		if d.ContributorAccountContinuityID != "" && !contract4spaceus.IsCanonicalAccountContinuityID(d.ContributorAccountContinuityID) {
			return fmt.Errorf("invalid contributorAccountContinuityId")
		}
	case contract4spaceus.HistoryResourceStatusQuarantined:
		if strings.TrimSpace(d.QuarantineReason) == "" {
			return fmt.Errorf("quarantined history resource requires quarantineReason")
		}
		if d.ContributorAccountContinuityID != "" && !contract4spaceus.IsCanonicalAccountContinuityID(d.ContributorAccountContinuityID) {
			return fmt.Errorf("invalid contributorAccountContinuityId")
		}
	default:
		return fmt.Errorf("invalid history resource status %q", d.Status)
	}
	if d.CreatedAt.IsZero() || d.UpdatedAt.IsZero() || d.AuthorityVersion < 1 {
		return fmt.Errorf("history resource timestamps and authorityVersion are required")
	}
	return nil
}

// ToContract converts a stored HistoryResourceDbo into contract4spaceus.HistoryResource.
func (d *HistoryResourceDbo) ToContract() contract4spaceus.HistoryResource {
	var ts *contract4spaceus.HistoryTombstone
	if d.Tombstone != nil {
		copied := *d.Tombstone
		ts = &copied
	}
	return contract4spaceus.HistoryResource{
		SpaceID:                        d.SpaceID,
		LineageID:                      d.LineageID,
		ResourceID:                     d.ResourceID,
		Kind:                           d.Kind,
		ContributorUID:                 d.ContributorUID,
		ContributorAccountContinuityID: d.ContributorAccountContinuityID,
		ContributorContactID:           d.ContributorContactID,
		SourceRef:                      d.SourceRef,
		SourceVersion:                  d.SourceVersion,
		CreatedAt:                      d.CreatedAt,
		UpdatedAt:                      d.UpdatedAt,
		Visibility:                     d.Visibility,
		Status:                         d.Status,
		Tombstone:                      ts,
		QuarantineReason:               d.QuarantineReason,
		AuthorityVersion:               d.AuthorityVersion,
	}
}

// HistorySourceLinkDbo persists immutable migration sourceIdentity -> resourceID
// mappings under .../sourceLinks/{sourceLinkID}.
type HistorySourceLinkDbo struct {
	LineageID      string    `json:"lineageId" firestore:"lineageId"`
	SourceIdentity string    `json:"sourceIdentity" firestore:"sourceIdentity"`
	ResourceID     string    `json:"resourceID" firestore:"resourceID"`
	CreatedAt      time.Time `json:"createdAt" firestore:"createdAt"`
}

// HistoryAdmissionDbo persists one native membership admission window under
// .../admissions/{admissionID}.
type HistoryAdmissionDbo struct {
	SpaceID                   coretypes.SpaceID                       `json:"spaceID" firestore:"spaceID"`
	LineageID                 string                                  `json:"lineageId" firestore:"lineageId"`
	AdmissionID               string                                  `json:"admissionID" firestore:"admissionID"`
	ViewerUID                 string                                  `json:"viewerUID" firestore:"viewerUID"`
	ViewerAccountContinuityID string                                  `json:"viewerAccountContinuityId" firestore:"viewerAccountContinuityId"`
	ContactID                 string                                  `json:"contactID" firestore:"contactID"`
	MembershipGeneration      string                                  `json:"membershipGeneration" firestore:"membershipGeneration"`
	BindingGeneration         string                                  `json:"bindingGeneration" firestore:"bindingGeneration"`
	AuthorityEventID          string                                  `json:"authorityEventID" firestore:"authorityEventID"`
	Status                    contract4spaceus.HistoryAdmissionStatus `json:"status" firestore:"status"`
	AdmittedAt                time.Time                               `json:"admittedAt" firestore:"admittedAt"`
	DepartedAt                *time.Time                              `json:"departedAt,omitempty" firestore:"departedAt,omitempty"`
	AuthorityVersion          int                                     `json:"authorityVersion" firestore:"authorityVersion"`
}

// ToContract converts HistoryAdmissionDbo into contract4spaceus.HistoryAdmission.
func (d *HistoryAdmissionDbo) ToContract() contract4spaceus.HistoryAdmission {
	var dep *time.Time
	if d.DepartedAt != nil {
		t := *d.DepartedAt
		dep = &t
	}
	return contract4spaceus.HistoryAdmission{
		SpaceID:                   d.SpaceID,
		LineageID:                 d.LineageID,
		AdmissionID:               d.AdmissionID,
		ViewerUID:                 d.ViewerUID,
		ViewerAccountContinuityID: d.ViewerAccountContinuityID,
		ContactID:                 d.ContactID,
		MembershipGeneration:      d.MembershipGeneration,
		BindingGeneration:         d.BindingGeneration,
		AuthorityEventID:          d.AuthorityEventID,
		Status:                    d.Status,
		AdmittedAt:                d.AdmittedAt,
		DepartedAt:                dep,
		AuthorityVersion:          d.AuthorityVersion,
	}
}

// HistoryActiveAdmissionDbo indexes a viewer's single currently active
// admission under .../activeAdmissions/{viewerUID} for O(1) transactional lookup.
type HistoryActiveAdmissionDbo struct {
	LineageID                 string    `json:"lineageId" firestore:"lineageId"`
	ViewerUID                 string    `json:"viewerUID" firestore:"viewerUID"`
	ViewerAccountContinuityID string    `json:"viewerAccountContinuityId" firestore:"viewerAccountContinuityId"`
	AdmissionID               string    `json:"admissionID" firestore:"admissionID"`
	ContactID                 string    `json:"contactID" firestore:"contactID"`
	MembershipGeneration      string    `json:"membershipGeneration" firestore:"membershipGeneration"`
	BindingGeneration         string    `json:"bindingGeneration" firestore:"bindingGeneration"`
	AuthorityEventID          string    `json:"authorityEventID" firestore:"authorityEventID"`
	UpdatedAt                 time.Time `json:"updatedAt" firestore:"updatedAt"`
}

// HistoryRequestDbo persists a per-contributor history request under
// .../requests/{requestID}.
type HistoryRequestDbo struct {
	SpaceID                        coretypes.SpaceID                     `json:"spaceID" firestore:"spaceID"`
	LineageID                      string                                `json:"lineageId" firestore:"lineageId"`
	RequestID                      string                                `json:"requestID" firestore:"requestID"`
	OrderKey                       string                                `json:"orderKey" firestore:"orderKey"`
	ContributorUID                 string                                `json:"contributorUID" firestore:"contributorUID"`
	ContributorAccountContinuityID string                                `json:"contributorAccountContinuityId,omitempty" firestore:"contributorAccountContinuityId,omitempty"`
	ViewerUID                      string                                `json:"viewerUID" firestore:"viewerUID"`
	ViewerAccountContinuityID      string                                `json:"viewerAccountContinuityId,omitempty" firestore:"viewerAccountContinuityId,omitempty"`
	ViewerAdmissionID              string                                `json:"viewerAdmissionID" firestore:"viewerAdmissionID"`
	Status                         contract4spaceus.HistoryRequestStatus `json:"status" firestore:"status"`
	RequestedAt                    time.Time                             `json:"requestedAt" firestore:"requestedAt"`
	ExpiresAt                      time.Time                             `json:"expiresAt" firestore:"expiresAt"`
	ResolvedAt                     *time.Time                            `json:"resolvedAt,omitempty" firestore:"resolvedAt,omitempty"`
	UpdatedAt                      time.Time                             `json:"updatedAt" firestore:"updatedAt"`
	AuthorityVersion               int                                   `json:"authorityVersion" firestore:"authorityVersion"`
}

// ToContract converts HistoryRequestDbo into contract4spaceus.HistoryRequest,
// evaluating on-read 30-day expiry at now without writing a sweep mutation.
func (d *HistoryRequestDbo) ToContract(now time.Time) contract4spaceus.HistoryRequest {
	status := d.Status
	if status == contract4spaceus.HistoryRequestOpen && !now.IsZero() && !now.Before(d.ExpiresAt) {
		status = contract4spaceus.HistoryRequestLapsed
	}
	var resolved *time.Time
	if d.ResolvedAt != nil {
		t := *d.ResolvedAt
		resolved = &t
	}
	return contract4spaceus.HistoryRequest{
		SpaceID:           d.SpaceID,
		LineageID:         d.LineageID,
		RequestID:         d.RequestID,
		ContributorUID:    d.ContributorUID,
		ViewerUID:         d.ViewerUID,
		ViewerAdmissionID: d.ViewerAdmissionID,
		Status:            status,
		RequestedAt:       d.RequestedAt,
		ExpiresAt:         d.ExpiresAt,
		ResolvedAt:        resolved,
		AuthorityVersion:  d.AuthorityVersion,
	}
}

// HistoryOpenRequestSlotDbo serializes open requests per
// (contributorUID, viewerUID, viewerAdmissionID) under .../openRequestSlots/{slotID}.
type HistoryOpenRequestSlotDbo struct {
	SlotID            string    `json:"slotID" firestore:"slotID"`
	RequestID         string    `json:"requestID" firestore:"requestID"`
	ContributorUID    string    `json:"contributorUID" firestore:"contributorUID"`
	ViewerUID         string    `json:"viewerUID" firestore:"viewerUID"`
	ViewerAdmissionID string    `json:"viewerAdmissionID" firestore:"viewerAdmissionID"`
	ExpiresAt         time.Time `json:"expiresAt" firestore:"expiresAt"`
}

// HistoryGrantDbo persists contributor-granted older-history authority under
// .../grants/{grantID}. ScanKey equals GrantID so bounded multi-batch scans use
// single-field ascending order without composite indexes.
type HistoryGrantDbo struct {
	SpaceID                        coretypes.SpaceID                   `json:"spaceID" firestore:"spaceID"`
	LineageID                      string                              `json:"lineageId" firestore:"lineageId"`
	GrantID                        string                              `json:"grantID" firestore:"grantID"`
	ScanKey                        string                              `json:"scanKey" firestore:"scanKey"`
	ContributorUID                 string                              `json:"contributorUID" firestore:"contributorUID"`
	ContributorAccountContinuityID string                              `json:"contributorAccountContinuityId,omitempty" firestore:"contributorAccountContinuityId,omitempty"`
	ViewerUID                      string                              `json:"viewerUID" firestore:"viewerUID"`
	ViewerAccountContinuityID      string                              `json:"viewerAccountContinuityId,omitempty" firestore:"viewerAccountContinuityId,omitempty"`
	ViewerAdmissionID              string                              `json:"viewerAdmissionID" firestore:"viewerAdmissionID"`
	RequestID                      string                              `json:"requestID" firestore:"requestID"`
	Status                         contract4spaceus.HistoryGrantStatus `json:"status" firestore:"status"`
	GrantedAt                      time.Time                           `json:"grantedAt" firestore:"grantedAt"`
	RevokedAt                      *time.Time                          `json:"revokedAt,omitempty" firestore:"revokedAt,omitempty"`
	RevokeReason                   string                              `json:"revokeReason,omitempty" firestore:"revokeReason,omitempty"`
	AuthorityVersion               int                                 `json:"authorityVersion" firestore:"authorityVersion"`
}

// ToContract converts HistoryGrantDbo into contract4spaceus.HistoryGrant.
func (d *HistoryGrantDbo) ToContract() contract4spaceus.HistoryGrant {
	var rev *time.Time
	if d.RevokedAt != nil {
		t := *d.RevokedAt
		rev = &t
	}
	return contract4spaceus.HistoryGrant{
		SpaceID:           d.SpaceID,
		LineageID:         d.LineageID,
		GrantID:           d.GrantID,
		ContributorUID:    d.ContributorUID,
		ViewerUID:         d.ViewerUID,
		ViewerAdmissionID: d.ViewerAdmissionID,
		RequestID:         d.RequestID,
		Status:            d.Status,
		GrantedAt:         d.GrantedAt,
		RevokedAt:         rev,
		RevokeReason:      d.RevokeReason,
		AuthorityVersion:  d.AuthorityVersion,
	}
}

// HistoryCleanupStatus tracks retained bounded cleanup progress.
type HistoryCleanupStatus string

const (
	HistoryCleanupPending   HistoryCleanupStatus = "pending"
	HistoryCleanupCompleted HistoryCleanupStatus = "completed"
)

// HistoryCleanupDbo persists retained bounded cleanup state so DeleteHistoryResource
// and EraseHistoryContributor preserve exact original source bindings, advance
// cursors past historical inactive rows, and never report completion while
// required authority or content copies remain.
type HistoryCleanupDbo struct {
	CleanupID                 string                               `json:"cleanupID" firestore:"cleanupID"`
	Kind                      string                               `json:"kind" firestore:"kind"`
	SpaceID                   coretypes.SpaceID                    `json:"spaceID" firestore:"spaceID"`
	LineageID                 string                               `json:"lineageId" firestore:"lineageId"`
	TargetResourceID          string                               `json:"targetResourceID,omitempty" firestore:"targetResourceID,omitempty"`
	TargetContributorUID      string                               `json:"targetContributorUID,omitempty" firestore:"targetContributorUID,omitempty"`
	OriginalSourceRef         string                               `json:"originalSourceRef,omitempty" firestore:"originalSourceRef,omitempty"`
	OriginalSourceVersion     string                               `json:"originalSourceVersion,omitempty" firestore:"originalSourceVersion,omitempty"`
	OriginalKind              contract4spaceus.HistoryResourceKind `json:"originalKind,omitempty" firestore:"originalKind,omitempty"`
	OriginalContributorUID    string                               `json:"originalContributorUID,omitempty" firestore:"originalContributorUID,omitempty"`
	OriginalAccountContinuity string                               `json:"originalAccountContinuity,omitempty" firestore:"originalAccountContinuity,omitempty"`
	GrantScanCursor           string                               `json:"grantScanCursor,omitempty" firestore:"grantScanCursor,omitempty"`
	RequestScanCursor         string                               `json:"requestScanCursor,omitempty" firestore:"requestScanCursor,omitempty"`
	GrantsExhausted           bool                                 `json:"grantsExhausted,omitempty" firestore:"grantsExhausted,omitempty"`
	RequestsExhausted         bool                                 `json:"requestsExhausted,omitempty" firestore:"requestsExhausted,omitempty"`
	Status                    HistoryCleanupStatus                 `json:"status" firestore:"status"`
	RemainingCleanupCount     int                                  `json:"remainingCleanupCount" firestore:"remainingCleanupCount"`
	UpdatedAt                 time.Time                            `json:"updatedAt" firestore:"updatedAt"`
	CompletedAt               *time.Time                           `json:"completedAt,omitempty" firestore:"completedAt,omitempty"`
	Version                   int                                  `json:"v" firestore:"v"`
}
