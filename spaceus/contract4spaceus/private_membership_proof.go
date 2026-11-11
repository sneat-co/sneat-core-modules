package contract4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var (
	// ErrPrivateMembershipUnavailable means private-membership continuity cannot
	// be verified because a required native record or trusted continuity
	// participant is missing or unreadable. Callers must fail closed without
	// falling back to user.spaces/spaceIDs.
	ErrPrivateMembershipUnavailable = errors.New("private membership proof is unavailable")

	// ErrPrivateMembershipForbidden means the actor is not an authorized active
	// member or declared role-only holder of the gated Space.
	ErrPrivateMembershipForbidden = fmt.Errorf("%w: private membership denied", facade.ErrForbidden)

	// ErrPrivateMembershipStaleGeneration means expected or cross-checked
	// MembershipGeneration or BindingGeneration does not match live native state.
	ErrPrivateMembershipStaleGeneration = errors.New("private membership generation is stale or mismatched")

	// ErrPrivateMembershipAmbiguous means multiple conflicting contact or
	// reciprocal continuity bindings exist for the actor in the Space.
	ErrPrivateMembershipAmbiguous = errors.New("private membership continuity is ambiguous")

	// ErrPrivateMembershipMerged means the actor's user record is merged,
	// inactive, or blocked by account guard.
	ErrPrivateMembershipMerged = errors.New("private membership user account is merged or inactive")
)

// IsCanonicalAccountContinuityID reports whether id is a canonical 128-bit
// lowercase hexadecimal account-incarnation continuity identifier.
func IsCanonicalAccountContinuityID(id string) bool {
	return isCanonicalRootSpaceLifecycleEpoch(id)
}

// PrivateMembershipSubjectKind distinguishes full private-membership Space
// members from declared role-only holders (such as mentors who hold a Space
// contact role without occupying SpaceDbo.UserIDs).
type PrivateMembershipSubjectKind string

const (
	PrivateMembershipSubjectMember     PrivateMembershipSubjectKind = "member"
	PrivateMembershipSubjectRoleHolder PrivateMembershipSubjectKind = "role_holder"
)

// Validate checks that SubjectKind is one of the canonical values.
func (k PrivateMembershipSubjectKind) Validate() error {
	switch k {
	case PrivateMembershipSubjectMember, PrivateMembershipSubjectRoleHolder:
		return nil
	default:
		return fmt.Errorf("invalid private membership subject kind %q", k)
	}
}

type coreProofSeal struct {
	name string
}

var activeCoreProofSeal = &coreProofSeal{name: "spaceus-core-proof-seal"}

// CoreProofMinter is an unforgeable capability restricted to spaceus/facade4spaceus
// so external packages cannot fabricate PrivateMembershipProof or
// HistoryPublicationProof values.
type CoreProofMinter struct {
	seal *coreProofSeal
}

// ClaimCoreProofMinter grants the Core proof-minting capability exclusively to
// package github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus.
func ClaimCoreProofMinter() (CoreProofMinter, error) {
	pc, _, _, ok := runtime.Caller(1)
	name := ""
	if fn := runtime.FuncForPC(pc); fn != nil {
		name = fn.Name()
	}
	if err := validateCoreProofCaller(ok, name); err != nil {
		return CoreProofMinter{}, err
	}
	return CoreProofMinter{seal: activeCoreProofSeal}, nil
}

// This validates observed caller evidence only. It cannot create a capability;
// ClaimCoreProofMinter obtains its own runtime evidence at the original depth.
func validateCoreProofCaller(ok bool, name string) error {
	if !ok {
		return errors.New("unable to verify caller package for CoreProofMinter")
	}
	if !strings.HasPrefix(name, "github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus.") {
		return fmt.Errorf("%w: CoreProofMinter is restricted to spaceus/facade4spaceus", facade.ErrForbidden)
	}
	return nil
}

// PrivateMembershipProofClaims carries the canonical authority fields sealed
// into an immutable PrivateMembershipProof by CoreProofMinter. Mutating a
// PrivateMembershipProofClaims value never alters an already minted proof and
// never produces a verified proof outside spaceus/facade4spaceus.
type PrivateMembershipProofClaims struct {
	SpaceID              coretypes.SpaceID            `json:"spaceID"`
	ParentSpaceID        coretypes.SpaceID            `json:"parentSpaceID,omitempty"`
	InviteGate           string                       `json:"inviteGate"`
	SpaceStatus          dbmodels.Status              `json:"spaceStatus"`
	LifecycleEpoch       string                       `json:"lifecycleEpoch"`
	LineageID            string                       `json:"lineageId,omitempty"`
	ActorUID             string                       `json:"actorUID"`
	AccountContinuityID  string                       `json:"accountContinuityId"`
	ContactID            string                       `json:"contactID"`
	SubjectKind          PrivateMembershipSubjectKind `json:"subjectKind"`
	Roles                []string                     `json:"roles"`
	MembershipGeneration string                       `json:"membershipGeneration"`
	BindingGeneration    string                       `json:"bindingGeneration"`
	AuthorityEventID     string                       `json:"authorityEventID,omitempty"`
}

// ValidateShape checks the structural fields of PrivateMembershipProofClaims.
func (c PrivateMembershipProofClaims) ValidateShape() error {
	if coretypes.ValidateSpaceID(c.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	if c.ParentSpaceID != "" && coretypes.ValidateSpaceID(c.ParentSpaceID) != nil {
		return fmt.Errorf("invalid parentSpaceID")
	}
	if strings.TrimSpace(c.InviteGate) == "" {
		return fmt.Errorf("inviteGate is required for private membership proof")
	}
	switch c.SpaceStatus {
	case dbmodels.StatusActive, dbmodels.StatusArchived:
	default:
		return fmt.Errorf("unsupported spaceStatus %q", c.SpaceStatus)
	}
	if !isCanonicalRootSpaceLifecycleEpoch(c.LifecycleEpoch) {
		return fmt.Errorf("invalid lifecycleEpoch")
	}
	if c.LineageID != "" && !IsCanonicalSpaceLineageID(c.LineageID) {
		return fmt.Errorf("invalid lineageId")
	}
	if strings.TrimSpace(c.ActorUID) == "" {
		return fmt.Errorf("actorUID is required")
	}
	if !IsCanonicalAccountContinuityID(c.AccountContinuityID) {
		return fmt.Errorf("accountContinuityId is required and must be canonical")
	}
	if strings.TrimSpace(c.ContactID) == "" {
		return fmt.Errorf("contactID is required")
	}
	if err := c.SubjectKind.Validate(); err != nil {
		return err
	}
	if len(c.Roles) == 0 {
		return fmt.Errorf("at least one canonical role is required")
	}
	for _, r := range c.Roles {
		if strings.TrimSpace(r) == "" {
			return fmt.Errorf("empty role in roles")
		}
	}
	if strings.TrimSpace(c.MembershipGeneration) == "" {
		return fmt.Errorf("membershipGeneration is required")
	}
	if strings.TrimSpace(c.BindingGeneration) == "" {
		return fmt.Errorf("bindingGeneration is required")
	}
	return nil
}

type sealedPrivateMembershipProof struct {
	spaceID              coretypes.SpaceID
	parentSpaceID        coretypes.SpaceID
	inviteGate           string
	spaceStatus          dbmodels.Status
	lifecycleEpoch       string
	lineageID            string
	actorUID             string
	accountContinuityID  string
	contactID            string
	subjectKind          PrivateMembershipSubjectKind
	roles                []string
	membershipGeneration string
	bindingGeneration    string
	authorityEventID     string
	seal                 *coreProofSeal
}

func (s *sealedPrivateMembershipProof) toClaims() PrivateMembershipProofClaims {
	if s == nil {
		return PrivateMembershipProofClaims{}
	}
	return PrivateMembershipProofClaims{
		SpaceID:              s.spaceID,
		ParentSpaceID:        s.parentSpaceID,
		InviteGate:           s.inviteGate,
		SpaceStatus:          s.spaceStatus,
		LifecycleEpoch:       s.lifecycleEpoch,
		LineageID:            s.lineageID,
		ActorUID:             s.actorUID,
		AccountContinuityID:  s.accountContinuityID,
		ContactID:            s.contactID,
		SubjectKind:          s.subjectKind,
		Roles:                slices.Clone(s.roles),
		MembershipGeneration: s.membershipGeneration,
		BindingGeneration:    s.bindingGeneration,
		AuthorityEventID:     s.authorityEventID,
	}
}

// SealPrivateMembershipProof mints an immutable, Core-verified
// PrivateMembershipProof from validated claims.
func (m CoreProofMinter) SealPrivateMembershipProof(claims PrivateMembershipProofClaims) (PrivateMembershipProof, error) {
	if m.seal != activeCoreProofSeal {
		return PrivateMembershipProof{}, fmt.Errorf("%w: uninitialized CoreProofMinter", facade.ErrForbidden)
	}
	if err := claims.ValidateShape(); err != nil {
		return PrivateMembershipProof{}, err
	}
	return PrivateMembershipProof{
		canonical: &sealedPrivateMembershipProof{
			spaceID:              claims.SpaceID,
			parentSpaceID:        claims.ParentSpaceID,
			inviteGate:           claims.InviteGate,
			spaceStatus:          claims.SpaceStatus,
			lifecycleEpoch:       claims.LifecycleEpoch,
			lineageID:            claims.LineageID,
			actorUID:             claims.ActorUID,
			accountContinuityID:  claims.AccountContinuityID,
			contactID:            claims.ContactID,
			subjectKind:          claims.SubjectKind,
			roles:                slices.Clone(claims.Roles),
			membershipGeneration: claims.MembershipGeneration,
			bindingGeneration:    claims.BindingGeneration,
			authorityEventID:     claims.AuthorityEventID,
			seal:                 m.seal,
		},
	}, nil
}

// PrivateMembershipProof is the immutable, Core-verified private-membership
// evidence read from a single supplied dal.ReadTransaction without touching
// user.spaces/spaceIDs or hot contactus briefs.
//
// All authority fields are unexported and defensive-cloned on every getter so
// copying a proof, mutating getter return values, or attempting JSON unmarshal
// can never alter minted authority or forge a verified proof.
type PrivateMembershipProof struct {
	canonical *sealedPrivateMembershipProof
}

func (p PrivateMembershipProof) SpaceID() coretypes.SpaceID {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.spaceID
}

func (p PrivateMembershipProof) ParentSpaceID() coretypes.SpaceID {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.parentSpaceID
}

func (p PrivateMembershipProof) InviteGate() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.inviteGate
}

func (p PrivateMembershipProof) SpaceStatus() dbmodels.Status {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.spaceStatus
}

func (p PrivateMembershipProof) LifecycleEpoch() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.lifecycleEpoch
}

func (p PrivateMembershipProof) LineageID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.lineageID
}

func (p PrivateMembershipProof) ActorUID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.actorUID
}

func (p PrivateMembershipProof) AccountContinuityID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.accountContinuityID
}

func (p PrivateMembershipProof) ContactID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.contactID
}

func (p PrivateMembershipProof) SubjectKind() PrivateMembershipSubjectKind {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.subjectKind
}

func (p PrivateMembershipProof) Roles() []string {
	if p.canonical == nil {
		return nil
	}
	return slices.Clone(p.canonical.roles)
}

func (p PrivateMembershipProof) MembershipGeneration() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.membershipGeneration
}

func (p PrivateMembershipProof) BindingGeneration() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.bindingGeneration
}

func (p PrivateMembershipProof) AuthorityEventID() string {
	if p.canonical == nil {
		return ""
	}
	return p.canonical.authorityEventID
}

// Claims returns a defensive deep copy of the proof's authority fields.
func (p PrivateMembershipProof) Claims() PrivateMembershipProofClaims {
	return p.canonical.toClaims()
}

// IsVerifiedByCore reports whether the proof was genuinely minted by Core and
// carries a complete canonical shape.
func (p PrivateMembershipProof) IsVerifiedByCore() bool {
	return p.canonical != nil &&
		p.canonical.seal == activeCoreProofSeal &&
		p.canonical.toClaims().ValidateShape() == nil
}

// Validate refuses unsealed, unmarshaled, or malformed proofs.
func (p PrivateMembershipProof) Validate() error {
	if p.canonical == nil || p.canonical.seal != activeCoreProofSeal {
		return fmt.Errorf("%w: unverified private membership proof", ErrPrivateMembershipForbidden)
	}
	return p.canonical.toClaims().ValidateShape()
}

// ValidateShape checks the structural fields of the proof's claims.
func (p PrivateMembershipProof) ValidateShape() error {
	return p.canonical.toClaims().ValidateShape()
}

// MarshalJSON serializes a Core-verified proof's claims for inspection/logging.
func (p PrivateMembershipProof) MarshalJSON() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(p.canonical.toClaims())
}

// UnmarshalJSON always clears any existing seal on the receiver and rejects
// deserialization so JSON payloads can never mint or mutate a Core proof.
func (p *PrivateMembershipProof) UnmarshalJSON(_ []byte) error {
	if p != nil {
		*p = PrivateMembershipProof{}
	}
	return fmt.Errorf("%w: private membership proof cannot be unmarshaled", ErrPrivateMembershipForbidden)
}

// PrivateMembershipProofRequest describes the native identity and Space
// parameters to verify in a single supplied dal.ReadTransaction.
type PrivateMembershipProofRequest struct {
	SpaceID                      coretypes.SpaceID            `json:"spaceID"`
	ExpectedParentSpaceID        coretypes.SpaceID            `json:"expectedParentSpaceID,omitempty"`
	ExpectedGate                 string                       `json:"expectedGate,omitempty"`
	ExpectedLineageID            string                       `json:"expectedLineageId,omitempty"`
	ActorUID                     string                       `json:"actorUID"`
	ExpectedAccountContinuityID  string                       `json:"expectedAccountContinuityId,omitempty"`
	ContactID                    string                       `json:"contactID,omitempty"`
	SubjectKind                  PrivateMembershipSubjectKind `json:"subjectKind"`
	RequiredRole                 string                       `json:"requiredRole,omitempty"`
	ExpectedMembershipGeneration string                       `json:"expectedMembershipGeneration,omitempty"`
	ExpectedBindingGeneration    string                       `json:"expectedBindingGeneration,omitempty"`
	ExpectedAuthorityEventID     string                       `json:"expectedAuthorityEventID,omitempty"`
	RequireLineage               bool                         `json:"requireLineage,omitempty"`
	AllowArchivedSpace           bool                         `json:"allowArchivedSpace,omitempty"`
}

// Validate checks request inputs before storage reads.
func (r PrivateMembershipProofRequest) Validate() error {
	if coretypes.ValidateSpaceID(r.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	if r.ExpectedParentSpaceID != "" && coretypes.ValidateSpaceID(r.ExpectedParentSpaceID) != nil {
		return fmt.Errorf("invalid expectedParentSpaceID")
	}
	if r.ExpectedLineageID != "" && !IsCanonicalSpaceLineageID(r.ExpectedLineageID) {
		return fmt.Errorf("invalid expectedLineageId")
	}
	if strings.TrimSpace(r.ActorUID) == "" {
		return fmt.Errorf("actorUID is required")
	}
	if r.ExpectedAccountContinuityID != "" && !IsCanonicalAccountContinuityID(r.ExpectedAccountContinuityID) {
		return fmt.Errorf("invalid expectedAccountContinuityId")
	}
	kind := r.SubjectKind
	if kind == "" {
		kind = PrivateMembershipSubjectMember
	}
	if err := kind.Validate(); err != nil {
		return err
	}
	if kind == PrivateMembershipSubjectRoleHolder && strings.TrimSpace(r.RequiredRole) == "" {
		return fmt.Errorf("requiredRole is required for role_holder proof")
	}
	return nil
}

// PrivateContactGenerationSnapshot is the neutral Core seam for Contactus T06
// private-membership contact and immutable authority-event continuity in a
// supplied dal.ReadTransaction. Core never imports Contactus runtime.
type PrivateContactGenerationSnapshot struct {
	SpaceID              coretypes.SpaceID `json:"spaceID"`
	ContactID            string            `json:"contactID"`
	ActorUID             string            `json:"actorUID"`
	AccountContinuityID  string            `json:"accountContinuityId,omitempty"`
	Status               dbmodels.Status   `json:"status"`
	Roles                []string          `json:"roles"`
	MembershipGeneration string            `json:"membershipGeneration"`
	BindingGeneration    string            `json:"bindingGeneration"`
	AuthorityEventID     string            `json:"authorityEventID,omitempty"`
}

// Validate checks the continuity snapshot returned by a trusted Contactus T06
// participant.
func (s PrivateContactGenerationSnapshot) Validate() error {
	if coretypes.ValidateSpaceID(s.SpaceID) != nil {
		return fmt.Errorf("invalid contact continuity spaceID")
	}
	if strings.TrimSpace(s.ContactID) == "" || strings.TrimSpace(s.ActorUID) == "" {
		return fmt.Errorf("contactID and actorUID are required")
	}
	if s.AccountContinuityID != "" && !IsCanonicalAccountContinuityID(s.AccountContinuityID) {
		return fmt.Errorf("invalid contact continuity accountContinuityId")
	}
	if s.Status != dbmodels.StatusActive {
		return fmt.Errorf("contact continuity status %q is not active", s.Status)
	}
	if len(s.Roles) == 0 {
		return fmt.Errorf("contact continuity roles are required")
	}
	if strings.TrimSpace(s.MembershipGeneration) == "" || strings.TrimSpace(s.BindingGeneration) == "" {
		return fmt.Errorf("contact continuity membershipGeneration and bindingGeneration are required")
	}
	return nil
}

// PrivateContactContinuityReader is implemented by Contactus (T06) and injected
// by trusted composition so Core can verify canonical contact/authority-event
// generations and detect duplicate/ambiguous UID bindings in the same
// dal.ReadTransaction without importing Contactus.
type PrivateContactContinuityReader interface {
	ReadContactContinuityInSession(
		ctx context.Context,
		tx dal.ReadTransaction,
		spaceID coretypes.SpaceID,
		actorUID string,
		contactID string,
	) (PrivateContactGenerationSnapshot, error)
}

// PrivateMembershipReciprocalSnapshot represents the company-private reciprocal
// membership row (for example P20/P21 cmUserMemberships) read in the same
// dal.ReadTransaction.
type PrivateMembershipReciprocalSnapshot struct {
	SpaceID              coretypes.SpaceID            `json:"spaceID"`
	ParentSpaceID        coretypes.SpaceID            `json:"parentSpaceID,omitempty"`
	ActorUID             string                       `json:"actorUID"`
	AccountContinuityID  string                       `json:"accountContinuityId,omitempty"`
	ContactID            string                       `json:"contactID"`
	SubjectKind          PrivateMembershipSubjectKind `json:"subjectKind"`
	Roles                []string                     `json:"roles"`
	MembershipGeneration string                       `json:"membershipGeneration"`
	BindingGeneration    string                       `json:"bindingGeneration"`
	AuthorityEventID     string                       `json:"authorityEventID,omitempty"`
	Active               bool                         `json:"active"`
}

// Validate verifies the reciprocal snapshot is active and structurally sound.
func (s PrivateMembershipReciprocalSnapshot) Validate() error {
	if coretypes.ValidateSpaceID(s.SpaceID) != nil {
		return fmt.Errorf("invalid reciprocal spaceID")
	}
	if s.ParentSpaceID != "" && coretypes.ValidateSpaceID(s.ParentSpaceID) != nil {
		return fmt.Errorf("invalid reciprocal parentSpaceID")
	}
	if strings.TrimSpace(s.ActorUID) == "" || strings.TrimSpace(s.ContactID) == "" {
		return fmt.Errorf("reciprocal actorUID and contactID are required")
	}
	if s.AccountContinuityID != "" && !IsCanonicalAccountContinuityID(s.AccountContinuityID) {
		return fmt.Errorf("invalid reciprocal accountContinuityId")
	}
	if err := s.SubjectKind.Validate(); err != nil {
		return err
	}
	if !s.Active {
		return fmt.Errorf("reciprocal membership row is not active")
	}
	if len(s.Roles) == 0 {
		return fmt.Errorf("reciprocal roles are required")
	}
	if strings.TrimSpace(s.MembershipGeneration) == "" || strings.TrimSpace(s.BindingGeneration) == "" {
		return fmt.Errorf("reciprocal membershipGeneration and bindingGeneration are required")
	}
	return nil
}

// PrivateMembershipReciprocalReader reads the company-private reciprocal
// membership row in the same dal.ReadTransaction.
type PrivateMembershipReciprocalReader interface {
	ReadReciprocalMembershipInSession(
		ctx context.Context,
		tx dal.ReadTransaction,
		spaceID coretypes.SpaceID,
		actorUID string,
	) (PrivateMembershipReciprocalSnapshot, error)
}

// PrivateMembershipMutationAction identifies an atomic private-membership
// lifecycle transition coordinated across Contactus (T06), reciprocal directory
// storage (T31), and NativeHistoryAccess (T08).
type PrivateMembershipMutationAction string

const (
	PrivateMembershipMutationAdmit  PrivateMembershipMutationAction = "admit"
	PrivateMembershipMutationDepart PrivateMembershipMutationAction = "depart"
)

// PrivateMembershipMutationRequest describes a same-transaction private
// membership mutation for two-phase read-before-write participants.
type PrivateMembershipMutationRequest struct {
	Action               PrivateMembershipMutationAction `json:"action"`
	SpaceID              coretypes.SpaceID               `json:"spaceID"`
	ParentSpaceID        coretypes.SpaceID               `json:"parentSpaceID,omitempty"`
	InviteGate           string                          `json:"inviteGate"`
	ActorUID             string                          `json:"actorUID"`
	AccountContinuityID  string                          `json:"accountContinuityId,omitempty"`
	ContactID            string                          `json:"contactID"`
	SubjectKind          PrivateMembershipSubjectKind    `json:"subjectKind"`
	Roles                []string                        `json:"roles"`
	MembershipGeneration string                          `json:"membershipGeneration"`
	BindingGeneration    string                          `json:"bindingGeneration"`
	AuthorityEventID     string                          `json:"authorityEventID,omitempty"`
	OccurredAt           time.Time                       `json:"occurredAt"`
}

// Validate checks the mutation request before transaction reads.
func (r PrivateMembershipMutationRequest) Validate() error {
	switch r.Action {
	case PrivateMembershipMutationAdmit, PrivateMembershipMutationDepart:
	default:
		return fmt.Errorf("invalid private membership mutation action %q", r.Action)
	}
	if coretypes.ValidateSpaceID(r.SpaceID) != nil {
		return fmt.Errorf("invalid spaceID")
	}
	if r.ParentSpaceID != "" && coretypes.ValidateSpaceID(r.ParentSpaceID) != nil {
		return fmt.Errorf("invalid parentSpaceID")
	}
	if strings.TrimSpace(r.InviteGate) == "" {
		return fmt.Errorf("inviteGate is required")
	}
	if strings.TrimSpace(r.ActorUID) == "" || strings.TrimSpace(r.ContactID) == "" {
		return fmt.Errorf("actorUID and contactID are required")
	}
	if r.AccountContinuityID != "" && !IsCanonicalAccountContinuityID(r.AccountContinuityID) {
		return fmt.Errorf("invalid accountContinuityId")
	}
	if err := r.SubjectKind.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.MembershipGeneration) == "" || strings.TrimSpace(r.BindingGeneration) == "" {
		return fmt.Errorf("membershipGeneration and bindingGeneration are required")
	}
	if r.OccurredAt.IsZero() {
		return fmt.Errorf("occurredAt is required")
	}
	return nil
}

// VerifiedPrivateMembershipEvent is the canonical same-transaction native
// membership event verified and prepared by trusted Contactus (T06) and
// reciprocal participants so NativeHistoryAccess never persists arbitrary
// caller-supplied ContactID, generations, or backdated timestamps.
type VerifiedPrivateMembershipEvent struct {
	Action               PrivateMembershipMutationAction `json:"action"`
	SpaceID              coretypes.SpaceID               `json:"spaceID"`
	ParentSpaceID        coretypes.SpaceID               `json:"parentSpaceID,omitempty"`
	InviteGate           string                          `json:"inviteGate"`
	ActorUID             string                          `json:"actorUID"`
	AccountContinuityID  string                          `json:"accountContinuityId"`
	ContactID            string                          `json:"contactID"`
	SubjectKind          PrivateMembershipSubjectKind    `json:"subjectKind"`
	Roles                []string                        `json:"roles,omitempty"`
	MembershipGeneration string                          `json:"membershipGeneration"`
	BindingGeneration    string                          `json:"bindingGeneration"`
	AuthorityEventID     string                          `json:"authorityEventID"`
	OccurredAt           time.Time                       `json:"occurredAt"`
}

// Validate verifies the canonical event fields returned by a prepared
// membership mutation participant.
func (e VerifiedPrivateMembershipEvent) Validate() error {
	switch e.Action {
	case PrivateMembershipMutationAdmit, PrivateMembershipMutationDepart:
	default:
		return fmt.Errorf("invalid verified membership event action %q", e.Action)
	}
	if coretypes.ValidateSpaceID(e.SpaceID) != nil {
		return fmt.Errorf("invalid verified membership event spaceID")
	}
	if e.ParentSpaceID != "" && coretypes.ValidateSpaceID(e.ParentSpaceID) != nil {
		return fmt.Errorf("invalid verified membership event parentSpaceID")
	}
	if strings.TrimSpace(e.InviteGate) == "" {
		return fmt.Errorf("verified membership event inviteGate is required")
	}
	if strings.TrimSpace(e.ActorUID) == "" || strings.TrimSpace(e.ContactID) == "" {
		return fmt.Errorf("verified membership event actorUID and contactID are required")
	}
	if !IsCanonicalAccountContinuityID(e.AccountContinuityID) {
		return fmt.Errorf("verified membership event accountContinuityId must be canonical")
	}
	if err := e.SubjectKind.Validate(); err != nil {
		return err
	}
	if e.Action == PrivateMembershipMutationAdmit && len(e.Roles) == 0 {
		return fmt.Errorf("verified admit event roles are required")
	}
	if strings.TrimSpace(e.MembershipGeneration) == "" || strings.TrimSpace(e.BindingGeneration) == "" {
		return fmt.Errorf("verified membership event generations are required")
	}
	if strings.TrimSpace(e.AuthorityEventID) == "" {
		return fmt.Errorf("verified membership event authorityEventID is required")
	}
	if e.OccurredAt.IsZero() {
		return fmt.Errorf("verified membership event occurredAt is required")
	}
	return nil
}

// PreparedPrivateMembershipMutation exposes its verified canonical event during
// Phase 1 and performs writes only after all transaction participants have
// completed their Prepare reads in the same ReadwriteTransaction.
type PreparedPrivateMembershipMutation interface {
	VerifiedEvent() (VerifiedPrivateMembershipEvent, error)
	Apply(ctx context.Context, tx dal.ReadwriteTransaction) error
}

// PrivateMembershipMutationParticipant is the neutral two-phase transaction
// seam implemented by Contactus (T06) and product reciprocal participants so
// contact/authority-event writes, reciprocal rows, and NativeHistoryAccess
// admissions/departures commit atomically without read-after-write violations.
type PrivateMembershipMutationParticipant interface {
	PrepareMembershipMutationInTransaction(
		ctx context.Context,
		tx dal.ReadwriteTransaction,
		request PrivateMembershipMutationRequest,
	) (PreparedPrivateMembershipMutation, error)
}

// PrivateMembershipProofAuthority verifies private Space membership or declared
// role-only holder status in a single supplied dal.ReadTransaction without
// relying on user.spaces or user.spaceIDs.
type PrivateMembershipProofAuthority interface {
	VerifyPrivateMembershipInSession(
		ctx context.Context,
		tx dal.ReadTransaction,
		request PrivateMembershipProofRequest,
	) (PrivateMembershipProof, error)
}

func sameTransactionIdentity(left, right dal.ReadwriteTransaction) bool {
	if left == nil || right == nil {
		return false
	}
	lv, rv := reflect.ValueOf(left), reflect.ValueOf(right)
	if isNilReflectValue(lv) || isNilReflectValue(rv) {
		return false
	}
	return lv.Type() == rv.Type() && lv.Comparable() && rv.Comparable() && lv.Interface() == rv.Interface()
}

func isNilReflectValue(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return v.IsNil()
	default:
		return false
	}
}
