package facade4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// GetPersonalInviteRequest holds parameters for creating a personal invite
type GetPersonalInviteRequest struct {
	dto4spaceus.SpaceRequest
	InviteID string `json:"inviteID"`
}

// Validate validates request
func (v *GetPersonalInviteRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if v.InviteID == "" {
		return validation.NewErrRecordIsMissingRequiredField("invite")
	}
	//if len(v.InviteID) != 8 {
	//	return models2spotbuddies.NewErrBadRequestFieldValue("invite", "unexpected length of invite id")
	//}
	return nil
}

// PersonalInviteResponse holds response data for created personal invite
type PersonalInviteResponse struct {
	Invite  *dbo4invitus.InviteDbo                    `json:"invite,omitempty"`
	Members map[string]*briefs4contactus.ContactBrief `json:"members,omitempty"`
}

func getPersonalInviteRecords(ctx context.Context, getter dal.ReadSession, session SpaceContactsSession, spaceID coretypes.SpaceID, inviteID string) (
	invite InviteEntry,
	member MemberContact,
	err error,
) {
	if inviteID == "" {
		err = validation.NewErrRequestIsMissingRequiredField("inviteID")
		return
	}
	invite = NewInviteEntry(inviteID)

	records := []record.Record{invite.Record}
	if err = session.GetRecords(ctx, getter, records...); err != nil {
		return
	}
	if !session.SpaceModuleRecordExists() {
		err = validation.NewErrBadRequestFieldValue("spaceID",
			fmt.Sprintf("contactusSpace record not found by key=%v: record.Error=%v",
				session.SpaceModuleKey(), session.SpaceModuleRecordError()),
		)
		return
	}

	// One answer for a missing invite and for an invite that is not a personal
	// one of this Space. It comes before anything touches `To`, which a mass
	// invite does not have.
	if !invite.Record.Exists() || invite.Data.SpaceID != spaceID || validateInviteIsClaimableAsPersonal(invite) != nil {
		invite = NewInviteEntry(inviteID)
		err = unknownInvite{validation.NewErrBadRequestFieldValue("inviteID",
			fmt.Sprintf("invite record not found in database by key=%v", invite.Key))}
		return
	}

	if member, err = session.LoadMemberContact(ctx, getter, invite.Data.To.ContactID); err != nil {
		return
	}

	if member.Record() != nil && !member.Record().Exists() {
		err = validation.NewErrBadRequestFieldValue("memberID",
			fmt.Sprintf("member record not found in database by key=%v: record.Error=%v",
				member.Record().Key(), member.Record().Error()))
		return
	}
	return
}

// GetPersonal returns personal invite data
func GetPersonal(ctx facade.ContextWithUser, request GetPersonalInviteRequest) (response PersonalInviteResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	try, err := inviteTries.Begin(ctx, request.InviteID, "")
	if err != nil {
		return
	}
	defer func() { try.End(outcomeOf(err)) }()
	return response, contactusAccess.RunReadonlySpaceContactsTx(ctx, ctx.User(), request.SpaceRequest, func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error {
		invite, _, err := getPersonalInviteRecords(ctx, tx, session, request.SpaceID, request.InviteID)
		if err != nil {
			return err
		}
		invite.Data.Pin = "" // Hide PIN code from visitor
		response = PersonalInviteResponse{
			Invite:  invite.Data,
			Members: make(map[string]*briefs4contactus.ContactBrief, len(session.Contacts())),
		}
		// TODO: Is this is a security breach in current implementation?
		//for id, contact := range contactusSpace.Data.Contacts {
		//	response.Members[id] = contact
		//}
		return nil
	})
}
