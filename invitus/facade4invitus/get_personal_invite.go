package facade4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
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

func getPersonalInviteRecords(ctx context.Context, getter dal.ReadSession, session SpaceContactsSession, inviteID string) (
	invite InviteEntry,
	member MemberContact,
	err error,
) {
	if inviteID == "" {
		err = validation.NewErrRequestIsMissingRequiredField("inviteID")
		return
	}
	if hasPrivateHostingInvitePrefix(inviteID) {
		return InviteEntry{}, member, errPersonalInviteUnavailable
	}
	invite = NewInviteEntry(inviteID)

	records := []record.Record{invite.Record}
	err = session.GetRecords(ctx, getter, records...)
	if isPrivateHostingInvite(inviteID, invite.Data) {
		return InviteEntry{}, member, errPersonalInviteUnavailable
	}
	if err != nil {
		return
	}
	if !session.SpaceModuleRecordExists() {
		err = validation.NewErrBadRequestFieldValue("spaceID",
			fmt.Sprintf("contactusSpace record not found by key=%v: record.Error=%v",
				session.SpaceModuleKey(), session.SpaceModuleRecordError()),
		)
		return
	}

	if !invite.Record.Exists() {
		err = validation.NewErrBadRequestFieldValue("inviteID",
			fmt.Sprintf("invite record not found in database by key=%v: record.Error=%v",
				invite.Record.Key(), invite.Record.Error()))
		return
	}

	// The invite must be one this path may claim BEFORE anything touches its
	// `To`. A real mass invite has To == nil -- InviteBase.Validate refuses a
	// mass record that carries `to` -- so dereferencing To.ContactID below
	// panicked on every stored mass invite, and the route answered 500.
	//
	// The preconditions were close to nil: any authenticated user, any spaceID,
	// and a mass-invite id, with no pin required, because this flow runs under
	// facade.SpaceAccessAuthorizedByCaller so a not-yet-member can claim.
	// Nothing was mutated -- the panic preceded every write -- but it was a
	// reliable crash oracle.
	//
	// The type gate also exists in validatePersonalInviteClaimTarget, which the
	// caller runs next; it is repeated here because ordering is the actual bug.
	// A guard that runs after the dereference it is meant to protect is not a
	// guard.
	if err = validateInviteIsClaimableAsPersonal(invite); err != nil {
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

var errPersonalInviteUnavailable = validation.NewErrBadRequestFieldValue("inviteID", "invite not found")

// GetPersonal returns personal invite data
func GetPersonal(ctx facade.ContextWithUser, request GetPersonalInviteRequest) (response PersonalInviteResponse, err error) {
	if err = request.Validate(); err != nil {
		return
	}
	if hasPrivateHostingInvitePrefix(request.InviteID) {
		return response, errPersonalInviteUnavailable
	}
	return response, contactusAccess.RunReadonlySpaceContactsTx(ctx, ctx.User(), request.SpaceRequest, func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error {
		invite, _, err := getPersonalInviteRecords(ctx, tx, session, request.InviteID)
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
