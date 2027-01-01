package facade4invitus

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// CreateMassInviteRequest parameters for creating a mass invite
type CreateMassInviteRequest struct {
	Invite dbo4invitus.InviteDbo `json:"invite"`
}

// Validate validates parameters for creating a mass invite.
//
// The type check is what keeps this endpoint a MASS-invite endpoint. The
// request body is a whole dbo4invitus.InviteDbo, so without it a caller could
// post a body shaped as a PERSONAL invite -- into any space, granting any role,
// with any fromUserID -- and it would be written into the very same "invites"
// collection that ClaimPersonalInvite reads from, becoming a claimable
// capability. See CreateMassInvite for the rest of the server-owned fields.
//
// SpaceID is required only when MemberRole is set. MemberRole is what a claim
// turns into a granted space role (see updateContactusSpaceRecord); an invite
// that grants none has nothing for the space-membership gate below to
// protect, and requiring a space anyway would refuse the legitimate spaceless
// mass invites several products mint today with no space concept at all: a
// poker/preferans table or game link, a commitius referee grant (ADR 0009:
// commitments are spaceless), and a togethered user-to-user profile share.
// validateGrantableMemberRole already treats an empty MemberRole as
// automatically grantable for the identical reason -- this mirrors that
// existing risk model rather than inventing a new one.
func (request *CreateMassInviteRequest) Validate() error {
	if request.Invite.Type != dbo4invitus.InviteTypeMass {
		return validation.NewErrBadRequestFieldValue("invite.type",
			fmt.Sprintf("this endpoint creates mass invites only, got: %q", request.Invite.Type))
	}
	if request.Invite.Gift != nil && request.Invite.Product == "" {
		return fmt.Errorf("%w: %w", ErrInviteGiftNeedsProduct, validation.NewErrRecordIsMissingRequiredField("invite.product"))
	}
	if request.Invite.MemberRole != "" && request.Invite.SpaceID == "" {
		return validation.NewErrRequestIsMissingRequiredField("invite.spaceID")
	}
	return request.Invite.Validate()
}

// CreateMassInvite creates a mass invite
func CreateMassInvite(
	ctx facade.ContextWithUser,
	request CreateMassInviteRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (response CreateInviteResponse, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return
	}
	return service.CreateMassInvite(ctx, request, getRemoteClientInfo)
}

func (s *Service) CreateMassInvite(
	ctx facade.ContextWithUser,
	request CreateMassInviteRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (response CreateInviteResponse, err error) {
	if err = followsThePINRule(request); err != nil {
		return
	}
	return s.createMassInvite(ctx, request, getRemoteClientInfo, nil)
}

// writeMassInvite stores an invite, or finds the one that is already there.
type writeMassInvite = func(ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest) (CreateInviteResponse, error)

// createMassInvite keeps authorization identical for fresh and reserved IDs.
// Only the in-process Go API says how to write an invite, never the HTTP DTO.
// Without it, the invite gets a random code.
func (s *Service) createMassInvite(
	ctx facade.ContextWithUser,
	request CreateMassInviteRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
	write writeMassInvite,
) (response CreateInviteResponse, err error) {
	defer func() { err = HideCode(err, response.Invite.ID) }() // a commit that failed
	userCtx := ctx.User()
	if userCtx == nil || userCtx.GetUserID() == "" {
		return response, errors.New("user context is required")
	}
	uid := userCtx.GetUserID()

	// Server-owned identity fields are overwritten BEFORE validation, so a
	// spoofed fromUserID cannot be attributed to another user and a forged
	// client info cannot be stored. Validate() then runs over what will
	// actually be written (it also cross-checks From.UserID == FromUserID).
	request.Invite.FromUserID = uid
	request.Invite.From.UserID = uid
	if getRemoteClientInfo != nil {
		request.Invite.Created.Client = getRemoteClientInfo()
	} else {
		request.Invite.Created.Client = dbmodels.RemoteClientInfo{}
	}
	if request.Invite.CreatedAt.IsZero() {
		request.Invite.CreatedAt = time.Now()
	}
	// Firestore keeps microseconds. The same request gives the same cut expiry, so
	// a repeated one still has the terms of the stored invite.
	request.Invite.Expires = request.Invite.Expires.Truncate(time.Microsecond)

	if err = request.Validate(); err != nil {
		return response, fmt.Errorf("invalid request: %w", err)
	}
	if write == nil {
		if dbo4invitus.IsProductOwnedTargetType(request.Invite.TargetType) {
			return response, fmt.Errorf("invalid request: %w", validation.NewErrBadRequestFieldValue("invite.targetType",
				"is owned by its product and can not be created through this endpoint"))
		}
		write = createMassInviteTx
	}

	if request.Invite.SpaceID == "" {
		// Spaceless mass invite: Validate() above already refused this unless
		// MemberRole is also empty, so there is no space role this invite can
		// grant and therefore no membership boundary to enforce. Write it the
		// same way CreateMassInvite always did before the space-membership gate
		// existed -- a bare DB transaction, no contactusAccess involved.
		if s.db == nil {
			return response, errors.New("facade4invitus: database is not registered")
		}
		err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var txErr error
			response, txErr = write(ctx, tx, request)
			return txErr
		})
		return response, err
	}

	if s.contactusAccess == nil {
		return response, errors.New("facade4invitus: contactus access is not registered")
	}

	// Run inside a contactus SPACE transaction rather than a bare DB
	// transaction. This is what enforces that the caller actually belongs to
	// request.Invite.SpaceID (dal4spaceus.authorizeSpaceAccess) -- previously
	// this endpoint wrote into ANY space with no membership check at all -- and
	// it is also what makes the caller's own roles available for the role cap
	// below.
	err = s.contactusAccess.RunSpaceContactsTx(ctx, dto4spaceus.SpaceRequest{SpaceID: request.Invite.SpaceID},
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error {
			if err := session.GetRecords(ctx, tx); err != nil {
				return err
			}
			// A gated Space admits people only through its product's own flow.
			// A mass invite would be claimable through the generic ClaimInvite
			// by anyone holding it, so none is minted there.
			if spaceInviteGate(session.Space()) != "" {
				return ErrInviteGated
			}
			// Deterministic, least-authority-first: same authority cap as the
			// personal-invite route, so it must resolve the caller the same way.
			_, callerBrief := contactBriefByUserID(session, uid)
			if callerBrief == nil {
				return fmt.Errorf(
					"%w: current user does not belong to the space: user={id=%s}, space={id=%s}",
					facade.ErrForbidden, uid, request.Invite.SpaceID)
			}
			// Same cap as the personal-invite route: a mass invite grants its
			// MemberRole to every claimant, so it must not be a cheaper way to
			// hand out an elevated role.
			if err := validateGrantableMemberRole(callerBrief, request.Invite.MemberRole); err != nil {
				return err
			}
			response, err = write(ctx, tx, request)
			return err
		})
	return response, err
}

// needsPIN is a seam for tests.
var needsPIN = dbo4invitus.NeedsPIN

func followsThePINRule(request CreateMassInviteRequest) error {
	if request.Invite.Pin == "" && dbo4invitus.MayLackPIN(request.Invite.TargetType) && needsPIN(request.Invite.TargetType) {
		return fmt.Errorf("invalid request: %w", validation.NewErrRecordIsMissingRequiredField("invite.pin"))
	}
	return nil
}

// massCodeTries is enough: with a billion codes in use, one of 10,000 is taken.
const massCodeTries = 5

// massCodeEntropy is a seam for tests.
var massCodeEntropy = rand.Reader

// createMassInviteTx gives the invite a random code of AccessCodeLength. It
// never touches the invite of a code that is taken.
func createMassInviteTx(
	ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest,
) (
	response CreateInviteResponse, err error,
) {
	for range massCodeTries {
		var code string
		if code, err = dbo4invitus.RandomCode(massCodeEntropy, dbo4invitus.AccessCodeLength); err != nil {
			return
		}
		if err = tx.Get(ctx, NewMassInviteEntry(code).Record); err == nil {
			continue
		}
		if !record.IsNotFound(err) {
			return response, fmt.Errorf("failed to check an invite code: %w", HideCode(err, code))
		}
		invite := NewMassInviteEntryWithDbo(code, &request.Invite)
		if err = tx.Insert(ctx, invite.Record); err == nil {
			response.Invite = invite
		}
		return response, HideCode(err, code)
	}
	return response, fmt.Errorf("no free invite code in %d tries", massCodeTries)
}
