package facade4spaceus

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

const maxHistoryScanRecordsPerCall = 400

// NativeHistoryServiceConfig configures NativeHistoryService through trusted
// in-process composition.
type NativeHistoryServiceConfig struct {
	MembershipAuthority           contract4spaceus.PrivateMembershipProofAuthority
	LifecycleAuthority            contract4spaceus.ChildSpaceLifecycleAuthority
	ContactMutationParticipant    contract4spaceus.PrivateMembershipMutationParticipant
	ReciprocalMutationParticipant contract4spaceus.PrivateMembershipMutationParticipant
	SourceParticipant             contract4spaceus.HistorySourceParticipant
	Policies                      map[contract4spaceus.HistoryResourceKind]contract4spaceus.HistoryResourcePolicy
	AccountGuardHolder            *accountguard.Holder
	CursorSecret                  []byte
	Now                           func() time.Time
	NewID                         func() (string, error)
}

// NativeHistoryService implements contract4spaceus.NativeHistoryAccess using
// server-only records under spaces/{spaceID}/ext/spaceus/historyLineages/{lineageID}.
type NativeHistoryService struct {
	cursorJSONEncoder             func(any) ([]byte, error)
	membershipAuthority           contract4spaceus.PrivateMembershipProofAuthority
	lifecycleAuthority            contract4spaceus.ChildSpaceLifecycleAuthority
	contactMutationParticipant    contract4spaceus.PrivateMembershipMutationParticipant
	reciprocalMutationParticipant contract4spaceus.PrivateMembershipMutationParticipant
	sourceParticipant             contract4spaceus.HistorySourceParticipant
	policies                      map[contract4spaceus.HistoryResourceKind]contract4spaceus.HistoryResourcePolicy
	accountGuard                  *accountguard.Holder
	cursorSecret                  []byte
	now                           func() time.Time
	newID                         func() (string, error)
}

var _ contract4spaceus.NativeHistoryAccess = (*NativeHistoryService)(nil)

// NewNativeHistoryService validates configuration and returns a NativeHistoryService.
func NewNativeHistoryService(cfg NativeHistoryServiceConfig) (*NativeHistoryService, error) {
	return newNativeHistoryServiceWithSecretReader(cfg, rand.Read)
}

func newNativeHistoryServiceWithSecretReader(cfg NativeHistoryServiceConfig, readSecret func([]byte) (int, error)) (*NativeHistoryService, error) {
	policies := defaultHistoryPolicies()
	for kind, p := range cfg.Policies {
		if p.Kind == "" {
			p.Kind = kind
		}
		if p.Kind != kind {
			return nil, fmt.Errorf("policy key %q does not match policy kind %q", kind, p.Kind)
		}
		if err := p.Validate(); err != nil {
			return nil, err
		}
		policies[kind] = normalizeHistoryPolicy(p)
	}

	secret := slices.Clone(cfg.CursorSecret)
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := readSecret(secret); err != nil {
			return nil, fmt.Errorf("failed generating cursor secret: %w", err)
		}
	} else if len(secret) < 16 {
		return nil, errors.New("cursorSecret must be at least 16 bytes when provided")
	}

	lifecycleAuth := cfg.LifecycleAuthority
	if lifecycleAuth == nil {
		lifecycleAuth = NewChildSpaceLifecycleAuthority()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	newIDFn := cfg.NewID
	if newIDFn == nil {
		newIDFn = dbo4spaceus.NewSpaceLifecycleEpoch
	}

	return &NativeHistoryService{
		membershipAuthority:           cfg.MembershipAuthority,
		lifecycleAuthority:            lifecycleAuth,
		contactMutationParticipant:    cfg.ContactMutationParticipant,
		reciprocalMutationParticipant: cfg.ReciprocalMutationParticipant,
		sourceParticipant:             cfg.SourceParticipant,
		policies:                      policies,
		accountGuard:                  cfg.AccountGuardHolder,
		cursorSecret:                  secret,
		now:                           nowFn,
		newID:                         newIDFn,
	}, nil
}

func defaultHistoryPolicies() map[contract4spaceus.HistoryResourceKind]contract4spaceus.HistoryResourcePolicy {
	return map[contract4spaceus.HistoryResourceKind]contract4spaceus.HistoryResourcePolicy{
		contract4spaceus.HistoryResourceKindCheckIn: normalizeHistoryPolicy(contract4spaceus.HistoryResourcePolicy{
			Kind:                    contract4spaceus.HistoryResourceKindCheckIn,
			DefaultVisibility:       contract4spaceus.HistoryVisibilityShared,
			NewMemberHistoryWindow:  contract4spaceus.DefaultNewMemberHistoryWindow,
			RequestExpiryTTL:        contract4spaceus.DefaultHistoryRequestExpiryTTL,
			RetainErasureSlotNotice: true,
			AllowRoleHolderRead:     true,
		}),
		contract4spaceus.HistoryResourceKindComment: normalizeHistoryPolicy(contract4spaceus.HistoryResourcePolicy{
			Kind:                    contract4spaceus.HistoryResourceKindComment,
			DefaultVisibility:       contract4spaceus.HistoryVisibilityShared,
			NewMemberHistoryWindow:  contract4spaceus.DefaultNewMemberHistoryWindow,
			RequestExpiryTTL:        contract4spaceus.DefaultHistoryRequestExpiryTTL,
			SessionCommentWindow:    contract4spaceus.DefaultSessionCommentWindow,
			RetainErasureSlotNotice: false,
			AllowRoleHolderRead:     true,
		}),
		contract4spaceus.HistoryResourceKindSummary: normalizeHistoryPolicy(contract4spaceus.HistoryResourcePolicy{
			Kind:                    contract4spaceus.HistoryResourceKindSummary,
			DefaultVisibility:       contract4spaceus.HistoryVisibilityShared,
			NewMemberHistoryWindow:  contract4spaceus.DefaultNewMemberHistoryWindow,
			RequestExpiryTTL:        contract4spaceus.DefaultHistoryRequestExpiryTTL,
			RetainErasureSlotNotice: false,
			AllowRoleHolderRead:     true,
		}),
		contract4spaceus.HistoryResourceKindGeneric: normalizeHistoryPolicy(contract4spaceus.HistoryResourcePolicy{
			Kind:                    contract4spaceus.HistoryResourceKindGeneric,
			DefaultVisibility:       contract4spaceus.HistoryVisibilityShared,
			NewMemberHistoryWindow:  contract4spaceus.DefaultNewMemberHistoryWindow,
			RequestExpiryTTL:        contract4spaceus.DefaultHistoryRequestExpiryTTL,
			RetainErasureSlotNotice: false,
			AllowRoleHolderRead:     false,
		}),
	}
}

func normalizeHistoryPolicy(p contract4spaceus.HistoryResourcePolicy) contract4spaceus.HistoryResourcePolicy {
	if p.DefaultVisibility == "" {
		p.DefaultVisibility = contract4spaceus.HistoryVisibilityShared
	}
	if p.NewMemberHistoryWindow == 0 {
		p.NewMemberHistoryWindow = contract4spaceus.DefaultNewMemberHistoryWindow
	}
	if p.RequestExpiryTTL == 0 {
		p.RequestExpiryTTL = contract4spaceus.DefaultHistoryRequestExpiryTTL
	}
	return p
}

func (s *NativeHistoryService) policyForKind(kind contract4spaceus.HistoryResourceKind) (contract4spaceus.HistoryResourcePolicy, error) {
	if err := kind.Validate(); err != nil {
		return contract4spaceus.HistoryResourcePolicy{}, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if p, ok := s.policies[kind]; ok {
		return p, nil
	}
	return contract4spaceus.HistoryResourcePolicy{}, fmt.Errorf("%w: unregistered history resource kind %q", facade.ErrBadRequest, kind)
}

func persistTimeTrunc(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// persistAdmittedTimeCeil rounds sub-microsecond admission instants up to the
// next microsecond so storage rounding never widens the 7-day history window.
func persistAdmittedTimeCeil(t time.Time) time.Time {
	u := t.UTC()
	if u.Nanosecond()%1000 != 0 {
		return u.Truncate(time.Microsecond).Add(time.Microsecond)
	}
	return u
}

func (s *NativeHistoryService) effectiveNow(override time.Time) time.Time {
	if !override.IsZero() {
		return override.UTC()
	}
	return s.now().UTC()
}

func (s *NativeHistoryService) checkAccountGuard(uid string) error {
	if err := accountguard.CheckRequiredUID(uid); err != nil {
		return fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipMerged, err)
	}
	if s.accountGuard != nil {
		if err := s.accountGuard.CheckRequiredUID(uid); err != nil {
			return fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipMerged, err)
		}
	}
	return nil
}

func (s *NativeHistoryService) readActiveUserInSession(ctx context.Context, tx dal.ReadTransaction, uid string) (dbo4userus.UserEntry, error) {
	var zero dbo4userus.UserEntry
	if err := s.checkAccountGuard(uid); err != nil {
		return zero, err
	}
	user, err := dal4userus.GetUserByID(ctx, tx, uid)
	if err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		return zero, err
	}
	if !user.Record.Exists() || user.Data == nil || user.Data.Validate() != nil {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" || user.Data.BootstrapMarker != "" {
		return zero, contract4spaceus.ErrPrivateMembershipMerged
	}
	if err := dbo4userus.ValidateAccountContinuityID(user.Data.AccountContinuityID); err != nil {
		return zero, fmt.Errorf("%w: user record lacks canonical accountContinuityId", contract4spaceus.ErrHistoryUnauthorized)
	}
	return user, nil
}

func (s *NativeHistoryService) verifyPersonalOwnerWithContinuityInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	ownerUID string,
	spaceID coretypes.SpaceID,
	expectedLineageID string,
	allowArchived bool,
) (contract4spaceus.SpaceLifecycleAndLineageSnapshot, string, error) {
	var zero contract4spaceus.SpaceLifecycleAndLineageSnapshot
	user, err := s.readActiveUserInSession(ctx, tx, ownerUID)
	if err != nil {
		return zero, "", err
	}
	ownerContinuity := user.Data.AccountContinuityID
	if !slices.Contains(user.Data.SpaceIDs, string(spaceID)) {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}
	var personalCount int
	var isOwner bool
	for id, brief := range user.Data.Spaces {
		if coretypes.CanonicalSpaceType(brief.Type) == coretypes.SpaceTypePersonal {
			personalCount++
			if id == string(spaceID) && brief.UserContactID != "" && brief.HasRole(const4contactus.SpaceMemberRoleOwner) {
				isOwner = true
			}
		}
	}
	if personalCount != 1 || !isOwner {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}

	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, spaceID)
	if err != nil {
		return zero, "", err
	}
	if snap.SpaceType != coretypes.SpaceTypePersonal || snap.CreatedBy != ownerUID {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}
	if snap.CreatedByAccountContinuityID == "" || snap.CreatedByAccountContinuityID != ownerContinuity {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}

	if snap.Status == dbmodels.StatusArchived && !allowArchived {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err := tx.Get(ctx, space.Record); err != nil || !space.Record.Exists() || !space.Data.HasUser(ownerUID) {
		return zero, "", contract4spaceus.ErrHistoryForbidden
	}
	if expectedLineageID != "" && snap.LineageID != expectedLineageID {
		return zero, "", contract4spaceus.ErrSpaceLineageMismatch
	}

	anchorKey := dbo4spaceus.NewHistoryLineageKey(spaceID, snap.LineageID)
	var anchor dbo4spaceus.HistoryLineageDbo
	anchorRec := dalrecord.NewRecordWithData(anchorKey, &anchor)
	if aErr := tx.Get(ctx, anchorRec); aErr == nil && anchorRec.Exists() {
		if anchor.OriginOwnerUID != ownerUID ||
			anchor.OriginOwnerAccountContinuityID != ownerContinuity {
			return zero, "", contract4spaceus.ErrHistoryForbidden
		}
	} else if aErr != nil && !dalrecord.IsNotFound(aErr) {
		return zero, "", aErr
	}
	return snap, ownerContinuity, nil
}

func (s *NativeHistoryService) readVerifiedActiveAdmissionInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	proof contract4spaceus.PrivateMembershipProof,
) (dbo4spaceus.HistoryAdmissionDbo, error) {
	var zero dbo4spaceus.HistoryAdmissionDbo
	if !proof.IsVerifiedByCore() {
		return zero, contract4spaceus.ErrPrivateMembershipForbidden
	}
	viewerUID := proof.ActorUID()
	ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(spaceID, lineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, viewerUID)
	var ptr dbo4spaceus.HistoryActiveAdmissionDbo
	ptrRec := dalrecord.NewRecordWithData(ptrKey, &ptr)
	if err := tx.Get(ctx, ptrRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		return zero, err
	}
	if !ptrRec.Exists() || ptr.LineageID != lineageID || ptr.ViewerUID != viewerUID || ptr.AdmissionID == "" {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if ptr.ViewerAccountContinuityID != proof.AccountContinuityID() {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if ptr.ContactID != proof.ContactID() ||
		ptr.MembershipGeneration != proof.MembershipGeneration() ||
		ptr.BindingGeneration != proof.BindingGeneration() ||
		(ptr.AuthorityEventID == "" || ptr.AuthorityEventID != proof.AuthorityEventID()) {
		return zero, contract4spaceus.ErrHistoryStaleAuthority
	}

	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(spaceID, lineageID, dbo4spaceus.HistoryAdmissionsCollection, ptr.AdmissionID)
	var adm dbo4spaceus.HistoryAdmissionDbo
	admRec := dalrecord.NewRecordWithData(admKey, &adm)
	if err := tx.Get(ctx, admRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryForbidden
		}
		return zero, err
	}
	if !admRec.Exists() || adm.Status != contract4spaceus.HistoryAdmissionActive ||
		adm.LineageID != lineageID || adm.ViewerUID != viewerUID {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if adm.ViewerAccountContinuityID != proof.AccountContinuityID() {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if adm.ContactID != proof.ContactID() ||
		adm.MembershipGeneration != proof.MembershipGeneration() ||
		adm.BindingGeneration != proof.BindingGeneration() ||
		(adm.AuthorityEventID == "" || adm.AuthorityEventID != proof.AuthorityEventID()) {
		return zero, contract4spaceus.ErrHistoryStaleAuthority
	}
	return adm, nil
}

// PrepareBeginHistoryAdmissionInTransaction performs all reads for starting or
// idempotently replaying a native history admission coordinated with both
// Contactus (T06) and reciprocal mutation participants before any writes occur.
func (s *NativeHistoryService) PrepareBeginHistoryAdmissionInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.BeginHistoryAdmissionRequest,
) (contract4spaceus.PreparedHistoryAdmission, error) {
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return nil, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("viewerUID", request.ViewerUID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("contactID", request.ContactID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.MembershipGeneration) == "" || strings.TrimSpace(request.BindingGeneration) == "" {
		return nil, fmt.Errorf("%w: membershipGeneration and bindingGeneration are required", facade.ErrBadRequest)
	}
	if request.AdmittedAt.IsZero() {
		return nil, fmt.Errorf("%w: admittedAt is required", facade.ErrBadRequest)
	}
	if isNilHistoryParticipant(s.contactMutationParticipant) || isNilHistoryParticipant(s.reciprocalMutationParticipant) {
		return nil, fmt.Errorf("%w: contact and reciprocal mutation participants are required to begin history admission",
			contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	admissionID := request.AdmissionID
	if admissionID == "" {
		admissionID = request.MembershipGeneration
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("admissionID", admissionID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}

	// Phase 1: Reads ONLY across Space, User, Contactus T06, Reciprocal, and History authority.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return nil, err
	}
	if snap.Status != dbmodels.StatusActive {
		return nil, fmt.Errorf("%w: Space must be active to begin history admission", contract4spaceus.ErrHistoryInvalidState)
	}
	if strings.TrimSpace(snap.InviteGate) == "" {
		return nil, fmt.Errorf("%w: Space must be gated for private-membership history admission", contract4spaceus.ErrPrivateMembershipForbidden)
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return nil, contract4spaceus.ErrSpaceLineageMismatch
	}
	if request.ExpectedGate != "" && snap.InviteGate != request.ExpectedGate {
		return nil, contract4spaceus.ErrMismatchedGate
	}

	user, err := s.readActiveUserInSession(ctx, tx, request.ViewerUID)
	if err != nil {
		return nil, err
	}
	viewerContinuity := user.Data.AccountContinuityID

	subjectKind := request.SubjectKind
	if subjectKind == "" {
		subjectKind = contract4spaceus.PrivateMembershipSubjectMember
	}
	if err := subjectKind.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	roles := slices.Clone(request.Roles)
	if len(roles) == 0 && subjectKind == contract4spaceus.PrivateMembershipSubjectMember {
		roles = []string{const4contactus.SpaceMemberRoleMember}
	}

	mutReq := contract4spaceus.PrivateMembershipMutationRequest{
		Action:               contract4spaceus.PrivateMembershipMutationAdmit,
		SpaceID:              request.SpaceID,
		ParentSpaceID:        snap.ParentSpaceID,
		InviteGate:           snap.InviteGate,
		ActorUID:             request.ViewerUID,
		AccountContinuityID:  viewerContinuity,
		ContactID:            request.ContactID,
		SubjectKind:          subjectKind,
		Roles:                roles,
		MembershipGeneration: request.MembershipGeneration,
		BindingGeneration:    request.BindingGeneration,
		AuthorityEventID:     request.AuthorityEventID,
		OccurredAt:           request.AdmittedAt,
	}
	if err := mutReq.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}

	contactPlan, err := s.contactMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, mutReq)
	if err != nil {
		return nil, err
	}
	if isNilHistoryParticipant(contactPlan) {
		return nil, fmt.Errorf("%w: contact mutation participant returned nil plan", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	reciprocalPlan, err := s.reciprocalMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, mutReq)
	if err != nil {
		return nil, err
	}
	if isNilHistoryParticipant(reciprocalPlan) {
		return nil, fmt.Errorf("%w: reciprocal mutation participant returned nil plan", contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	contactEv, err := contactPlan.VerifiedEvent()
	if err != nil {
		return nil, err
	}
	if err := contactEv.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	reciprocalEv, err := reciprocalPlan.VerifiedEvent()
	if err != nil {
		return nil, err
	}
	if err := reciprocalEv.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}

	admittedAt := persistAdmittedTimeCeil(request.AdmittedAt)
	if contactEv.Action != contract4spaceus.PrivateMembershipMutationAdmit ||
		reciprocalEv.Action != contract4spaceus.PrivateMembershipMutationAdmit ||
		contactEv.ParentSpaceID != snap.ParentSpaceID ||
		reciprocalEv.ParentSpaceID != snap.ParentSpaceID ||
		contactEv.SpaceID != request.SpaceID ||
		reciprocalEv.SpaceID != request.SpaceID ||
		contactEv.InviteGate != snap.InviteGate ||
		reciprocalEv.InviteGate != snap.InviteGate ||
		contactEv.ActorUID != request.ViewerUID ||
		reciprocalEv.ActorUID != request.ViewerUID ||
		contactEv.AccountContinuityID != viewerContinuity ||
		reciprocalEv.AccountContinuityID != viewerContinuity ||
		contactEv.ContactID != request.ContactID ||
		reciprocalEv.ContactID != request.ContactID ||
		!rolesMatch(contactEv.Roles, roles) ||
		!rolesMatch(reciprocalEv.Roles, roles) ||
		contactEv.SubjectKind != subjectKind ||
		reciprocalEv.SubjectKind != subjectKind ||
		contactEv.MembershipGeneration != request.MembershipGeneration ||
		reciprocalEv.MembershipGeneration != request.MembershipGeneration ||
		contactEv.BindingGeneration != request.BindingGeneration ||
		reciprocalEv.BindingGeneration != request.BindingGeneration ||
		contactEv.AuthorityEventID != reciprocalEv.AuthorityEventID ||
		(request.AuthorityEventID != "" && contactEv.AuthorityEventID != request.AuthorityEventID) ||
		!persistAdmittedTimeCeil(contactEv.OccurredAt).Equal(admittedAt) ||
		!persistAdmittedTimeCeil(reciprocalEv.OccurredAt).Equal(admittedAt) {
		return nil, fmt.Errorf("%w: admission request does not match verified native membership event", contract4spaceus.ErrHistoryConflict)
	}
	authorityEventID := contactEv.AuthorityEventID

	anchorRec, err := s.prepareLineageAnchorIfMissing(ctx, tx, snap, persistTimeTrunc(contactEv.OccurredAt))
	if err != nil {
		return nil, err
	}

	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, admissionID)
	var existingAdm dbo4spaceus.HistoryAdmissionDbo
	existingAdmRec := dalrecord.NewRecordWithData(admKey, &existingAdm)
	existingAdmErr := tx.Get(ctx, existingAdmRec)
	if existingAdmErr != nil && !dalrecord.IsNotFound(existingAdmErr) {
		return nil, existingAdmErr
	}

	ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, request.ViewerUID)
	var existingPtr dbo4spaceus.HistoryActiveAdmissionDbo
	existingPtrRec := dalrecord.NewRecordWithData(ptrKey, &existingPtr)
	existingPtrErr := tx.Get(ctx, existingPtrRec)
	if existingPtrErr != nil && !dalrecord.IsNotFound(existingPtrErr) {
		return nil, existingPtrErr
	}

	if existingAdmErr == nil && existingAdmRec.Exists() {
		if existingAdm.Status == contract4spaceus.HistoryAdmissionEnded {
			return nil, fmt.Errorf("%w: ended admission %q cannot be revived; rejoin requires a fresh generation",
				contract4spaceus.ErrHistoryInvalidState, admissionID)
		}
		if existingAdm.ViewerUID != request.ViewerUID ||
			existingAdm.ViewerAccountContinuityID != viewerContinuity ||
			existingAdm.ContactID != request.ContactID ||
			existingAdm.MembershipGeneration != request.MembershipGeneration ||
			existingAdm.BindingGeneration != request.BindingGeneration ||
			existingAdm.AuthorityEventID != authorityEventID ||
			!existingAdm.AdmittedAt.Equal(admittedAt) {
			return nil, fmt.Errorf("%w: admission %q conflicts with existing active admission",
				contract4spaceus.ErrHistoryConflict, admissionID)
		}
		return &preparedHistoryAdmission{
			admission:      existingAdm.ToContract(),
			contactPlan:    contactPlan,
			reciprocalPlan: reciprocalPlan,
			tx:             tx,
			noopHistory:    true,
		}, nil
	}

	if existingPtrErr == nil && existingPtrRec.Exists() && existingPtr.AdmissionID != admissionID {
		priorKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, existingPtr.AdmissionID)
		var priorAdm dbo4spaceus.HistoryAdmissionDbo
		priorRec := dalrecord.NewRecordWithData(priorKey, &priorAdm)
		pErr := tx.Get(ctx, priorRec)
		if pErr != nil && !dalrecord.IsNotFound(pErr) {
			return nil, pErr
		}
		if pErr == nil && priorRec.Exists() && priorAdm.Status == contract4spaceus.HistoryAdmissionActive {
			return nil, fmt.Errorf("%w: viewer %q already has an unended active admission %q",
				contract4spaceus.ErrHistoryInvalidState, request.ViewerUID, existingPtr.AdmissionID)
		}
	}

	newAdm := &dbo4spaceus.HistoryAdmissionDbo{
		SpaceID:                   request.SpaceID,
		LineageID:                 snap.LineageID,
		AdmissionID:               admissionID,
		ViewerUID:                 request.ViewerUID,
		ViewerAccountContinuityID: viewerContinuity,
		ContactID:                 request.ContactID,
		MembershipGeneration:      request.MembershipGeneration,
		BindingGeneration:         request.BindingGeneration,
		AuthorityEventID:          authorityEventID,
		Status:                    contract4spaceus.HistoryAdmissionActive,
		AdmittedAt:                admittedAt,
		AuthorityVersion:          1,
	}
	newPtr := &dbo4spaceus.HistoryActiveAdmissionDbo{
		LineageID:                 snap.LineageID,
		ViewerUID:                 request.ViewerUID,
		ViewerAccountContinuityID: viewerContinuity,
		AdmissionID:               admissionID,
		ContactID:                 request.ContactID,
		MembershipGeneration:      request.MembershipGeneration,
		BindingGeneration:         request.BindingGeneration,
		AuthorityEventID:          authorityEventID,
		UpdatedAt:                 admittedAt,
	}
	return &preparedHistoryAdmission{
		admission:      newAdm.ToContract(),
		contactPlan:    contactPlan,
		reciprocalPlan: reciprocalPlan,
		anchorRec:      anchorRec,
		admRec:         dalrecord.NewRecordWithData(admKey, newAdm),
		ptrRec:         dalrecord.NewRecordWithData(ptrKey, newPtr),
		tx:             tx,
	}, nil
}

// BeginHistoryAdmission prepares and applies a history admission in tx.
func (s *NativeHistoryService) BeginHistoryAdmission(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.BeginHistoryAdmissionRequest,
) (contract4spaceus.HistoryAdmission, error) {
	plan, err := s.PrepareBeginHistoryAdmissionInTransaction(ctx, tx, request)
	if err != nil {
		return contract4spaceus.HistoryAdmission{}, err
	}
	if err := plan.Apply(ctx, tx); err != nil {
		return contract4spaceus.HistoryAdmission{}, err
	}
	return plan.Admission(), nil
}

type preparedHistoryAdmission struct {
	admission      contract4spaceus.HistoryAdmission
	contactPlan    contract4spaceus.PreparedPrivateMembershipMutation
	reciprocalPlan contract4spaceus.PreparedPrivateMembershipMutation
	anchorRec      dalrecord.Record
	admRec         dalrecord.Record
	ptrRec         dalrecord.Record
	tx             dal.ReadwriteTransaction
	noopHistory    bool
	mu             sync.Mutex
	applied        bool
}

func (p *preparedHistoryAdmission) Admission() contract4spaceus.HistoryAdmission {
	return p.admission
}

func (p *preparedHistoryAdmission) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if p == nil || ctx == nil || tx == nil || !sameRootSpaceLifecycleTransaction(p.tx, tx) {
		return errors.New("prepared history admission must be applied to its preparing transaction")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared history admission already applied")
	}
	p.applied = true

	if p.contactPlan != nil {
		if err := p.contactPlan.Apply(ctx, tx); err != nil {
			return err
		}
	}
	if p.reciprocalPlan != nil {
		if err := p.reciprocalPlan.Apply(ctx, tx); err != nil {
			return err
		}
	}
	if p.noopHistory {
		return nil
	}
	if p.anchorRec != nil {
		if err := tx.Insert(ctx, p.anchorRec); err != nil {
			return err
		}
	}
	if err := tx.Insert(ctx, p.admRec); err != nil {
		return err
	}
	return tx.Set(ctx, p.ptrRec)
}

// PrepareEndHistoryAdmissionInTransaction reads the departing viewer's active
// admission, prepares both native departure participants, and reads received
// grants and open requests before any writes occur.
func (s *NativeHistoryService) PrepareEndHistoryAdmissionInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.EndHistoryAdmissionRequest,
) (contract4spaceus.PreparedHistoryDeparture, error) {
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return nil, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("viewerUID", request.ViewerUID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if request.DepartedAt.IsZero() {
		return nil, fmt.Errorf("%w: departedAt is required", facade.ErrBadRequest)
	}
	if isNilHistoryParticipant(s.contactMutationParticipant) || isNilHistoryParticipant(s.reciprocalMutationParticipant) {
		return nil, fmt.Errorf("%w: contact and reciprocal mutation participants are required to end history admission",
			contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return nil, err
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return nil, contract4spaceus.ErrSpaceLineageMismatch
	}

	ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, request.ViewerUID)
	var ptr dbo4spaceus.HistoryActiveAdmissionDbo
	ptrRec := dalrecord.NewRecordWithData(ptrKey, &ptr)
	ptrErr := tx.Get(ctx, ptrRec)
	if ptrErr != nil && !dalrecord.IsNotFound(ptrErr) {
		return nil, ptrErr
	}

	admissionID := request.AdmissionID
	if admissionID == "" {
		if ptrErr != nil || !ptrRec.Exists() {
			return nil, fmt.Errorf("%w: no active history admission found for viewer %q", contract4spaceus.ErrHistoryInvalidState, request.ViewerUID)
		}
		admissionID = ptr.AdmissionID
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("admissionID", admissionID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}

	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, admissionID)
	var adm dbo4spaceus.HistoryAdmissionDbo
	admRec := dalrecord.NewRecordWithData(admKey, &adm)
	if err := tx.Get(ctx, admRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil, fmt.Errorf("%w: admission %q not found", contract4spaceus.ErrHistoryInvalidState, admissionID)
		}
		return nil, err
	}
	if adm.ViewerUID != request.ViewerUID || adm.LineageID != snap.LineageID {
		return nil, contract4spaceus.ErrHistoryForbidden
	}
	if request.ContactID != "" && request.ContactID != adm.ContactID {
		return nil, fmt.Errorf("%w: departure contactID %q does not match admission contactID %q",
			contract4spaceus.ErrHistoryConflict, request.ContactID, adm.ContactID)
	}

	departedAt := persistTimeTrunc(request.DepartedAt)
	if adm.Status == contract4spaceus.HistoryAdmissionEnded {
		return &preparedHistoryDeparture{
			admission: adm.ToContract(),
			tx:        tx,
			noop:      true,
		}, nil
	}

	mutReq := contract4spaceus.PrivateMembershipMutationRequest{
		Action:               contract4spaceus.PrivateMembershipMutationDepart,
		SpaceID:              request.SpaceID,
		ParentSpaceID:        snap.ParentSpaceID,
		InviteGate:           snap.InviteGate,
		ActorUID:             request.ViewerUID,
		AccountContinuityID:  adm.ViewerAccountContinuityID,
		ContactID:            adm.ContactID,
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		MembershipGeneration: adm.MembershipGeneration,
		BindingGeneration:    adm.BindingGeneration,
		AuthorityEventID:     request.AuthorityEventID,
		OccurredAt:           request.DepartedAt,
	}
	contactPlan, err := s.contactMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, mutReq)
	if err != nil {
		return nil, err
	}
	if isNilHistoryParticipant(contactPlan) {
		return nil, fmt.Errorf("%w: contact mutation participant returned nil departure plan", contract4spaceus.ErrPrivateMembershipUnavailable)
	}
	reciprocalPlan, err := s.reciprocalMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, mutReq)
	if err != nil {
		return nil, err
	}
	if isNilHistoryParticipant(reciprocalPlan) {
		return nil, fmt.Errorf("%w: reciprocal mutation participant returned nil departure plan", contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	contactEv, err := contactPlan.VerifiedEvent()
	if err != nil {
		return nil, err
	}
	if err := contactEv.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	reciprocalEv, err := reciprocalPlan.VerifiedEvent()
	if err != nil {
		return nil, err
	}
	if err := reciprocalEv.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", contract4spaceus.ErrPrivateMembershipUnavailable, err)
	}
	if contactEv.Action != contract4spaceus.PrivateMembershipMutationDepart ||
		reciprocalEv.Action != contract4spaceus.PrivateMembershipMutationDepart ||
		contactEv.ParentSpaceID != snap.ParentSpaceID ||
		reciprocalEv.ParentSpaceID != snap.ParentSpaceID ||
		contactEv.SpaceID != request.SpaceID ||
		reciprocalEv.SpaceID != request.SpaceID ||
		contactEv.InviteGate != snap.InviteGate ||
		reciprocalEv.InviteGate != snap.InviteGate ||
		contactEv.ActorUID != request.ViewerUID ||
		reciprocalEv.ActorUID != request.ViewerUID ||
		contactEv.AccountContinuityID != adm.ViewerAccountContinuityID ||
		reciprocalEv.AccountContinuityID != adm.ViewerAccountContinuityID ||
		contactEv.ContactID != adm.ContactID ||
		reciprocalEv.ContactID != adm.ContactID ||
		contactEv.MembershipGeneration != adm.MembershipGeneration ||
		reciprocalEv.MembershipGeneration != adm.MembershipGeneration ||
		contactEv.BindingGeneration != adm.BindingGeneration ||
		reciprocalEv.BindingGeneration != adm.BindingGeneration ||
		contactEv.SubjectKind != reciprocalEv.SubjectKind ||
		contactEv.AuthorityEventID != reciprocalEv.AuthorityEventID ||
		(request.AuthorityEventID != "" && contactEv.AuthorityEventID != request.AuthorityEventID) ||
		!persistTimeTrunc(contactEv.OccurredAt).Equal(departedAt) ||
		!persistTimeTrunc(reciprocalEv.OccurredAt).Equal(departedAt) {
		return nil, fmt.Errorf("%w: departure request does not match verified native membership event", contract4spaceus.ErrHistoryConflict)
	}

	lineageParent := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, snap.LineageID)

	// Read all grants received under this admission (single-field index).
	grantsQuery := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryGrantsCollection, "", lineageParent)).
		NewQuery().
		WhereField("viewerAdmissionID", dal.Equal, admissionID).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryGrantsCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryGrantDbo{},
			)
		})
	grantRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, grantsQuery, tx)
	if err != nil {
		return nil, err
	}

	var grantsToRevoke []dalrecord.Record
	var invalidations []contract4spaceus.PreparedHistoryContentMutation
	for _, gr := range grantRecs {
		gData := gr.Data().(*dbo4spaceus.HistoryGrantDbo)
		if gData.Status == contract4spaceus.HistoryGrantActive {
			if isNilHistoryParticipant(s.sourceParticipant) {
				return nil, fmt.Errorf("%w: source participant is required to invalidate grants on departure", contract4spaceus.ErrHistoryStaleAuthority)
			}
			if gData.ScanKey == "" {
				gData.ScanKey = gData.GrantID
			}
			gData.Status = contract4spaceus.HistoryGrantRevoked
			gData.RevokedAt = &departedAt
			gData.RevokeReason = "viewer_departed"
			gData.AuthorityVersion++
			grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, gData.GrantID)
			grantsToRevoke = append(grantsToRevoke, dalrecord.NewRecordWithData(grantKey, gData))

			inv, invErr := s.sourceParticipant.PrepareGrantInvalidationInTransaction(ctx, tx, request.SpaceID, snap.LineageID, gData.ContributorUID, request.ViewerUID)
			if invErr != nil {
				return nil, invErr
			}
			if isNilHistoryParticipant(inv) || inv.RemainingCopies() != 0 {
				return nil, contract4spaceus.ErrHistoryErasureIncomplete
			}
			invalidations = append(invalidations, inv)
		}
	}

	// Read all open requests created under this admission (single-field index).
	reqsQuery := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryRequestsCollection, "", lineageParent)).
		NewQuery().
		WhereField("viewerAdmissionID", dal.Equal, admissionID).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryRequestsCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryRequestDbo{},
			)
		})
	reqRecs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, reqsQuery, tx)
	if err != nil {
		return nil, err
	}

	var requestsToClose []dalrecord.Record
	var slotsToDelete []*dalrecord.Key
	for _, rr := range reqRecs {
		rData := rr.Data().(*dbo4spaceus.HistoryRequestDbo)
		if rData.Status == contract4spaceus.HistoryRequestOpen {
			rData.Status = contract4spaceus.HistoryRequestClosedDeparture
			rData.ResolvedAt = &departedAt
			rData.UpdatedAt = departedAt
			rData.AuthorityVersion++
			rKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryRequestsCollection, rData.RequestID)
			requestsToClose = append(requestsToClose, dalrecord.NewRecordWithData(rKey, rData))

			slotID := dbo4spaceus.HistoryPairAdmissionSlotID(rData.ContributorUID, rData.ViewerUID, rData.ViewerAdmissionID)
			slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, slotID)
			var slot dbo4spaceus.HistoryOpenRequestSlotDbo
			slotRec := dalrecord.NewRecordWithData(slotKey, &slot)
			sErr := tx.Get(ctx, slotRec)
			if sErr != nil && !dalrecord.IsNotFound(sErr) {
				return nil, sErr
			}
			if sErr == nil && slotRec.Exists() && slot.RequestID == rData.RequestID {
				slotsToDelete = append(slotsToDelete, slotKey)
			}
		}
	}

	adm.Status = contract4spaceus.HistoryAdmissionEnded
	adm.DepartedAt = &departedAt
	adm.AuthorityVersion++

	var deletePtrKey *dalrecord.Key
	if ptrErr == nil && ptrRec.Exists() && ptr.AdmissionID == admissionID {
		deletePtrKey = ptrKey
	}

	return &preparedHistoryDeparture{
		admission:       adm.ToContract(),
		contactPlan:     contactPlan,
		reciprocalPlan:  reciprocalPlan,
		admRec:          dalrecord.NewRecordWithData(admKey, &adm),
		deletePtrKey:    deletePtrKey,
		grantsToRevoke:  grantsToRevoke,
		requestsToClose: requestsToClose,
		slotsToDelete:   slotsToDelete,
		invalidations:   invalidations,
		tx:              tx,
	}, nil
}

// EndHistoryAdmission prepares and applies viewer departure in tx.
func (s *NativeHistoryService) EndHistoryAdmission(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.EndHistoryAdmissionRequest,
) (contract4spaceus.HistoryAdmission, error) {
	plan, err := s.PrepareEndHistoryAdmissionInTransaction(ctx, tx, request)
	if err != nil {
		return contract4spaceus.HistoryAdmission{}, err
	}
	if err := plan.Apply(ctx, tx); err != nil {
		return contract4spaceus.HistoryAdmission{}, err
	}
	return plan.Admission(), nil
}

type preparedHistoryDeparture struct {
	admission       contract4spaceus.HistoryAdmission
	contactPlan     contract4spaceus.PreparedPrivateMembershipMutation
	reciprocalPlan  contract4spaceus.PreparedPrivateMembershipMutation
	admRec          dalrecord.Record
	deletePtrKey    *dalrecord.Key
	grantsToRevoke  []dalrecord.Record
	requestsToClose []dalrecord.Record
	slotsToDelete   []*dalrecord.Key
	invalidations   []contract4spaceus.PreparedHistoryContentMutation
	tx              dal.ReadwriteTransaction
	noop            bool
	mu              sync.Mutex
	applied         bool
}

func (p *preparedHistoryDeparture) Admission() contract4spaceus.HistoryAdmission {
	return p.admission
}

func (p *preparedHistoryDeparture) RevokedGrantCount() int {
	return len(p.grantsToRevoke)
}

func (p *preparedHistoryDeparture) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if p == nil || ctx == nil || tx == nil || !sameRootSpaceLifecycleTransaction(p.tx, tx) {
		return errors.New("prepared history departure must be applied to its preparing transaction")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared history departure already applied")
	}
	p.applied = true
	if p.noop {
		return nil
	}
	if p.contactPlan != nil {
		if err := p.contactPlan.Apply(ctx, tx); err != nil {
			return err
		}
	}
	if p.reciprocalPlan != nil {
		if err := p.reciprocalPlan.Apply(ctx, tx); err != nil {
			return err
		}
	}
	if err := tx.Set(ctx, p.admRec); err != nil {
		return err
	}
	if p.deletePtrKey != nil {
		if err := tx.Delete(ctx, p.deletePtrKey); err != nil {
			return err
		}
	}
	for _, gr := range p.grantsToRevoke {
		if err := tx.Set(ctx, gr); err != nil {
			return err
		}
	}
	for _, rr := range p.requestsToClose {
		if err := tx.Set(ctx, rr); err != nil {
			return err
		}
	}
	for _, sk := range p.slotsToDelete {
		if err := tx.Delete(ctx, sk); err != nil {
			return err
		}
	}
	for _, inv := range p.invalidations {
		if err := inv.Apply(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// PrepareRegisterHistoryResourceInTransaction reads Space, lineage, contributor
// proof, live source ownership/privacy/time continuity, and existing
// resource/tombstone state before writes.
func (s *NativeHistoryService) PrepareRegisterHistoryResourceInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RegisterHistoryResourceRequest,
) (contract4spaceus.PreparedHistoryRegistration, error) {
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return nil, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("resourceID", request.ResourceID); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	policy, err := s.policyForKind(request.Kind)
	if err != nil {
		return nil, err
	}
	visibility := request.InitialVisibility
	if visibility == "" {
		visibility = policy.DefaultVisibility
	}
	if err := visibility.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.SourceRef) == "" || strings.TrimSpace(request.SourceVersion) == "" {
		return nil, fmt.Errorf("%w: sourceRef and sourceVersion are required", facade.ErrBadRequest)
	}
	if request.CreatedAt.IsZero() {
		return nil, fmt.Errorf("%w: createdAt is required", facade.ErrBadRequest)
	}
	if isNilHistoryParticipant(s.sourceParticipant) {
		return nil, fmt.Errorf("%w: source participant is required for resource registration", contract4spaceus.ErrHistoryStaleAuthority)
	}

	now := s.effectiveNow(request.Now)
	createdAt := persistTimeTrunc(request.CreatedAt)
	updatedAt := persistTimeTrunc(now)

	// Enforce session comment window unconditionally when configured on the policy.
	if policy.SessionCommentWindow > 0 {
		if request.RoomOpenedAt == nil || request.RoomOpenedAt.IsZero() ||
			request.SessionScheduledEnd == nil || request.SessionScheduledEnd.IsZero() {
			return nil, fmt.Errorf("%w: roomOpenedAt and sessionScheduledEnd are required for session-windowed resource kind %q",
				contract4spaceus.ErrHistoryInvalidState, request.Kind)
		}
		if request.SessionScheduledEnd.Before(*request.RoomOpenedAt) {
			return nil, fmt.Errorf("%w: sessionScheduledEnd cannot precede roomOpenedAt", contract4spaceus.ErrHistoryInvalidState)
		}
		if request.CreatedAt.Before(*request.RoomOpenedAt) {
			return nil, fmt.Errorf("%w: contribution is before session room opened", contract4spaceus.ErrHistoryInvalidState)
		}
		deadline := request.SessionScheduledEnd.Add(policy.SessionCommentWindow)
		if request.CreatedAt.After(deadline) {
			return nil, fmt.Errorf("%w: contribution exceeds session comment window", contract4spaceus.ErrHistoryInvalidState)
		}
	} else if request.RoomOpenedAt != nil && request.CreatedAt.Before(*request.RoomOpenedAt) {
		return nil, fmt.Errorf("%w: contribution is before session room opened", contract4spaceus.ErrHistoryInvalidState)
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return nil, err
	}
	if request.Migration == nil && snap.Status != dbmodels.StatusActive {
		return nil, fmt.Errorf("%w: Space is not active", contract4spaceus.ErrHistoryInvalidState)
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return nil, contract4spaceus.ErrSpaceLineageMismatch
	}

	anchorRec, err := s.prepareLineageAnchorIfMissing(ctx, tx, snap, updatedAt)
	if err != nil {
		return nil, err
	}

	resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, request.ResourceID)
	var existingRes dbo4spaceus.HistoryResourceDbo
	existingResRec := dalrecord.NewRecordWithData(resKey, &existingRes)
	existingResErr := tx.Get(ctx, existingResRec)
	if existingResErr != nil && !dalrecord.IsNotFound(existingResErr) {
		return nil, existingResErr
	}
	if existingResErr == nil && existingResRec.Exists() && existingRes.Tombstone != nil {
		return nil, fmt.Errorf("%w: resource %q is tombstoned and cannot be resurrected",
			contract4spaceus.ErrHistoryConflict, request.ResourceID)
	}

	// Read and cross-check authoritative owned source metadata in the same transaction.
	srcSnap, srcErr := s.sourceParticipant.ReadSourceVersionInSession(ctx, tx, request.SpaceID, snap.LineageID, request.ResourceID, request.SourceRef)
	if srcErr != nil {
		return nil, fmt.Errorf("%w: %v", contract4spaceus.ErrHistoryStaleAuthority, srcErr)
	}
	if srcSnap.StagingOrUnproven ||
		srcSnap.SpaceID != request.SpaceID ||
		srcSnap.LineageID != snap.LineageID ||
		srcSnap.ResourceID != request.ResourceID ||
		srcSnap.Kind != request.Kind ||
		srcSnap.SourceRef != request.SourceRef ||
		srcSnap.SourceVersion != request.SourceVersion {
		return nil, fmt.Errorf("%w: source snapshot identity or version mismatch", contract4spaceus.ErrHistoryStaleAuthority)
	}
	if srcSnap.CreatedAt.IsZero() || !persistTimeTrunc(srcSnap.CreatedAt).Equal(createdAt) {
		return nil, fmt.Errorf("%w: source createdAt does not match registration createdAt", contract4spaceus.ErrHistoryConflict)
	}
	if srcSnap.Visibility != visibility {
		return nil, fmt.Errorf("%w: source visibility %q does not match registration visibility %q",
			contract4spaceus.ErrHistoryConflict, srcSnap.Visibility, visibility)
	}
	if policy.SessionCommentWindow > 0 {
		if srcSnap.RoomOpenedAt == nil || srcSnap.SessionScheduledEnd == nil ||
			!persistTimeTrunc(*srcSnap.RoomOpenedAt).Equal(persistTimeTrunc(*request.RoomOpenedAt)) ||
			!persistTimeTrunc(*srcSnap.SessionScheduledEnd).Equal(persistTimeTrunc(*request.SessionScheduledEnd)) {
			return nil, fmt.Errorf("%w: source session window timestamps do not match registration", contract4spaceus.ErrHistoryConflict)
		}
	}

	var contributorUID string
	var contributorAccountContinuityID string
	var contributorContactID string
	var sourceLinkRec dalrecord.Record
	var quarantineReason string

	if request.Migration != nil {
		if strings.TrimSpace(request.Migration.SourceIdentity) == "" {
			return nil, fmt.Errorf("%w: migration sourceIdentity is required", facade.ErrBadRequest)
		}
		if srcSnap.SourceIdentity != request.Migration.SourceIdentity {
			return nil, fmt.Errorf("%w: migration sourceIdentity does not match source snapshot", contract4spaceus.ErrHistoryConflict)
		}
		// Authenticate trusted migration system principal or personal owner.
		if snap.InviteGate != "" {
			if request.Migration.SystemPrincipal == nil {
				return nil, fmt.Errorf("%w: migration in gated Space requires verified SystemPrincipal", contract4spaceus.ErrHistoryUnauthorized)
			}
			expectedSpace := snap.ParentSpaceID
			if expectedSpace == "" {
				expectedSpace = snap.SpaceID
			}
			if request.Migration.SystemPrincipal.SpaceID != expectedSpace ||
				request.Migration.SystemPrincipal.Gate != snap.InviteGate ||
				request.Migration.SystemPrincipal.ExpectedUserID != request.ActorUID {
				return nil, contract4spaceus.ErrHistoryForbidden
			}
			if err := VerifySystemPrincipalInTransaction(ctx, tx, *request.Migration.SystemPrincipal); err != nil {
				return nil, err
			}
		} else if snap.SpaceType == coretypes.SpaceTypePersonal {
			if _, _, err := s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, request.ActorUID, request.SpaceID, snap.LineageID, true); err != nil {
				return nil, err
			}
		} else {
			return nil, fmt.Errorf("%w: untrusted migration context", contract4spaceus.ErrHistoryUnauthorized)
		}

		linkID := dbo4spaceus.HistorySourceLinkID(request.Migration.SourceIdentity)
		linkKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistorySourceLinksCollection, linkID)
		var existingLink dbo4spaceus.HistorySourceLinkDbo
		existingLinkRec := dalrecord.NewRecordWithData(linkKey, &existingLink)
		linkErr := tx.Get(ctx, existingLinkRec)
		if linkErr != nil && !dalrecord.IsNotFound(linkErr) {
			return nil, linkErr
		}
		if linkErr == nil && existingLinkRec.Exists() {
			if existingLink.ResourceID != request.ResourceID {
				return nil, fmt.Errorf("%w: migration sourceIdentity %q already mapped to resource %q",
					contract4spaceus.ErrHistoryConflict, request.Migration.SourceIdentity, existingLink.ResourceID)
			}
		} else {
			sourceLinkRec = dalrecord.NewRecordWithData(linkKey, &dbo4spaceus.HistorySourceLinkDbo{
				LineageID:      snap.LineageID,
				SourceIdentity: request.Migration.SourceIdentity,
				ResourceID:     request.ResourceID,
				CreatedAt:      updatedAt,
			})
		}

		// NH-02 candidate default: prove original contributor and canonical account
		// continuity from the owned source snapshot + live UserDbo in the same
		// transaction; never infer or accept a bare caller-asserted owner UID string.
		srcOwnerUID := strings.TrimSpace(srcSnap.OriginalContributorUID)
		srcOwnerContinuity := strings.TrimSpace(srcSnap.OriginalAccountContinuityID)
		if request.Migration.AmbiguousContinuity || srcSnap.AmbiguousContinuity ||
			srcOwnerUID == "" || !contract4spaceus.IsCanonicalAccountContinuityID(srcOwnerContinuity) ||
			(request.ContributorUID != "" && request.ContributorUID != srcOwnerUID) {
			quarantineReason = strings.TrimSpace(request.Migration.QuarantineReason)
			if quarantineReason == "" {
				quarantineReason = "missing_or_ambiguous_original_contributor_continuity"
			}
		} else {
			user, uErr := dal4userus.GetUserByID(ctx, tx, srcOwnerUID)
			if uErr != nil || !user.Record.Exists() || user.Data == nil ||
				user.Data.Validate() != nil ||
				user.Data.Status != dbmodels.StatusActive ||
				user.Data.MergedIntoUserID != "" ||
				user.Data.BootstrapMarker != "" ||
				user.Data.AccountContinuityID != srcOwnerContinuity {
				quarantineReason = strings.TrimSpace(request.Migration.QuarantineReason)
				if quarantineReason == "" {
					quarantineReason = "unverified_or_mismatched_original_contributor_continuity"
				}
			} else {
				contributorUID = srcOwnerUID
				contributorAccountContinuityID = srcOwnerContinuity
				contributorContactID = srcSnap.OriginalContributorContactID
				if contributorContactID == "" {
					contributorContactID = request.ContributorContactID
				}
			}
		}
	} else {
		if strings.TrimSpace(request.ActorUID) == "" || request.ActorUID != request.ContributorUID {
			return nil, contract4spaceus.ErrHistoryForbidden
		}
		if snap.SpaceType == coretypes.SpaceTypePersonal && snap.InviteGate == "" {
			var ownerCont string
			if _, ownerCont, err = s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, request.ActorUID, request.SpaceID, snap.LineageID, false); err != nil {
				return nil, err
			}
			contributorAccountContinuityID = ownerCont
		} else {
			if isNilHistoryParticipant(s.membershipAuthority) {
				return nil, contract4spaceus.ErrPrivateMembershipUnavailable
			}
			proof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
				SpaceID:           request.SpaceID,
				ExpectedLineageID: snap.LineageID,
				ActorUID:          request.ActorUID,
				ContactID:         request.ContributorContactID,
				SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
				RequireLineage:    true,
			})
			if pErr != nil {
				return nil, pErr
			}
			adm, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, proof)
			if aErr != nil {
				return nil, aErr
			}
			contributorAccountContinuityID = proof.AccountContinuityID()
			contributorContactID = adm.ContactID
		}

		if srcSnap.AmbiguousContinuity {
			return nil, fmt.Errorf("%w: live source snapshot reports ambiguous continuity", contract4spaceus.ErrHistoryStaleAuthority)
		}
		if srcSnap.OriginalContributorUID != request.ActorUID {
			return nil, fmt.Errorf("%w: source record belongs to a different contributor", contract4spaceus.ErrHistoryForbidden)
		}
		if srcSnap.OriginalAccountContinuityID != contributorAccountContinuityID {
			return nil, fmt.Errorf("%w: source record accountContinuityId mismatch", contract4spaceus.ErrHistoryForbidden)
		}
		if srcSnap.OriginalContributorContactID != "" && contributorContactID != "" &&
			srcSnap.OriginalContributorContactID != contributorContactID {
			return nil, fmt.Errorf("%w: source record contributor contact mismatch", contract4spaceus.ErrHistoryForbidden)
		}
		contributorUID = request.ActorUID
	}

	status := contract4spaceus.HistoryResourceStatusActive
	if quarantineReason != "" {
		status = contract4spaceus.HistoryResourceStatusQuarantined
		visibility = contract4spaceus.HistoryVisibilityPrivate
		contributorUID = ""
		contributorAccountContinuityID = ""
		contributorContactID = ""
	}

	if existingResErr == nil && existingResRec.Exists() {
		if existingRes.Status == status &&
			existingRes.Kind == request.Kind &&
			existingRes.ContributorUID == contributorUID &&
			existingRes.ContributorAccountContinuityID == contributorAccountContinuityID &&
			existingRes.SourceRef == request.SourceRef &&
			existingRes.SourceVersion == request.SourceVersion &&
			existingRes.CreatedAt.Equal(createdAt) &&
			existingRes.Visibility == visibility {
			return &preparedHistoryRegistration{
				resource:    existingRes.ToContract(),
				quarantined: status == contract4spaceus.HistoryResourceStatusQuarantined,
				tx:          tx,
				noop:        true,
			}, nil
		}
		return nil, fmt.Errorf("%w: resource %q already registered with conflicting metadata",
			contract4spaceus.ErrHistoryConflict, request.ResourceID)
	}

	var sourceIdentity string
	if request.Migration != nil {
		sourceIdentity = request.Migration.SourceIdentity
	}
	dbo := &dbo4spaceus.HistoryResourceDbo{
		SpaceID:                        request.SpaceID,
		LineageID:                      snap.LineageID,
		ResourceID:                     request.ResourceID,
		OrderKey:                       dbo4spaceus.HistoryOrderKey(createdAt, request.ResourceID),
		Kind:                           request.Kind,
		ContributorUID:                 contributorUID,
		ContributorAccountContinuityID: contributorAccountContinuityID,
		ContributorContactID:           contributorContactID,
		SourceRef:                      request.SourceRef,
		SourceVersion:                  request.SourceVersion,
		SourceIdentity:                 sourceIdentity,
		CreatedAt:                      createdAt,
		UpdatedAt:                      updatedAt,
		Visibility:                     visibility,
		Status:                         status,
		QuarantineReason:               quarantineReason,
		AuthorityVersion:               1,
	}
	if err := dbo.Validate(); err != nil {
		return nil, err
	}

	return &preparedHistoryRegistration{
		resource:      dbo.ToContract(),
		quarantined:   status == contract4spaceus.HistoryResourceStatusQuarantined,
		anchorRec:     anchorRec,
		sourceLinkRec: sourceLinkRec,
		resRec:        dalrecord.NewRecordWithData(resKey, dbo),
		tx:            tx,
	}, nil
}

// RegisterHistoryResource registers a history resource in tx. When legacy
// migration continuity is ambiguous, the quarantine record is written to tx and
// (quarantinedResource, ErrHistoryContinuityQuarantined) is returned so callers
// can commit the quarantine state without treating migration as launch-ready.
func (s *NativeHistoryService) RegisterHistoryResource(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RegisterHistoryResourceRequest,
) (contract4spaceus.HistoryResource, error) {
	plan, err := s.PrepareRegisterHistoryResourceInTransaction(ctx, tx, request)
	if err != nil {
		return contract4spaceus.HistoryResource{}, err
	}
	if err := plan.Apply(ctx, tx); err != nil {
		return contract4spaceus.HistoryResource{}, err
	}
	if plan.Quarantined() {
		return plan.Resource(), contract4spaceus.ErrHistoryContinuityQuarantined
	}
	return plan.Resource(), nil
}

type preparedHistoryRegistration struct {
	resource      contract4spaceus.HistoryResource
	quarantined   bool
	anchorRec     dalrecord.Record
	sourceLinkRec dalrecord.Record
	resRec        dalrecord.Record
	tx            dal.ReadwriteTransaction
	noop          bool
	mu            sync.Mutex
	applied       bool
}

func (p *preparedHistoryRegistration) Resource() contract4spaceus.HistoryResource {
	return p.resource
}

func (p *preparedHistoryRegistration) Quarantined() bool {
	return p.quarantined
}

func (p *preparedHistoryRegistration) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if p == nil || ctx == nil || tx == nil || !sameRootSpaceLifecycleTransaction(p.tx, tx) {
		return errors.New("prepared history registration must be applied to its preparing transaction")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared history registration already applied")
	}
	p.applied = true
	if p.noop {
		return nil
	}
	if p.anchorRec != nil {
		if err := tx.Insert(ctx, p.anchorRec); err != nil {
			return err
		}
	}
	if p.sourceLinkRec != nil {
		if err := tx.Insert(ctx, p.sourceLinkRec); err != nil {
			return err
		}
	}
	return tx.Insert(ctx, p.resRec)
}

// SetItemVisibility updates a contributor-owned item's visibility in tx,
// coordinating source/publication invalidation with read-before-write ordering.
func (s *NativeHistoryService) SetItemVisibility(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.SetHistoryVisibilityRequest,
) (contract4spaceus.HistoryResource, error) {
	var zero contract4spaceus.HistoryResource
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("resourceID", request.ResourceID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := request.TargetVisibility.Validate(); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, fmt.Errorf("%w: source participant is required for visibility change", contract4spaceus.ErrHistoryStaleAuthority)
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryInvalidState
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	var actorContinuity string
	if snap.SpaceType == coretypes.SpaceTypePersonal && snap.InviteGate == "" {
		if _, actorContinuity, err = s.verifyPersonalOwnerWithContinuityInSession(ctx, tx, request.ActorUID, request.SpaceID, snap.LineageID, false); err != nil {
			return zero, err
		}
	} else {
		if isNilHistoryParticipant(s.membershipAuthority) {
			return zero, contract4spaceus.ErrPrivateMembershipUnavailable
		}
		proof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:           request.SpaceID,
			ExpectedLineageID: snap.LineageID,
			ActorUID:          request.ActorUID,
			SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
			RequireLineage:    true,
		})
		if pErr != nil {
			return zero, pErr
		}
		if _, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, proof); aErr != nil {
			return zero, aErr
		}
		actorContinuity = proof.AccountContinuityID()
	}

	resKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryResourcesCollection, request.ResourceID)
	var res dbo4spaceus.HistoryResourceDbo
	resRec := dalrecord.NewRecordWithData(resKey, &res)
	if err := tx.Get(ctx, resRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return zero, err
	}
	if !resRec.Exists() || res.LineageID != snap.LineageID || res.Status != contract4spaceus.HistoryResourceStatusActive || res.Tombstone != nil {
		return zero, contract4spaceus.ErrHistoryNotFound
	}
	if res.ContributorUID != request.ActorUID || res.ContributorAccountContinuityID != actorContinuity {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if request.ExpectedAuthorityVersion > 0 && res.AuthorityVersion != request.ExpectedAuthorityVersion {
		return zero, contract4spaceus.ErrHistoryConflict
	}
	if request.ExpectedSourceVersion != "" && res.SourceVersion != request.ExpectedSourceVersion {
		return zero, contract4spaceus.ErrHistoryConflict
	}

	contentMut, err := s.sourceParticipant.PrepareVisibilityChangeInTransaction(ctx, tx, request.SpaceID, snap.LineageID, res.ToContract(), request.TargetVisibility)
	if err != nil {
		return zero, err
	}
	if isNilHistoryParticipant(contentMut) || contentMut.RemainingCopies() != 0 || strings.TrimSpace(contentMut.UpdatedSourceVersion()) == "" {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}

	// Phase 2: Writes ONLY.
	updatedAt := persistTimeTrunc(s.effectiveNow(request.Now))
	res.Visibility = request.TargetVisibility
	if contentMut != nil && contentMut.UpdatedSourceVersion() != "" {
		res.SourceVersion = contentMut.UpdatedSourceVersion()
	}
	res.UpdatedAt = updatedAt
	res.AuthorityVersion++
	if err := res.Validate(); err != nil {
		return zero, err
	}
	if err := tx.Set(ctx, resRec); err != nil {
		return zero, err
	}
	if contentMut != nil {
		if err := contentMut.Apply(ctx, tx); err != nil {
			return zero, err
		}
	}
	return res.ToContract(), nil
}

// RequestHistoryAccess opens at most one open request per
// (lineage, contributor, viewer, viewerAdmission) with exact 30-day expiry.
func (s *NativeHistoryService) RequestHistoryAccess(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RequestHistoryAccessRequest,
) (contract4spaceus.HistoryRequest, error) {
	var zero contract4spaceus.HistoryRequest
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("viewerUID", request.ViewerUID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("contributorUID", request.ContributorUID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if request.ViewerUID == request.ContributorUID {
		return zero, fmt.Errorf("%w: contributor already owns their own history", contract4spaceus.ErrHistoryInvalidState)
	}
	if isNilHistoryParticipant(s.membershipAuthority) {
		return zero, contract4spaceus.ErrPrivateMembershipUnavailable
	}

	now := s.effectiveNow(request.Now)
	reqID := request.RequestID
	if reqID == "" {
		var err error
		reqID, err = s.newID()
		if err != nil {
			return zero, err
		}
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("requestID", reqID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryInvalidState
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	proof, err := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:           request.SpaceID,
		ExpectedLineageID: snap.LineageID,
		ActorUID:          request.ViewerUID,
		SubjectKind:       contract4spaceus.PrivateMembershipSubjectMember,
		RequireLineage:    true,
	})
	if err != nil {
		return zero, err
	}
	adm, err := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, proof)
	if err != nil {
		return zero, err
	}

	// Verify target contributor has at least one surviving shared item older than
	// viewer's 7-day window (never checking private items, preventing existence leaks).
	hasEligibleOlderShared, ttl, contributorContinuity, err := s.hasOlderSharedItemsForContributorInSession(ctx, tx, request.SpaceID, snap.LineageID, request.ContributorUID, adm.AdmittedAt)
	if err != nil {
		return zero, err
	}
	if !hasEligibleOlderShared {
		return zero, fmt.Errorf("%w: no requestable older shared history for contributor", contract4spaceus.ErrHistoryInvalidState)
	}

	slotID := dbo4spaceus.HistoryPairAdmissionSlotID(request.ContributorUID, request.ViewerUID, adm.AdmissionID)
	grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, slotID)
	var existingGrant dbo4spaceus.HistoryGrantDbo
	grantRec := dalrecord.NewRecordWithData(grantKey, &existingGrant)
	if gErr := tx.Get(ctx, grantRec); gErr != nil && !dalrecord.IsNotFound(gErr) {
		return zero, gErr
	} else if gErr == nil && grantRec.Exists() && existingGrant.Status == contract4spaceus.HistoryGrantActive {
		return zero, fmt.Errorf("%w: older history access is already granted for this admission", contract4spaceus.ErrHistoryInvalidState)
	}

	slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, slotID)
	var slot dbo4spaceus.HistoryOpenRequestSlotDbo
	slotRec := dalrecord.NewRecordWithData(slotKey, &slot)
	slotErr := tx.Get(ctx, slotRec)
	if slotErr != nil && !dalrecord.IsNotFound(slotErr) {
		return zero, slotErr
	}

	var lapsedPrevReqRec dalrecord.Record
	if slotErr == nil && slotRec.Exists() && slot.RequestID != "" {
		prevReqKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryRequestsCollection, slot.RequestID)
		var prevReq dbo4spaceus.HistoryRequestDbo
		prevRec := dalrecord.NewRecordWithData(prevReqKey, &prevReq)
		if pErr := tx.Get(ctx, prevRec); pErr != nil && !dalrecord.IsNotFound(pErr) {
			return zero, pErr
		} else if pErr == nil && prevRec.Exists() && prevReq.Status == contract4spaceus.HistoryRequestOpen {
			if now.Before(prevReq.ExpiresAt) {
				return zero, fmt.Errorf("%w: an open request for contributor %q already exists for this admission",
					contract4spaceus.ErrHistoryInvalidState, request.ContributorUID)
			}
			// Exact 30-day boundary reached/passed: mark prior request lapsed on-event.
			prevReq.Status = contract4spaceus.HistoryRequestLapsed
			prevReq.UpdatedAt = persistTimeTrunc(now)
			prevReq.AuthorityVersion++
			lapsedPrevReqRec = prevRec
		}
	}

	newReqKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryRequestsCollection, reqID)
	var collisionCheck dbo4spaceus.HistoryRequestDbo
	if cErr := tx.Get(ctx, dalrecord.NewRecordWithData(newReqKey, &collisionCheck)); cErr == nil {
		return zero, fmt.Errorf("%w: requestID %q already exists", contract4spaceus.ErrHistoryConflict, reqID)
	} else if !dalrecord.IsNotFound(cErr) {
		return zero, cErr
	}

	// Phase 2: Writes ONLY.
	requestedAt := persistTimeTrunc(now)
	expiresAt := requestedAt.Add(ttl)
	newReq := &dbo4spaceus.HistoryRequestDbo{
		SpaceID:                        request.SpaceID,
		LineageID:                      snap.LineageID,
		RequestID:                      reqID,
		OrderKey:                       dbo4spaceus.HistoryOrderKey(requestedAt, reqID),
		ContributorUID:                 request.ContributorUID,
		ContributorAccountContinuityID: contributorContinuity,
		ViewerUID:                      request.ViewerUID,
		ViewerAccountContinuityID:      adm.ViewerAccountContinuityID,
		ViewerAdmissionID:              adm.AdmissionID,
		Status:                         contract4spaceus.HistoryRequestOpen,
		RequestedAt:                    requestedAt,
		ExpiresAt:                      expiresAt,
		UpdatedAt:                      requestedAt,
		AuthorityVersion:               1,
	}
	if lapsedPrevReqRec != nil {
		if err := tx.Set(ctx, lapsedPrevReqRec); err != nil {
			return zero, err
		}
	}
	if err := tx.Insert(ctx, dalrecord.NewRecordWithData(newReqKey, newReq)); err != nil {
		return zero, err
	}
	newSlot := &dbo4spaceus.HistoryOpenRequestSlotDbo{
		SlotID:            slotID,
		RequestID:         reqID,
		ContributorUID:    request.ContributorUID,
		ViewerUID:         request.ViewerUID,
		ViewerAdmissionID: adm.AdmissionID,
		ExpiresAt:         expiresAt,
	}
	if err := tx.Set(ctx, dalrecord.NewRecordWithData(slotKey, newSlot)); err != nil {
		return zero, err
	}
	return newReq.ToContract(now), nil
}

// ResolveHistoryRequest grants or declines an open request; only the original
// target contributor incarnation may invoke it.
func (s *NativeHistoryService) ResolveHistoryRequest(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.ResolveHistoryRequestInput,
) (contract4spaceus.ResolveHistoryRequestResult, error) {
	var zero contract4spaceus.ResolveHistoryRequestResult
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("requestID", request.RequestID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	if strings.TrimSpace(request.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	switch request.Action {
	case contract4spaceus.HistoryRequestActionGrant, contract4spaceus.HistoryRequestActionDecline:
	default:
		return zero, fmt.Errorf("%w: unsupported resolution action %q", facade.ErrBadRequest, request.Action)
	}
	if isNilHistoryParticipant(s.membershipAuthority) {
		return zero, contract4spaceus.ErrPrivateMembershipUnavailable
	}

	now := s.effectiveNow(request.Now)

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryInvalidState
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	reqKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryRequestsCollection, request.RequestID)
	var storedReq dbo4spaceus.HistoryRequestDbo
	reqRec := dalrecord.NewRecordWithData(reqKey, &storedReq)
	if err := tx.Get(ctx, reqRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return zero, err
	}
	if !reqRec.Exists() || storedReq.LineageID != snap.LineageID {
		return zero, contract4spaceus.ErrHistoryNotFound
	}

	// Contributor-only authorization: verify actor user/account continuity and live membership/admission.
	actorUser, err := s.readActiveUserInSession(ctx, tx, request.ActorUID)
	if err != nil {
		return zero, err
	}
	actorContinuity := actorUser.Data.AccountContinuityID
	if request.ActorUID != storedReq.ContributorUID {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if storedReq.ContributorAccountContinuityID != "" && storedReq.ContributorAccountContinuityID != actorContinuity {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	actorProof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:                     request.SpaceID,
		ExpectedLineageID:           snap.LineageID,
		ActorUID:                    request.ActorUID,
		ExpectedAccountContinuityID: actorContinuity,
		SubjectKind:                 contract4spaceus.PrivateMembershipSubjectMember,
		RequireLineage:              true,
	})
	if pErr != nil {
		return zero, pErr
	}
	if _, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, actorProof); aErr != nil {
		return zero, aErr
	}

	if request.ExpectedAuthorityVersion > 0 && storedReq.AuthorityVersion != request.ExpectedAuthorityVersion {
		return zero, contract4spaceus.ErrHistoryConflict
	}
	if storedReq.Status != contract4spaceus.HistoryRequestOpen || !now.Before(storedReq.ExpiresAt) {
		return zero, fmt.Errorf("%w: history request is no longer open", contract4spaceus.ErrHistoryInvalidState)
	}

	// Verify viewer's requesting admission is still active (and viewer remains an active member on grant).
	admKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryAdmissionsCollection, storedReq.ViewerAdmissionID)
	var viewerAdm dbo4spaceus.HistoryAdmissionDbo
	admRec := dalrecord.NewRecordWithData(admKey, &viewerAdm)
	if aErr := tx.Get(ctx, admRec); aErr != nil {
		if dalrecord.IsNotFound(aErr) {
			return zero, fmt.Errorf("%w: requesting viewer admission is no longer active", contract4spaceus.ErrHistoryInvalidState)
		}
		return zero, aErr
	}
	if !admRec.Exists() || viewerAdm.Status != contract4spaceus.HistoryAdmissionActive ||
		(storedReq.ViewerAccountContinuityID != "" && viewerAdm.ViewerAccountContinuityID != storedReq.ViewerAccountContinuityID) {
		return zero, fmt.Errorf("%w: requesting viewer admission is no longer active", contract4spaceus.ErrHistoryInvalidState)
	}
	if request.Action == contract4spaceus.HistoryRequestActionGrant {
		if _, vErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:                      request.SpaceID,
			ExpectedLineageID:            snap.LineageID,
			ActorUID:                     storedReq.ViewerUID,
			ExpectedAccountContinuityID:  viewerAdm.ViewerAccountContinuityID,
			ContactID:                    viewerAdm.ContactID,
			SubjectKind:                  contract4spaceus.PrivateMembershipSubjectMember,
			ExpectedMembershipGeneration: viewerAdm.MembershipGeneration,
			ExpectedBindingGeneration:    viewerAdm.BindingGeneration,
			RequireLineage:               true,
		}); vErr != nil {
			return zero, fmt.Errorf("%w: requesting viewer is no longer an active member", contract4spaceus.ErrHistoryInvalidState)
		}
	}

	slotID := dbo4spaceus.HistoryPairAdmissionSlotID(storedReq.ContributorUID, storedReq.ViewerUID, storedReq.ViewerAdmissionID)
	slotKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryOpenRequestSlotsCollection, slotID)
	var slot dbo4spaceus.HistoryOpenRequestSlotDbo
	slotRec := dalrecord.NewRecordWithData(slotKey, &slot)
	slotErr := tx.Get(ctx, slotRec)
	if slotErr != nil && !dalrecord.IsNotFound(slotErr) {
		return zero, slotErr
	}

	grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, slotID)
	var prevGrant dbo4spaceus.HistoryGrantDbo
	prevGrantRec := dalrecord.NewRecordWithData(grantKey, &prevGrant)
	prevGrantErr := tx.Get(ctx, prevGrantRec)
	if prevGrantErr != nil && !dalrecord.IsNotFound(prevGrantErr) {
		return zero, prevGrantErr
	}

	// Phase 2: Writes ONLY.
	resolvedAt := persistTimeTrunc(now)
	if request.Action == contract4spaceus.HistoryRequestActionGrant {
		storedReq.Status = contract4spaceus.HistoryRequestGranted
	} else {
		storedReq.Status = contract4spaceus.HistoryRequestDeclined
	}
	storedReq.ResolvedAt = &resolvedAt
	storedReq.UpdatedAt = resolvedAt
	storedReq.AuthorityVersion++
	if err := tx.Set(ctx, reqRec); err != nil {
		return zero, err
	}
	if slotErr == nil && slotRec.Exists() && slot.RequestID == storedReq.RequestID {
		if err := tx.Delete(ctx, slotKey); err != nil {
			return zero, err
		}
	}

	out := contract4spaceus.ResolveHistoryRequestResult{
		Request: storedReq.ToContract(now),
	}
	if request.Action == contract4spaceus.HistoryRequestActionGrant {
		nextGrantVer := 1
		if prevGrantErr == nil && prevGrantRec.Exists() {
			nextGrantVer = prevGrant.AuthorityVersion + 1
		}
		grantDbo := &dbo4spaceus.HistoryGrantDbo{
			SpaceID:                        request.SpaceID,
			LineageID:                      snap.LineageID,
			GrantID:                        slotID,
			ScanKey:                        slotID,
			ContributorUID:                 storedReq.ContributorUID,
			ContributorAccountContinuityID: actorContinuity,
			ViewerUID:                      storedReq.ViewerUID,
			ViewerAccountContinuityID:      viewerAdm.ViewerAccountContinuityID,
			ViewerAdmissionID:              storedReq.ViewerAdmissionID,
			RequestID:                      storedReq.RequestID,
			Status:                         contract4spaceus.HistoryGrantActive,
			GrantedAt:                      resolvedAt,
			AuthorityVersion:               nextGrantVer,
		}
		if err := tx.Set(ctx, dalrecord.NewRecordWithData(grantKey, grantDbo)); err != nil {
			return zero, err
		}
		g := grantDbo.ToContract()
		out.Grant = &g
	}
	return out, nil
}

// RevokeHistoryGrant revokes a contributor's active HistoryGrant at commit so
// subsequent reads and publications immediately deny older-history access even
// while both contributor and viewer remain active members.
func (s *NativeHistoryService) RevokeHistoryGrant(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.RevokeHistoryGrantRequest,
) (contract4spaceus.HistoryGrant, error) {
	var zero contract4spaceus.HistoryGrant
	if s == nil || !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if strings.TrimSpace(request.ActorUID) == "" {
		return zero, contract4spaceus.ErrHistoryUnauthorized
	}
	if isNilHistoryParticipant(s.membershipAuthority) {
		return zero, contract4spaceus.ErrPrivateMembershipUnavailable
	}
	if isNilHistoryParticipant(s.sourceParticipant) {
		return zero, fmt.Errorf("%w: source participant is required for grant revocation", contract4spaceus.ErrHistoryStaleAuthority)
	}

	// Phase 1: Reads ONLY.
	snap, err := s.lifecycleAuthority.ReadSpaceLifecycleAndLineageInSession(ctx, tx, request.SpaceID)
	if err != nil {
		return zero, err
	}
	if snap.Status != dbmodels.StatusActive {
		return zero, contract4spaceus.ErrHistoryInvalidState
	}
	if request.ExpectedLineageID != "" && snap.LineageID != request.ExpectedLineageID {
		return zero, contract4spaceus.ErrSpaceLineageMismatch
	}

	grantID := strings.TrimSpace(request.GrantID)
	if grantID == "" {
		contributorUID := request.ContributorUID
		if contributorUID == "" {
			contributorUID = request.ActorUID
		}
		viewerAdmissionID := request.ViewerAdmissionID
		if viewerAdmissionID == "" && request.ViewerUID != "" {
			if err := dbo4spaceus.ValidateHistoryDocToken("viewerUID", request.ViewerUID); err != nil {
				return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
			}
			ptrKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryActiveAdmissionsCollection, request.ViewerUID)
			var ptr dbo4spaceus.HistoryActiveAdmissionDbo
			ptrRec := dalrecord.NewRecordWithData(ptrKey, &ptr)
			pErr := tx.Get(ctx, ptrRec)
			if pErr != nil && !dalrecord.IsNotFound(pErr) {
				return zero, pErr
			}
			if pErr == nil && ptrRec.Exists() {
				viewerAdmissionID = ptr.AdmissionID
			}
		}
		if contributorUID == "" || request.ViewerUID == "" || viewerAdmissionID == "" {
			return zero, fmt.Errorf("%w: grantID or (contributorUID, viewerUID, viewerAdmissionID) is required", facade.ErrBadRequest)
		}
		grantID = dbo4spaceus.HistoryPairAdmissionSlotID(contributorUID, request.ViewerUID, viewerAdmissionID)
	}
	if err := dbo4spaceus.ValidateHistoryDocToken("grantID", grantID); err != nil {
		return zero, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}

	grantKey := dbo4spaceus.NewHistorySubcollectionItemKey(request.SpaceID, snap.LineageID, dbo4spaceus.HistoryGrantsCollection, grantID)
	var grant dbo4spaceus.HistoryGrantDbo
	grantRec := dalrecord.NewRecordWithData(grantKey, &grant)
	if err := tx.Get(ctx, grantRec); err != nil {
		if dalrecord.IsNotFound(err) {
			return zero, contract4spaceus.ErrHistoryNotFound
		}
		return zero, err
	}
	if !grantRec.Exists() || grant.LineageID != snap.LineageID {
		return zero, contract4spaceus.ErrHistoryNotFound
	}

	actorUser, err := s.readActiveUserInSession(ctx, tx, request.ActorUID)
	if err != nil {
		return zero, err
	}
	actorContinuity := actorUser.Data.AccountContinuityID
	if request.ActorUID != grant.ContributorUID {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	if grant.ContributorAccountContinuityID != "" && grant.ContributorAccountContinuityID != actorContinuity {
		return zero, contract4spaceus.ErrHistoryForbidden
	}
	actorProof, pErr := s.membershipAuthority.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:                     request.SpaceID,
		ExpectedLineageID:           snap.LineageID,
		ActorUID:                    request.ActorUID,
		ExpectedAccountContinuityID: actorContinuity,
		SubjectKind:                 contract4spaceus.PrivateMembershipSubjectMember,
		RequireLineage:              true,
	})
	if pErr != nil {
		return zero, pErr
	}
	if _, aErr := s.readVerifiedActiveAdmissionInSession(ctx, tx, request.SpaceID, snap.LineageID, actorProof); aErr != nil {
		return zero, aErr
	}

	if request.ExpectedAuthorityVersion > 0 && grant.AuthorityVersion != request.ExpectedAuthorityVersion {
		return zero, contract4spaceus.ErrHistoryConflict
	}
	if grant.Status != contract4spaceus.HistoryGrantActive {
		return zero, fmt.Errorf("%w: grant is not active", contract4spaceus.ErrHistoryInvalidState)
	}

	invMut, err := s.sourceParticipant.PrepareGrantInvalidationInTransaction(ctx, tx, request.SpaceID, snap.LineageID, grant.ContributorUID, grant.ViewerUID)
	if err != nil {
		return zero, err
	}

	if isNilHistoryParticipant(invMut) || invMut.RemainingCopies() != 0 {
		return zero, contract4spaceus.ErrHistoryErasureIncomplete
	}
	// Phase 2: Writes ONLY.
	revokedAt := persistTimeTrunc(s.effectiveNow(request.Now))
	if grant.ScanKey == "" {
		grant.ScanKey = grant.GrantID
	}
	grant.Status = contract4spaceus.HistoryGrantRevoked
	grant.RevokedAt = &revokedAt
	grant.RevokeReason = "contributor_revoked"
	grant.AuthorityVersion++
	if err := tx.Set(ctx, grantRec); err != nil {
		return zero, err
	}
	if invMut != nil {
		if err := invMut.Apply(ctx, tx); err != nil {
			return zero, err
		}
	}
	return grant.ToContract(), nil
}

func (s *NativeHistoryService) prepareLineageAnchorIfMissing(
	ctx context.Context,
	tx dal.ReadTransaction,
	snap contract4spaceus.SpaceLifecycleAndLineageSnapshot,
	now time.Time,
) (dalrecord.Record, error) {
	anchorKey := dbo4spaceus.NewHistoryLineageKey(snap.SpaceID, snap.LineageID)
	var existing dbo4spaceus.HistoryLineageDbo
	rec := dalrecord.NewRecordWithData(anchorKey, &existing)
	err := tx.Get(ctx, rec)
	if err == nil && rec.Exists() {
		if vErr := existing.Validate(); vErr != nil || existing.LineageID != snap.LineageID {
			return nil, contract4spaceus.ErrSpaceLineageUnavailable
		}
		return nil, nil
	}
	if err != nil && !dalrecord.IsNotFound(err) {
		return nil, err
	}
	originOwner := snap.CreatedBy
	if strings.TrimSpace(originOwner) == "" {
		return nil, contract4spaceus.ErrSpaceLineageUnavailable
	}
	originContinuity := snap.CreatedByAccountContinuityID
	if !contract4spaceus.IsCanonicalAccountContinuityID(originContinuity) {
		// A current account at CreatedBy's UID cannot establish who owned an old
		// Space. Retain legacy data until native original-owner evidence exists.
		return nil, contract4spaceus.ErrSpaceLineageUnavailable
	}

	createdAt := snap.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	anchor := &dbo4spaceus.HistoryLineageDbo{
		Version:                        1,
		SpaceID:                        snap.SpaceID,
		ParentSpaceID:                  snap.ParentSpaceID,
		SpaceType:                      snap.SpaceType,
		InviteGate:                     snap.InviteGate,
		LineageID:                      snap.LineageID,
		OriginOwnerUID:                 originOwner,
		OriginOwnerAccountContinuityID: originContinuity,
		EnrollmentMode:                 "created",
		CreatedAt:                      persistTimeTrunc(createdAt),
	}
	if vErr := anchor.Validate(); vErr != nil {
		return nil, vErr
	}
	return dalrecord.NewRecordWithData(anchorKey, anchor), nil
}

func (s *NativeHistoryService) hasOlderSharedItemsForContributorInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	contributorUID string,
	admittedAt time.Time,
) (bool, time.Duration, string, error) {
	lineageParent := dbo4spaceus.NewHistoryLineageKey(spaceID, lineageID)
	q := dal.From(dal.NewCollectionRef(dbo4spaceus.HistoryResourcesCollection, "", lineageParent)).
		NewQuery().
		WhereField("contributorUID", dal.Equal, contributorUID).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(dbo4spaceus.HistoryResourcesCollection, reflect.String, lineageParent),
				&dbo4spaceus.HistoryResourceDbo{},
			)
		})
	recs, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, tx)
	if err != nil {
		return false, 0, "", err
	}
	ttl := contract4spaceus.DefaultHistoryRequestExpiryTTL
	for _, r := range recs {
		data := r.Data().(*dbo4spaceus.HistoryResourceDbo)
		if data.Status != contract4spaceus.HistoryResourceStatusActive ||
			data.Tombstone != nil ||
			data.Visibility != contract4spaceus.HistoryVisibilityShared {
			continue
		}
		p, pErr := s.policyForKind(data.Kind)
		if pErr != nil {
			continue
		}
		windowStart := admittedAt.Add(-p.NewMemberHistoryWindow)
		if data.CreatedAt.Before(windowStart) {
			return true, p.RequestExpiryTTL, data.ContributorAccountContinuityID, nil
		}
		ttl = p.RequestExpiryTTL
	}
	return false, ttl, "", nil
}

type historyCursorPayload struct {
	Purpose             string            `json:"p"`
	SpaceID             coretypes.SpaceID `json:"s"`
	LineageID           string            `json:"l"`
	ViewerUID           string            `json:"u"`
	AccountContinuityID string            `json:"c,omitempty"`
	AdmissionID         string            `json:"a,omitempty"`
	LastOrderKey        string            `json:"k"`
}

func (s *NativeHistoryService) encodeCursor(payload historyCursorPayload) (string, error) {
	encode := s.cursorJSONEncoder
	if encode == nil {
		encode = json.Marshal
	}
	raw, err := encode(payload)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.cursorSecret)
	_, _ = mac.Write(raw)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + hex.EncodeToString(sig), nil
}

func (s *NativeHistoryService) decodeCursor(
	token string,
	expectedPurpose string,
	expectedSpaceID coretypes.SpaceID,
	expectedLineageID string,
	expectedViewerUID string,
	expectedAccountContinuityID string,
	expectedAdmissionID string,
) (historyCursorPayload, error) {
	var zero historyCursorPayload
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return zero, fmt.Errorf("%w: malformed history cursor", contract4spaceus.ErrHistoryStaleAuthority)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, fmt.Errorf("%w: invalid history cursor encoding", contract4spaceus.ErrHistoryStaleAuthority)
	}
	sig, err := hex.DecodeString(parts[1])
	if err != nil {
		return zero, fmt.Errorf("%w: invalid history cursor signature", contract4spaceus.ErrHistoryStaleAuthority)
	}
	mac := hmac.New(sha256.New, s.cursorSecret)
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return zero, fmt.Errorf("%w: tampered history cursor", contract4spaceus.ErrHistoryStaleAuthority)
	}
	var payload historyCursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return zero, fmt.Errorf("%w: invalid history cursor payload", contract4spaceus.ErrHistoryStaleAuthority)
	}
	if payload.SpaceID != expectedSpaceID ||
		payload.ViewerUID != expectedViewerUID ||
		payload.AccountContinuityID != expectedAccountContinuityID {
		return zero, fmt.Errorf("%w: cursor viewer or space mismatch", contract4spaceus.ErrHistoryForbidden)
	}
	if payload.Purpose != expectedPurpose {
		return zero, fmt.Errorf("%w: cursor purpose mismatch", facade.ErrBadRequest)
	}
	if payload.LineageID != expectedLineageID || payload.AdmissionID != expectedAdmissionID {
		return zero, contract4spaceus.ErrHistoryStaleAuthority
	}
	if strings.TrimSpace(payload.LastOrderKey) == "" {
		return zero, fmt.Errorf("%w: empty cursor orderKey", facade.ErrBadRequest)
	}
	return payload, nil
}

func isTypedNilReadTransaction(tx dal.ReadTransaction) bool {
	if tx == nil {
		return true
	}
	rv := reflect.ValueOf(tx)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// Typed nil implementations are unavailable just like an absent participant.
func isNilHistoryParticipant(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}
