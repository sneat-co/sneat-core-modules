package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var coreProofMinter = mustClaimCoreProofMinter()

func mustClaimCoreProofMinter() contract4spaceus.CoreProofMinter {
	minter, err := contract4spaceus.ClaimCoreProofMinter()
	return checkedCoreProofMinter(minter, err)
}

func checkedCoreProofMinter(minter contract4spaceus.CoreProofMinter, err error) contract4spaceus.CoreProofMinter {
	if err != nil {
		panic("facade4spaceus failed to claim CoreProofMinter: " + err.Error())
	}
	return minter
}

// PrivateMembershipProofAuthorityConfig wires trusted neutral continuity and
// reciprocal participants into Core's PrivateMembershipProofAuthority without
// Core importing Contactus runtime or product packages. Both participants are
// mandatory; missing either fails closed with ErrPrivateMembershipUnavailable.
type PrivateMembershipProofAuthorityConfig struct {
	ContactContinuityReader contract4spaceus.PrivateContactContinuityReader
	ReciprocalReader        contract4spaceus.PrivateMembershipReciprocalReader
	ForbidUserSpaceBriefs   bool
	AccountGuardHolder      *accountguard.Holder
}

// PrivateMembershipProofAuthority implements
// contract4spaceus.PrivateMembershipProofAuthority.
type PrivateMembershipProofAuthority struct {
	cfg PrivateMembershipProofAuthorityConfig
}

var _ contract4spaceus.PrivateMembershipProofAuthority = (*PrivateMembershipProofAuthority)(nil)

// NewPrivateMembershipProofAuthority constructs a fail-closed native
// private-membership verifier. Both ContactContinuityReader (T06) and
// ReciprocalReader must be configured for verification to succeed.
func NewPrivateMembershipProofAuthority(cfg PrivateMembershipProofAuthorityConfig) *PrivateMembershipProofAuthority {
	return &PrivateMembershipProofAuthority{cfg: cfg}
}

// VerifyPrivateMembershipInSession verifies canonical user/account-continuity
// and account-guard state, Space gate/status/lifecycle/lineage/membership,
// canonical Contactus contact generations, and BOTH injected continuity and
// reciprocal participants in the single supplied dal.ReadTransaction without
// relying on user.spaces or user.spaceIDs.
func (a *PrivateMembershipProofAuthority) VerifyPrivateMembershipInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	request contract4spaceus.PrivateMembershipProofRequest,
) (contract4spaceus.PrivateMembershipProof, error) {
	var zero contract4spaceus.PrivateMembershipProof
	if a == nil {
		return zero, fmt.Errorf("%w: authority is nil", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	if !validNativeReadTransaction(ctx, tx, request.SpaceID) {
		return zero, fmt.Errorf("%w: valid read transaction is required", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	if err := request.Validate(); err != nil {
		return zero, err
	}
	if isNilHistoryParticipant(a.cfg.ContactContinuityReader) || isNilHistoryParticipant(a.cfg.ReciprocalReader) {
		return zero, fmt.Errorf("%w: both contact continuity reader and reciprocal reader are required", contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	// 1. Account-guard and canonical UserDbo + AccountContinuityID check (never uses user.spaces/spaceIDs).
	if err := accountguard.CheckRequiredUID(request.ActorUID); err != nil {
		return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipMerged, err)
	}
	if a.cfg.AccountGuardHolder != nil {
		if err := a.cfg.AccountGuardHolder.CheckRequiredUID(request.ActorUID); err != nil {
			return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipMerged, err)
		}
	}

	user := dbo4userus.NewUserEntry(request.ActorUID)
	if err := tx.Get(ctx, user.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, fmt.Errorf("%w: actor user record not found", contract4spaceus.ErrPrivateMembershipForbidden)
		}
		return zero, fmt.Errorf("%w: failed reading actor user record: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	if !user.Record.Exists() || user.Data == nil || user.Data.Validate() != nil {
		return zero, fmt.Errorf("%w: invalid actor user record", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	if user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" || user.Data.BootstrapMarker != "" {
		return zero, contract4spaceus.ErrPrivateMembershipMerged
	}
	if err := dbo4userus.ValidateAccountContinuityID(user.Data.AccountContinuityID); err != nil {
		return zero, fmt.Errorf("%w: actor user record lacks canonical accountContinuityId", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	if request.ExpectedAccountContinuityID != "" && user.Data.AccountContinuityID != request.ExpectedAccountContinuityID {
		return zero, fmt.Errorf("%w: actor accountContinuityId mismatch", contract4spaceus.ErrPrivateMembershipStaleGeneration)
	}
	if a.cfg.ForbidUserSpaceBriefs {
		if (user.Data.Spaces != nil && user.Data.Spaces[string(request.SpaceID)] != nil) ||
			slices.Contains(user.Data.SpaceIDs, string(request.SpaceID)) {
			return zero, fmt.Errorf("%w: private-membership Space leaked onto user.spaces/spaceIDs", contract4spaceus.ErrPrivateMembershipAmbiguous)
		}
	}

	// 2. Canonical SpaceDbo check.
	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	if err := tx.Get(ctx, space.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, fmt.Errorf("%w: Space not found", contract4spaceus.ErrPrivateMembershipForbidden)
		}
		return zero, fmt.Errorf("%w: failed reading Space: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	if !space.Record.Exists() || space.Data == nil || space.Data.Validate() != nil {
		return zero, fmt.Errorf("%w: invalid Space record", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	if strings.TrimSpace(space.Data.InviteGate) == "" {
		return zero, fmt.Errorf("%w: Space is not gated for private membership", contract4spaceus.ErrPrivateMembershipForbidden)
	}
	if request.ExpectedGate != "" && space.Data.InviteGate != request.ExpectedGate {
		return zero, fmt.Errorf("%w: Space inviteGate mismatch", contract4spaceus.ErrMismatchedGate)
	}
	if request.ExpectedParentSpaceID != "" && coretypes.SpaceID(space.Data.ParentSpaceID) != request.ExpectedParentSpaceID {
		return zero, fmt.Errorf("%w: Space parent mismatch", contract4spaceus.ErrMismatchedParent)
	}
	switch space.Data.Status {
	case dbmodels.StatusActive:
	case dbmodels.StatusArchived:
		if !request.AllowArchivedSpace {
			return zero, fmt.Errorf("%w: Space is archived", contract4spaceus.ErrPrivateMembershipForbidden)
		}
	default:
		return zero, fmt.Errorf("%w: unsupported Space status %q", contract4spaceus.ErrPrivateMembershipForbidden, space.Data.Status)
	}
	if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(space.Data.LifecycleEpoch); err != nil {
		return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if request.RequireLineage || request.ExpectedLineageID != "" {
		if err := dbo4spaceus.ValidateSpaceLineageID(space.Data.LineageID); err != nil {
			return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrSpaceLineageUnavailable, err)
		}
		if request.ExpectedLineageID != "" && space.Data.LineageID != request.ExpectedLineageID {
			return zero, contract4spaceus.ErrSpaceLineageMismatch
		}
	}

	subjectKind := request.SubjectKind
	if subjectKind == "" {
		subjectKind = contract4spaceus.PrivateMembershipSubjectMember
	}
	userOccurrences := countStringOccurrences(space.Data.UserIDs, request.ActorUID)
	switch subjectKind {
	case contract4spaceus.PrivateMembershipSubjectMember:
		if userOccurrences == 0 {
			return zero, fmt.Errorf("%w: actor is not in Space member list", contract4spaceus.ErrPrivateMembershipForbidden)
		}
		if userOccurrences > 1 {
			return zero, fmt.Errorf("%w: duplicate actor entries in Space userIDs", contract4spaceus.ErrPrivateMembershipAmbiguous)
		}
	case contract4spaceus.PrivateMembershipSubjectRoleHolder:
		if !contract4spaceus.IsRoleOnlyInviteRoleForGate(space.Data.InviteGate, request.RequiredRole) {
			return zero, fmt.Errorf("%w: role %q is not declared as a role-only invite role for gate %q",
				contract4spaceus.ErrPrivateMembershipForbidden, request.RequiredRole, space.Data.InviteGate)
		}
		if userOccurrences > 0 {
			return zero, fmt.Errorf("%w: role-only subject cannot occupy Space userIDs", contract4spaceus.ErrPrivateMembershipAmbiguous)
		}
	}

	// 3. Trusted reciprocal AND Contactus T06 continuity participants in the same transaction.
	resolvedContactID := strings.TrimSpace(request.ContactID)
	reciprocalSnap, err := a.cfg.ReciprocalReader.ReadReciprocalMembershipInSession(ctx, tx, request.SpaceID, request.ActorUID)
	if err != nil {
		return zero, classifyPrivateMembershipParticipantError(err)
	}
	if err := reciprocalSnap.Validate(); err != nil {
		return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipForbidden, err)
	}
	if reciprocalSnap.SpaceID != request.SpaceID || reciprocalSnap.ActorUID != request.ActorUID || reciprocalSnap.SubjectKind != subjectKind {
		return zero, fmt.Errorf("%w: reciprocal identity mismatch", contract4spaceus.ErrPrivateMembershipAmbiguous)
	}
	if reciprocalSnap.AccountContinuityID != user.Data.AccountContinuityID {
		return zero, fmt.Errorf("%w: reciprocal accountContinuityId mismatch", contract4spaceus.ErrPrivateMembershipForbidden)
	}
	if reciprocalSnap.ParentSpaceID != coretypes.SpaceID(space.Data.ParentSpaceID) {
		return zero, fmt.Errorf("%w: reciprocal parent Space mismatch", contract4spaceus.ErrPrivateMembershipAmbiguous)
	}
	if resolvedContactID != "" && reciprocalSnap.ContactID != resolvedContactID {
		return zero, fmt.Errorf("%w: reciprocal contactID mismatch", contract4spaceus.ErrPrivateMembershipAmbiguous)
	}
	resolvedContactID = reciprocalSnap.ContactID

	continuitySnap, err := a.cfg.ContactContinuityReader.ReadContactContinuityInSession(ctx, tx, request.SpaceID, request.ActorUID, resolvedContactID)
	if err != nil {
		return zero, classifyPrivateMembershipParticipantError(err)
	}
	if err := continuitySnap.Validate(); err != nil {
		return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipForbidden, err)
	}
	if continuitySnap.SpaceID != request.SpaceID || continuitySnap.ActorUID != request.ActorUID {
		return zero, fmt.Errorf("%w: contact continuity identity mismatch", contract4spaceus.ErrPrivateMembershipAmbiguous)
	}
	if continuitySnap.AccountContinuityID != user.Data.AccountContinuityID {
		return zero, fmt.Errorf("%w: contact continuity accountContinuityId mismatch", contract4spaceus.ErrPrivateMembershipForbidden)
	}
	if continuitySnap.ContactID != resolvedContactID {
		return zero, fmt.Errorf("%w: contact continuity contactID mismatch", contract4spaceus.ErrPrivateMembershipAmbiguous)
	}

	if err := dbo4spaceus.ValidateHistoryDocToken("contactID", resolvedContactID); err != nil {
		return zero, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}

	// 4. Canonical Contactus contact record under spaces/{spaceID}/ext/contactus/contacts/{contactID}.
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, const4contactus.ExtensionID, "contacts", resolvedContactID)
	var contact briefs4contactus.ContactBase
	contactRec := dalrecord.NewRecordWithData(contactKey, &contact)
	if err := tx.Get(ctx, contactRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, fmt.Errorf("%w: canonical Space contact not found", contract4spaceus.ErrPrivateMembershipForbidden)
		}
		return zero, fmt.Errorf("%w: failed reading canonical Space contact: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	if !contactRec.Exists() || contact.Status != dbmodels.StatusActive || contact.UserID != request.ActorUID {
		return zero, fmt.Errorf("%w: canonical Space contact is inactive or bound to another user", contract4spaceus.ErrPrivateMembershipForbidden)
	}
	if strings.TrimSpace(contact.MembershipGeneration) == "" || strings.TrimSpace(contact.BindingGeneration) == "" {
		return zero, fmt.Errorf("%w: canonical Space contact lacks generation proof", contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	switch subjectKind {
	case contract4spaceus.PrivateMembershipSubjectMember:
		if !slices.Contains(contact.Roles, const4contactus.SpaceMemberRoleMember) {
			return zero, fmt.Errorf("%w: canonical contact lacks member role", contract4spaceus.ErrPrivateMembershipForbidden)
		}
		if request.RequiredRole != "" && !slices.Contains(contact.Roles, request.RequiredRole) {
			return zero, fmt.Errorf("%w: canonical contact lacks required role %q", contract4spaceus.ErrPrivateMembershipForbidden, request.RequiredRole)
		}
	case contract4spaceus.PrivateMembershipSubjectRoleHolder:
		if slices.Contains(contact.Roles, const4contactus.SpaceMemberRoleMember) {
			return zero, fmt.Errorf("%w: role-only contact must not carry full member role", contract4spaceus.ErrPrivateMembershipAmbiguous)
		}
		if !slices.Contains(contact.Roles, request.RequiredRole) {
			return zero, fmt.Errorf("%w: canonical contact lacks role-only role %q", contract4spaceus.ErrPrivateMembershipForbidden, request.RequiredRole)
		}
	}

	if !rolesMatch(reciprocalSnap.Roles, contact.Roles) || !rolesMatch(continuitySnap.Roles, contact.Roles) {
		return zero, fmt.Errorf("%w: canonical membership roles mismatch", contract4spaceus.ErrPrivateMembershipStaleGeneration)
	}

	// 5. Cross-check expected and participant generations and authority event IDs.
	if request.ExpectedMembershipGeneration != "" && contact.MembershipGeneration != request.ExpectedMembershipGeneration {
		return zero, contract4spaceus.ErrPrivateMembershipStaleGeneration
	}
	if request.ExpectedBindingGeneration != "" && contact.BindingGeneration != request.ExpectedBindingGeneration {
		return zero, contract4spaceus.ErrPrivateMembershipStaleGeneration
	}
	if reciprocalSnap.MembershipGeneration != contact.MembershipGeneration ||
		reciprocalSnap.BindingGeneration != contact.BindingGeneration ||
		continuitySnap.MembershipGeneration != contact.MembershipGeneration ||
		continuitySnap.BindingGeneration != contact.BindingGeneration {
		return zero, contract4spaceus.ErrPrivateMembershipStaleGeneration
	}

	authorityEventID := continuitySnap.AuthorityEventID
	if authorityEventID == "" || reciprocalSnap.AuthorityEventID != authorityEventID {
		return zero, contract4spaceus.ErrPrivateMembershipStaleGeneration
	}

	if request.ExpectedAuthorityEventID != "" && authorityEventID != request.ExpectedAuthorityEventID {
		return zero, contract4spaceus.ErrPrivateMembershipStaleGeneration
	}

	return coreProofMinter.SealPrivateMembershipProof(contract4spaceus.PrivateMembershipProofClaims{
		SpaceID:              request.SpaceID,
		ParentSpaceID:        coretypes.SpaceID(space.Data.ParentSpaceID),
		InviteGate:           space.Data.InviteGate,
		SpaceStatus:          space.Data.Status,
		LifecycleEpoch:       space.Data.LifecycleEpoch,
		LineageID:            space.Data.LineageID,
		ActorUID:             request.ActorUID,
		AccountContinuityID:  user.Data.AccountContinuityID,
		ContactID:            resolvedContactID,
		SubjectKind:          subjectKind,
		Roles:                slices.Clone(contact.Roles),
		MembershipGeneration: contact.MembershipGeneration,
		BindingGeneration:    contact.BindingGeneration,
		AuthorityEventID:     authorityEventID,
	})
}

func classifyPrivateMembershipParticipantError(err error) error {
	switch {
	case errors.Is(err, contract4spaceus.ErrPrivateMembershipAmbiguous),
		errors.Is(err, contract4spaceus.ErrPrivateMembershipStaleGeneration),
		errors.Is(err, contract4spaceus.ErrPrivateMembershipMerged),
		errors.Is(err, contract4spaceus.ErrPrivateMembershipForbidden),
		errors.Is(err, contract4spaceus.ErrPrivateMembershipUnavailable):
		return err
	case dalrecord.IsNotFound(err):
		return fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipForbidden, err)
	default:
		return fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
}

func countStringOccurrences(items []string, target string) int {
	count := 0
	for _, item := range items {
		if item == target {
			count++
		}
	}
	return count
}
