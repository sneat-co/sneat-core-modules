// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

var (
	contributorMu                 sync.RWMutex
	contactusBootstrapContributor contract4spaceus.ContactusBootstrapContributor
)

func rolesMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, r := range a {
		counts[r]++
	}
	for _, r := range b {
		if counts[r] <= 0 {
			return false
		}
		counts[r]--
	}
	return true
}

// RegisterContactusBootstrapContributor registers the neutral contact contributor for bootstrap.
// It is non-replaceable and non-clearable after trusted installation.
func RegisterContactusBootstrapContributor(c contract4spaceus.ContactusBootstrapContributor) {
	if c == nil {
		return
	}
	contributorMu.Lock()
	defer contributorMu.Unlock()
	if contactusBootstrapContributor != nil {
		return
	}
	contactusBootstrapContributor = c
}

func getContactusBootstrapContributor() contract4spaceus.ContactusBootstrapContributor {
	contributorMu.RLock()
	defer contributorMu.RUnlock()
	return contactusBootstrapContributor
}

// BootstrapReservedSpace executes trusted in-process bootstrap in a read-write transaction.
// No client DTO, token, header, configuration-selected principal, or DAL bypass grants authority.
func BootstrapReservedSpace(
	ctx context.Context,
	db dal.DB,
	request contract4spaceus.BootstrapReservedSpaceRequest,
) (contract4spaceus.BootstrapReservedSpaceResult, error) {
	if db == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("db is nil")
	}
	contributor := getContactusBootstrapContributor()
	if contributor == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("contactus bootstrap contributor is required")
	}
	var result contract4spaceus.BootstrapReservedSpaceResult
	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		result, err = bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), request, contributor)
		return err
	})
	return result, err
}

// BootstrapReservedSpaceTx runs bootstrap logic within a caller-provided transaction.
func BootstrapReservedSpaceTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	request contract4spaceus.BootstrapReservedSpaceRequest,
) (contract4spaceus.BootstrapReservedSpaceResult, error) {
	contributor := getContactusBootstrapContributor()
	if contributor == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("contactus bootstrap contributor is required")
	}
	return bootstrapReservedSpaceTxWorker(ctx, tx, now, request, contributor)
}

func bootstrapReservedSpaceTxWorker(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	request contract4spaceus.BootstrapReservedSpaceRequest,
	contributor contract4spaceus.ContactusBootstrapContributor,
) (contract4spaceus.BootstrapReservedSpaceResult, error) {
	return bootstrapReservedSpaceTxWorkerWithEpochFactory(ctx, tx, now, request, contributor, dbo4spaceus.NewSpaceLifecycleEpoch)
}

func bootstrapReservedSpaceTxWorkerWithEpochFactory(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	request contract4spaceus.BootstrapReservedSpaceRequest,
	contributor contract4spaceus.ContactusBootstrapContributor,
	epochFactory func() (string, error),
) (contract4spaceus.BootstrapReservedSpaceResult, error) {
	return bootstrapReservedSpaceTxWorkerWithFactories(ctx, tx, now, request, contributor,
		epochFactory, dbo4spaceus.NewSpaceLineageID, dbo4userus.NewAccountContinuityID)
}

func bootstrapReservedSpaceTxWorkerWithFactories(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	request contract4spaceus.BootstrapReservedSpaceRequest,
	contributor contract4spaceus.ContactusBootstrapContributor,
	epochFactory, lineageFactory, accountFactory func() (string, error),
) (contract4spaceus.BootstrapReservedSpaceResult, error) {
	if tx == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("tx is nil")
	}
	if contributor == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("contactus bootstrap contributor is required")
	}
	if err := request.Validate(); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("%w: %v", contract4spaceus.ErrReservedSpaceBootstrapInvalid, err)
	}

	policy, hasPolicy := contract4spaceus.GetSpaceRolePolicy(request.Gate)
	if !hasPolicy {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
			"%w: no registered role policy for gate %q", contract4spaceus.ErrReservedSpaceBootstrapInvalid, request.Gate)
	}
	if !slices.Contains(policy.ReservedSpaceIDs, request.SpaceID) {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
			"%w: space ID %q not declared in policy for gate %q",
			contract4spaceus.ErrReservedSpaceBootstrapInvalid, request.SpaceID, request.Gate)
	}
	if policy.RequiredMarker != "" && request.Marker != policy.RequiredMarker {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
			"%w: marker %q does not match required marker %q",
			contract4spaceus.ErrReservedSpaceBootstrapInvalid, request.Marker, policy.RequiredMarker)
	}
	for _, role := range request.SystemRoles {
		if !slices.Contains(policy.ReservedRoles, role) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: system role %q not declared in policy for gate %q",
				contract4spaceus.ErrReservedSpaceBootstrapInvalid, role, request.Gate)
		}
	}

	expectedSystemRoles := slices.Clone(request.SystemRoles)

	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	spaceErr := tx.Get(ctx, space.Record)

	user := dbo4userus.NewUserEntry(request.ReservedUserID)
	userErr := tx.Get(ctx, user.Record)

	if spaceErr == nil {
		// Space already exists. Verify dedicated server-owned provenance marker.
		if space.Data.BootstrapMarker != request.Marker {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: pre-existing space %s is unmarked or marker mismatch", contract4spaceus.ErrSquatterRejected, request.SpaceID)
		}
		// Marked space exists: check replay matching without adopting or altering.
		if space.Data.CreatedBy != request.OwnerUserID ||
			space.Data.Type != request.SpaceType ||
			space.Data.InviteGate != request.Gate ||
			!slices.Contains(space.Data.UserIDs, request.OwnerUserID) ||
			!slices.Contains(space.Data.UserIDs, request.ReservedUserID) ||
			space.Data.LifecycleEpoch == "" {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: mismatched owner, marker, type, gate, epoch, or membership on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if userErr != nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: reserved user missing on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if !user.Data.IsReservedUser(request.Marker) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: reserved user record is unmarked on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if user.Data.Spaces == nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: user spaces map is nil on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		brief := user.Data.Spaces[string(request.SpaceID)]
		if brief == nil || brief.UserContactID != request.SystemContactID {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: user space brief or contact ID mismatch on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if !rolesMatch(brief.Roles, expectedSystemRoles) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: user space brief roles do not match declared system roles on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}

		// Verify auth claim on replay
		claimKey := contract4authority.ReservedPrincipalClaimKey(request.ReservedUserID)
		var claim contract4authority.ReservedPrincipalClaim
		claimRecord := dalrecord.NewRecordWithData(claimKey, &claim)
		if err := tx.Get(ctx, claimRecord); err != nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: reserved principal claim missing on replay: %v", contract4spaceus.ErrReservedSpaceBootstrapInvalid, err)
		}
		if claim.Version != 1 ||
			claim.UID != request.ReservedUserID ||
			claim.SpaceID != string(request.SpaceID) ||
			claim.Gate != request.Gate ||
			claim.Marker != request.Marker ||
			claim.ContactID != request.SystemContactID ||
			!rolesMatch(claim.Roles, expectedSystemRoles) ||
			(claim.Role != "" && (!slices.Contains(claim.Roles, claim.Role) || claim.Role != expectedSystemRoles[0])) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: reserved principal claim mismatched on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}

		pClaimKey := contract4authority.PrincipalClaimKey(request.ReservedUserID)
		var pClaim struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}
		if err := tx.Get(ctx, dalrecord.NewRecordWithData(pClaimKey, &pClaim)); err != nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: principal claim missing on replay: %v", contract4spaceus.ErrReservedSpaceBootstrapInvalid, err)
		}
		if pClaim.Version != 1 || pClaim.Gate != request.Gate || pClaim.Marker != request.Marker {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: principal claim mismatched on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}

		// Verify canonical contact on replay
		contactKey := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, "contactus", "contacts", request.SystemContactID)
		var contact briefs4contactus.ContactBase
		contactRecord := dalrecord.NewRecordWithData(contactKey, &contact)
		if err := tx.Get(ctx, contactRecord); err != nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: system contact missing on replay: %v", contract4spaceus.ErrReservedSpaceBootstrapInvalid, err)
		}
		if contact.UserID != request.ReservedUserID || contact.Status != dbmodels.StatusActive {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: system contact user ID or status mismatch on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if contact.MembershipGeneration == "" || contact.BindingGeneration == "" ||
			claim.MembershipGeneration != contact.MembershipGeneration ||
			claim.BindingGeneration != contact.BindingGeneration {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: contact generation proof missing or mismatched with claim on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}
		if !rolesMatch(contact.Roles, expectedSystemRoles) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
				"%w: system contact roles do not match declared system roles on replay", contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		}

		return contract4spaceus.BootstrapReservedSpaceResult{
			SpaceID:         request.SpaceID,
			ReservedUserID:  request.ReservedUserID,
			SystemContactID: request.SystemContactID,
			Created:         false,
			Replayed:        true,
		}, nil
	} else if !dalrecord.IsNotFound(spaceErr) {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to read space: %w", spaceErr)
	}

	// Space does not exist. Check if user already exists (unmarked UID / squatter UID).
	if userErr == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
			"%w: pre-existing user %s is unmarked or cannot be adopted", contract4spaceus.ErrSquatterRejected, request.ReservedUserID)
	} else if !dalrecord.IsNotFound(userErr) {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to read user: %w", userErr)
	}

	// Build and validate contact records BEFORE any writes to ensure atomicity.
	// Pass an independent clone to protect the validated expected role slice.
	contributorRoles := slices.Clone(expectedSystemRoles)
	records, err := contributor.BuildBootstrapContactRecords(
		request.SpaceID,
		request.OwnerUserID,
		request.ReservedUserID,
		request.SystemContactID,
		contributorRoles,
		now,
	)
	if err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to build bootstrap contact records: %w", err)
	}
	if len(records) == 0 {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("contactus bootstrap contributor returned zero records")
	}

	// Find the canonical system contact record among contributed records
	expectedContactKey := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, "contactus", "contacts", request.SystemContactID)
	var canonicalContact *briefs4contactus.ContactBase
	for _, rec := range records {
		if nilBootstrapValue(rec) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("nil contact record returned by contributor")
		}
		data := rec.Data()
		if nilBootstrapValue(data) {
			return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("nil contact record data returned by contributor")
		}
		if v, ok := data.(interface{ Validate() error }); ok {
			if err := v.Validate(); err != nil {
				return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("invalid contact record data: %w", err)
			}
		}
		if rec.Key().String() == expectedContactKey.String() {
			switch v := data.(type) {
			case *briefs4contactus.ContactBase:
				canonicalContact = v
			case interface {
				GetContactBase() *briefs4contactus.ContactBase
				Validate() error
			}:
				canonicalContact = v.GetContactBase()
			}
		}
	}
	if canonicalContact == nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("canonical system contact record is missing from contributor output")
	}
	if canonicalContact.UserID != request.ReservedUserID {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("canonical contact user ID mismatch: got %q, want %q", canonicalContact.UserID, request.ReservedUserID)
	}
	if canonicalContact.Status != dbmodels.StatusActive {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("canonical contact status is not active: %v", canonicalContact.Status)
	}
	if canonicalContact.MembershipGeneration == "" || canonicalContact.BindingGeneration == "" {
		return contract4spaceus.BootstrapReservedSpaceResult{}, errors.New("canonical contact is missing required membership or binding generation proof")
	}
	if !rolesMatch(canonicalContact.Roles, request.SystemRoles) {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf(
			"%w: canonical contact roles %v do not match declared system roles %v", contract4spaceus.ErrReservedSpaceBootstrapInvalid, canonicalContact.Roles, request.SystemRoles)
	}

	// First-time bootstrap: establish marked space, marked user record, and system contact in the same transaction.
	epoch, err := epochFactory()
	if err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to mint space epoch: %w", err)
	}
	lineageID, err := lineageFactory()
	if err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to mint space lineage ID: %w", err)
	}

	// Bind modern native Space creation to the creator's persisted account
	// incarnation when one exists. Legacy/missing owner accounts stay unproven
	// for history enrollment instead of being guessed later from the UID.
	owner := dbo4userus.NewUserEntry(request.OwnerUserID)
	ownerErr := tx.Get(ctx, owner.Record)
	if ownerErr != nil && !dalrecord.IsNotFound(ownerErr) {
		return contract4spaceus.BootstrapReservedSpaceResult{}, ownerErr
	}
	var ownerContinuity string
	if ownerErr == nil && owner.Record.Exists() && owner.Data != nil && dbo4userus.IsValidAccountContinuityID(owner.Data.AccountContinuityID) {
		ownerContinuity = owner.Data.AccountContinuityID
	}

	spaceDbo := &dbo4spaceus.SpaceDbo{
		CreatedByAccountContinuityID: ownerContinuity,
		LifecycleEpoch:               epoch,
		LineageID:                    lineageID,
		InviteGate:                   request.Gate,
		BootstrapMarker:              request.Marker,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:    request.SpaceType,
			Title:   request.Title,
			Status:  dbmodels.StatusActive,
			Modules: []string{request.Marker},
		},
		WithUserIDs: dbmodels.WithUserIDs{
			UserIDs: []string{request.OwnerUserID, request.ReservedUserID},
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: request.OwnerUserID},
		},
	}
	spaceDbo.IncreaseVersion(now, request.OwnerUserID)
	if err := spaceDbo.Validate(); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("invalid space data: %w", err)
	}
	space = dbo4spaceus.NewSpaceEntryWithDbo(request.SpaceID, spaceDbo)

	userAccountContinuityID, err := accountFactory()
	if err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to mint system user account continuity ID: %w", err)
	}
	userDbo := new(dbo4userus.UserDbo)
	userDbo.AccountContinuityID = userAccountContinuityID
	userDbo.CreatedAt = now
	userDbo.CreatedBy = request.OwnerUserID
	userDbo.Type = briefs4contactus.ContactTypePerson
	userDbo.Names = &person.NameFields{FirstName: request.Title, LastName: "System"}
	userDbo.Status = dbmodels.StatusActive
	userDbo.CountryID = with.UnknownCountryID
	userDbo.Gender = "unknown"
	userDbo.AgeGroup = "unknown"
	userDbo.MarkAsReserved(request.Marker)

	userSpaceBrief := dbo4userus.UserSpaceBrief{
		SpaceBrief:    spaceDbo.SpaceBrief,
		UserContactID: request.SystemContactID,
		Roles:         slices.Clone(expectedSystemRoles),
	}
	userDbo.SetSpaceBrief(request.SpaceID, &userSpaceBrief)
	if err := userDbo.Validate(); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("invalid user data: %w", err)
	}
	user = dbo4userus.NewUserEntryWithDbo(request.ReservedUserID, userDbo)

	claimKey := contract4authority.ReservedPrincipalClaimKey(request.ReservedUserID)
	claim := contract4authority.ReservedPrincipalClaim{
		Version:              1,
		UID:                  request.ReservedUserID,
		SpaceID:              string(request.SpaceID),
		Gate:                 request.Gate,
		Marker:               request.Marker,
		ContactID:            request.SystemContactID,
		Role:                 expectedSystemRoles[0],
		Roles:                slices.Clone(expectedSystemRoles),
		MembershipGeneration: canonicalContact.MembershipGeneration,
		BindingGeneration:    canonicalContact.BindingGeneration,
	}
	claimRecord := dalrecord.NewRecordWithData(claimKey, &claim)

	principalClaimKey := contract4authority.PrincipalClaimKey(request.ReservedUserID)
	principalClaimRecord := dalrecord.NewRecordWithData(principalClaimKey, &struct {
		Version int    `firestore:"version" json:"version"`
		Gate    string `firestore:"gate" json:"gate"`
		Marker  string `firestore:"marker" json:"marker"`
	}{
		Version: 1,
		Gate:    request.Gate,
		Marker:  request.Marker,
	})

	if err := tx.Insert(ctx, space.Record); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to insert space: %w", err)
	}
	if err := tx.Insert(ctx, user.Record); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to insert user: %w", err)
	}
	if err := tx.Insert(ctx, claimRecord); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to insert reserved principal claim: %w", err)
	}
	if err := tx.Insert(ctx, principalClaimRecord); err != nil {
		return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to insert principal claim: %w", err)
	}

	for _, r := range records {
		if err := tx.Insert(ctx, r); err != nil {
			return contract4spaceus.BootstrapReservedSpaceResult{}, fmt.Errorf("failed to insert contact record: %w", err)
		}
	}

	return contract4spaceus.BootstrapReservedSpaceResult{
		SpaceID:         request.SpaceID,
		ReservedUserID:  request.ReservedUserID,
		SystemContactID: request.SystemContactID,
		Created:         true,
		Replayed:        false,
	}, nil
}

// VerifySystemPrincipalInTransaction re-reads the canonical current contact and private
// generation proof in the mutation transaction on every attempt.
// It distinguishes intended role loss with valid owner pause evidence from unexplained loss;
// neither permits system writes.
func VerifySystemPrincipalInTransaction(
	ctx context.Context,
	tx dal.ReadSession,
	params contract4spaceus.VerifySystemPrincipalParams,
) error {
	if tx == nil {
		return errors.New("read session is nil")
	}
	if params.SpaceID == "" ||
		params.ContactID == "" ||
		params.ExpectedUserID == "" ||
		params.Gate == "" ||
		params.RequiredRole == "" ||
		params.ExpectedMembershipGeneration == "" ||
		params.ExpectedBindingGeneration == "" {
		return errors.New("missing required principal parameters")
	}

	policy, hasPolicy := contract4spaceus.GetSpaceRolePolicy(params.Gate)
	if !hasPolicy ||
		!slices.Contains(policy.ReservedSpaceIDs, params.SpaceID) ||
		!slices.Contains(policy.ReservedRoles, params.RequiredRole) {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}

	// 1. Read and bind current owned Space on ALL paths (including role-present)
	space := dbo4spaceus.NewSpaceEntry(params.SpaceID)
	if err := tx.Get(ctx, space.Record); err != nil {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}
	if space.Data == nil ||
		space.Data.Status != dbmodels.StatusActive ||
		(policy.RequiredSpaceType != "" && space.Data.Type != policy.RequiredSpaceType) ||
		space.Data.InviteGate != params.Gate ||
		(policy.RequiredMarker != "" && space.Data.BootstrapMarker != policy.RequiredMarker) {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}

	// 2. Read and bind reserved principal claim
	claimKey := contract4authority.ReservedPrincipalClaimKey(params.ExpectedUserID)
	var claim contract4authority.ReservedPrincipalClaim
	if err := tx.Get(ctx, dalrecord.NewRecordWithData(claimKey, &claim)); err != nil {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}
	if claim.Version != 1 ||
		claim.UID != params.ExpectedUserID ||
		claim.SpaceID != string(params.SpaceID) ||
		claim.Gate != params.Gate ||
		(policy.RequiredMarker != "" && claim.Marker != policy.RequiredMarker) ||
		claim.ContactID != params.ContactID ||
		!slices.Contains(claim.Roles, params.RequiredRole) ||
		(claim.Role != "" && !slices.Contains(claim.Roles, claim.Role)) {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}

	// 3. Read canonical contact
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(params.SpaceID, "contactus", "contacts", params.ContactID)
	var contact briefs4contactus.ContactBase
	contactRecord := dalrecord.NewRecordWithData(contactKey, &contact)
	if err := tx.Get(ctx, contactRecord); err != nil {
		if dalrecord.IsNotFound(err) {
			return contract4spaceus.ErrSystemRoleLossUnexplained
		}
		return err
	}

	if contact.Status != dbmodels.StatusActive || contact.UserID != params.ExpectedUserID {
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}

	// A marked bootstrap owns a canonical reserved User as well as a contact.
	// Legacy unmarked role policies retain their existing contact-only contract.
	if policy.RequiredMarker != "" {
		user := dbo4userus.NewUserEntry(params.ExpectedUserID)
		if err := tx.Get(ctx, user.Record); err != nil {
			return contract4spaceus.ErrSystemRoleLossUnexplained
		}
		if user.Data == nil || !user.Data.IsReservedUser(policy.RequiredMarker) || user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" || !dbo4userus.IsValidAccountContinuityID(user.Data.AccountContinuityID) {
			return contract4spaceus.ErrSystemRoleLossUnexplained
		}
		brief := user.Data.GetUserSpaceInfoByID(params.SpaceID)
		if brief == nil || brief.UserContactID != params.ContactID || !slices.Contains(user.Data.SpaceIDs, string(params.SpaceID)) || !slices.Contains(space.Data.UserIDs, params.ExpectedUserID) {
			return contract4spaceus.ErrSystemRoleLossUnexplained
		}
	}

	// 4. Role missing branch: check intended owner pause
	if !slices.Contains(contact.Roles, params.RequiredRole) {
		if params.OwnerPauseReceipt != nil && params.OwnerPauseVerifier != nil {
			if err := params.OwnerPauseReceipt.Validate(); err == nil {
				if params.OwnerPauseReceipt.OwnerUserID != params.ExpectedUserID &&
					params.OwnerPauseReceipt.SpaceEpoch == space.Data.LifecycleEpoch {
					if err := params.OwnerPauseVerifier(ctx, tx, params.SpaceID, params.OwnerPauseReceipt); err == nil {
						return contract4spaceus.ErrSystemRoleLossIntended
					}
				}
			}
		}
		return contract4spaceus.ErrSystemRoleLossUnexplained
	}

	// 5. Active write proof must bind registration, canonical contact and the
	// caller snapshot. An intended owner pause above is a denial classification,
	// not write authority, and deliberately survives rotation of the old proof.
	if claim.MembershipGeneration != params.ExpectedMembershipGeneration || claim.BindingGeneration != params.ExpectedBindingGeneration || contact.MembershipGeneration != claim.MembershipGeneration || contact.BindingGeneration != claim.BindingGeneration {
		return contract4spaceus.ErrGenerationProofLost
	}

	return nil
}

// A typed-nil owning record/data pointer must not reach its Validate/getter.
func nilBootstrapValue(v any) bool {
	if v == nil {
		return true
	}
	value := reflect.ValueOf(v)
	return (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) && value.IsNil()
}
