package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// JoinInfoRequest request
type JoinInfoRequest struct {
	InviteID string `json:"inviteID"` // InviteDbo ContactID
	Pin      string `json:"pin"`
}

// Validate validates request
func (v *JoinInfoRequest) Validate() error {
	if v.InviteID == "" {
		return validation.NewErrRecordIsMissingRequiredField("id")
	}
	if v.Pin == "" {
		return validation.NewErrRequestIsMissingRequiredField("pin")
	}
	if _, err := strconv.Atoi(v.Pin); err != nil {
		return validation.NewErrBadRequestFieldValue("pin", "%pin is expected to be an integer")
	}
	return nil
}

type InviteInfo struct {
	Created time.Time                `json:"created"`
	Status  dbo4invitus.InviteStatus `json:"status"`
	From    dbo4invitus.InviteFrom   `json:"from"`
	To      *dbo4invitus.InviteTo    `json:"to"`
	Message string                   `json:"message,omitempty"`
}

func (v InviteInfo) Validate() error {
	if v.Status == "" {
		return validation.NewErrRecordIsMissingRequiredField("status")
	}
	if v.Created.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("created")
	}
	if err := v.From.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("from", err.Error())
	}
	if err := v.To.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("to", err.Error())
	}
	return nil
}

// JoinInfoResponse response
type JoinInfoResponse struct {
	SpaceID coretypes.SpaceID                                   `json:"spaceID"`
	Space   dbo4invitus.InviteSpace                             `json:"space"`
	Invite  InviteInfo                                          `json:"invite"`
	Member  *dbmodels.DtoWithID[*briefs4contactus.ContactBrief] `json:"member"`
}

func (v JoinInfoResponse) Validated() error {
	if err := v.Space.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("space", err.Error())
	}
	if err := v.Invite.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("space", err.Error())
	}
	if nil == v.Member {
		return validation.NewErrRecordIsMissingRequiredField("member")
	}
	if err := v.Member.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("member", err.Error())
	}
	return nil
}

// GetSpaceJoinInfo return join info
func GetSpaceJoinInfo(ctx context.Context, request JoinInfoRequest) (response JoinInfoResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return
	}
	return service.getSpaceJoinInfo(ctx, request)
}

func (s *Service) GetSpaceJoinInfo(ctx context.Context, request JoinInfoRequest) (response JoinInfoResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	return s.getSpaceJoinInfo(ctx, request)
}

func (s *Service) getSpaceJoinInfo(ctx context.Context, request JoinInfoRequest) (response JoinInfoResponse, err error) {

	var invite InviteEntry
	var refusal error
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if invite, err = GetPersonalInviteByID(ctx, tx, request.InviteID); err != nil {
			return err
		}
		if invite.Data.To == nil {
			// A mass invite names no invitee, so this route has nothing to show
			// for it. Before the PIN check: it was a right-or-wrong oracle, a 403
			// or a nil dereference, on the short PINs some mass invites carry.
			refusal = ErrInviteUnavailable
			return nil
		}
		refusal, err = spendInvitePinAttempt(ctx, tx, invite, request.Pin)
		return err
	})
	// An unknown invite ID is a BAD REQUEST, not a server error: the ID comes
	// from a link the caller pasted, so a withdrawn invite or a typo is normal
	// user input. As a 500 it paged on-call and told the invitee nothing.
	if dalrecord.IsNotFound(err) {
		err = validation.NewErrBadRequestFieldValue("id",
			"invite not found by ID: "+request.InviteID)
		return
	}
	if err != nil {
		err = fmt.Errorf("failed to get invite record by ID=%s: %w", request.InviteID, err)
		return
	}
	if errors.Is(refusal, ErrInvitePinDoesNotMatch) {
		err = fmt.Errorf("%v: %w",
			validation.NewErrBadRequestFieldValue("pin", "invalid pin"),
			facade.ErrForbidden,
		)
		return
	}
	if refusal != nil {
		err = refusal
		return
	}

	inviteDbo := invite.Data
	// After the PIN check, so a caller without the PIN learns nothing of the
	// invite's state.
	if !isInviteLiveForJoinInfo(inviteDbo, time.Now()) {
		if isReopenableAcceptedInvite(inviteDbo) {
			return acceptedInviteJoinInfo(inviteDbo), nil
		}
		err = ErrInviteUnavailable
		return
	}
	var memberBrief *briefs4contactus.ContactBrief
	if inviteDbo.To.ContactID != "" {
		if memberBrief, err = contactusAccess.GetSpaceMemberContactBrief(ctx, s.db, inviteDbo.SpaceID, inviteDbo.To.ContactID); err != nil {
			err = fmt.Errorf("failed to get space member's contact record: %w", err)
			return
		}
	}
	if inviteDbo.Space != nil {
		response.Space = *inviteDbo.Space

	}
	response.SpaceID = inviteDbo.SpaceID
	response.Invite.Status = inviteDbo.Status
	response.Invite.Created = inviteDbo.CreatedAt
	response.Invite.From = inviteDbo.From
	response.Invite.To = inviteDbo.To
	response.Invite.Message = inviteDbo.Message
	if inviteDbo.To.ContactID != "" {
		response.Member = &dbmodels.DtoWithID[*briefs4contactus.ContactBrief]{
			ID:   inviteDbo.To.ContactID,
			Data: memberBrief,
		}
	}
	return response, nil
}

// isInviteLiveForJoinInfo reports whether an invite may still be described in
// full. A revoked, accepted, declined or expired one is not: its PIN has no
// further use, yet it would keep reading out the invitee's address, including
// after an invite was revoked and replaced.
func isInviteLiveForJoinInfo(invite *dbo4invitus.InviteDbo, now time.Time) bool {
	return dbo4invitus.IsPendingLikeInviteStatus(invite.Status) &&
		(invite.Expires.IsZero() || invite.Expires.After(now))
}

// isReopenableAcceptedInvite reports whether an accepted invite still answers,
// in the reduced form of acceptedInviteJoinInfo. DataTug's join page needs
// spaceID from join_info to send a member who reopens their link to the project,
// and to resume a join interrupted after the invite was claimed. Only product
// gates use that flow, and only a long PIN is safe to keep answering to.
func isReopenableAcceptedInvite(invite *dbo4invitus.InviteDbo) bool {
	return invite.Status == dbo4invitus.InviteStatusAccepted &&
		invite.Gate != "" && isLongInvitePin(invite.Pin)
}

// acceptedInviteJoinInfo carries what DataTug's join page reads, and nothing
// about the invitee: no `to`, no member, no inviter address, no message.
func acceptedInviteJoinInfo(invite *dbo4invitus.InviteDbo) (response JoinInfoResponse) {
	if invite.Space != nil {
		response.Space = *invite.Space
	}
	response.SpaceID = invite.SpaceID
	response.Invite.Status = invite.Status
	response.Invite.Created = invite.CreatedAt
	response.Invite.From.Title = invite.From.Title
	return response
}
