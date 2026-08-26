package facade4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// JoinSpaceRequest request
type JoinSpaceRequest struct {
	dto4spaceus.SpaceRequest
	InviteID string `json:"inviteID"`
	Pin      string `json:"pin"`
}

// Validate validates request
func (v *JoinSpaceRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if v.InviteID == "" {
		return validation.NewErrRecordIsMissingRequiredField("invite")
	}
	if v.Pin == "" {
		return validation.NewErrRecordIsMissingRequiredField("pin")
	}
	return nil
}

// JoinSpace joins space
func JoinSpace(ctx facade.ContextWithUser, request JoinSpaceRequest) (space *dbo4spaceus.SpaceDbo, err error) {
	if err = request.Validate(); err != nil {
		err = fmt.Errorf("invalid request: %w", err)
		return
	}

	// We intentionally do not use space worker to query both space & user records in parallel
	err = contactusAccess.RunSpaceContactsTx(ctx, request.SpaceRequest,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error {

			uid := ctx.User().GetUserID()
			userKey := dbo4userus.NewUserKey(uid)
			userDto := new(dbo4userus.UserDbo)
			userRecord := record.NewRecordWithData(userKey, userDto)

			inviteKey := NewInviteKey(request.InviteID)
			inviteDto := new(dbo4invitus.InviteDbo)
			inviteRecord := record.NewRecordWithData(inviteKey, inviteDto)

			if err = session.GetRecords(ctx, tx, userRecord, inviteRecord); err != nil {
				return fmt.Errorf("failed to get some records from DB by ContactID: %w", err)
			}

			if inviteDto.From.UserID == uid {
				err = fmt.Errorf("%w: you can not join using your own invite", facade.ErrForbidden)
				return err
			}

			switch inviteDto.Status {
			case "active": // OK
			case "claimed":
				return fmt.Errorf("%w: the invite already has been claimed", facade.ErrBadRequest)
			case "expired":
				return fmt.Errorf("%w: the invite has expired", facade.ErrBadRequest)
			default:
				return fmt.Errorf("the invite has unknown status: [%s]", inviteDto.Status)
			}

			if inviteDto.Pin == "" {
				return validation.NewErrBadRecordFieldValue("inviteDto.pin", "is empty")
			}

			if inviteDto.Pin != request.Pin {
				return fmt.Errorf("%w: invalid PIN code", facade.ErrForbidden)
			}

			//if space.LastScrum().InviteID != "" {
			//	if err = joinAddUserToLastScrum(ctx, tx, spaceKey, *space, uid); err != nil {
			//		return err
			//	}
			//}

			member := session.NewMemberContact(inviteDto.To.ContactID)
			if err = tx.Get(ctx, member.Record()); err != nil {
				return fmt.Errorf("failed to get member record: %w", err)
			}

			member.ContactBase().UserID = uid
			memberUpdates := []update.Update{update.ByFieldName("userID", uid)}
			if err = tx.Update(ctx, member.Key(), memberUpdates); err != nil {
				return fmt.Errorf("failed to update member record")
			}

			if err = onJoinUpdateMemberBriefInSpaceOrAddIfMissing(
				ctx, tx, session, inviteDto.From.ContactID, member, uid, userDto,
			); err != nil {
				return err
			}
			if err = onJoinAddSpaceToUser(
				ctx, tx, userDto, userRecord, request.SpaceID, space, member,
			); err != nil {
				return fmt.Errorf("failed to update user record: %w", err)
			}
			if err = onJoinUpdateInvite(ctx, tx, uid, inviteKey, inviteDto); err != nil {
				return fmt.Errorf("failed to update invite record: %w", err)
			}
			return nil
		})
	return
}

//func joinAddUserToLastScrum(ctx context.Context, tx dal.ReadwriteTransaction, spaceKey *record.Key, space dbo4spaceus.SpaceDbo, uID string) (err error) {
//	scrumKey := record.NewKeyWithID("scrums", space.Last.Scrum.ContactID, record.WithParentKey(spaceKey))
//	scrum := new(dbscrum.Scrum)
//	scrumRecord := record.NewRecordWithData(scrumKey, scrum)
//	if err = tx.Get(ctx, scrumRecord); err != nil {
//		return err
//	}
//	for _, userID := range scrum.UserIDs {
//		if userID == uID {
//			return nil
//		}
//	}
//	scrum.UserIDs = append(scrum.UserIDs, uID)
//	if err = tx.Update(ctx, scrumKey, []update.Update{{
//		Field: "userIDs",
//		Value: scrum.UserIDs,
//	}}); err != nil {
//		return err
//	}
//	return nil
//}

func onJoinUpdateInvite(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	uid string,
	inviteKey *record.Key,
	inviteDto *dbo4invitus.InviteDbo,
) (err error) {
	inviteDto.To.UserID = uid
	if err = inviteDto.Validate(); err != nil {
		return fmt.Errorf("invite record is not valid: %w", err)
	}
	inviteUpdates := []update.Update{
		update.ByFieldName("status", "claimed"),
		update.ByFieldName("claimed", time.Now()),
		update.ByFieldName("toUserID", uid),
	}
	if err = tx.Update(ctx, inviteKey, inviteUpdates); err != nil {
		return fmt.Errorf("failed to update invite record: %w", err)
	}
	return err
}
func onJoinAddSpaceToUser(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	userDto *dbo4userus.UserDbo,
	userRecord record.Record,
	spaceID coretypes.SpaceID,
	space *dbo4spaceus.SpaceDbo,
	member MemberContact,
) (err error) {
	var updates []update.Update
	if userDto == nil {
		panic("required parameter 'userDto' is nil")
	}
	if strings.TrimSpace(string(spaceID)) == "" {
		panic("required parameter 'spaceID' is empty")
	}
	if space == nil {
		panic("required parameter 'space' is nil")
	}
	spaceInfo := userDto.GetUserSpaceInfoByID(spaceID)
	if spaceInfo == nil {
		spaceInfo = &dbo4userus.UserSpaceBrief{
			SpaceBrief: space.SpaceBrief,
			Roles:      member.ContactBase().Roles,
			//MemberType:   "", // TODO: populate?
		}
		userDto.Spaces[string(spaceID)] = spaceInfo
		userDto.SpaceIDs = append(userDto.SpaceIDs, string(spaceID))
	} else {
		for _, role := range member.ContactBase().Roles {
			hasRole := spaceInfo.HasRole(role)
			if spaceInfo.Title == space.Title && hasRole {
				return // no changes
			}
			spaceInfo.Title = space.Title
			if !hasRole {
				spaceInfo.Roles = append(spaceInfo.Roles, role)
			}
		}
	}
	updates = []update.Update{
		update.ByFieldName(dbo4spaceus.SpacesFiled, userDto.Spaces),
		update.ByFieldName("spaceIDs", userDto.SpaceIDs),
	}
	if len(updates) > 0 {
		if err = userDto.Validate(); err != nil {
			return fmt.Errorf("userDto record is not valid: %w", err)
		}
		if userRecord.Exists() {
			if err = tx.Update(ctx, userRecord.Key(), updates); err != nil {
				return fmt.Errorf("failed to update userDto record: %w", err)
			}
		} else {
			if err = tx.Insert(ctx, userRecord); err != nil {
				return fmt.Errorf("failed to create userDto record: %w", err)
			}
		}
	}
	return
}

func onJoinUpdateMemberBriefInSpaceOrAddIfMissing(
	_ context.Context,
	_ dal.ReadwriteTransaction,
	session SpaceContactsSession,
	inviterMemberID string,
	member MemberContact,
	uid string,
	user *dbo4userus.UserDbo,
) (err error) {
	//var updates []update.Update
	if strings.TrimSpace(uid) == "" {
		panic("missing required parameter 'uid'")
	}
	if strings.TrimSpace(member.ContactBase().UserID) == "" {
		return validation.NewErrBadRecordFieldValue("userID", "joining member should have populated field 'userID'")
	}
	if member.ContactBase().UserID != uid {
		return validation.NewErrBadRecordFieldValue("userID", fmt.Sprintf("joining member should have same user ContactID as current user, got: {uid=%s, member.Data.UserID=%s}", uid, member.ContactBase().UserID))
	}
	//updates = make([]update.Update, 0, 2)
	for _, userID := range session.SpaceModuleUserIDs() {
		if userID == uid {
			goto UserIdAddedToUserIDsField
		}
	}

	_ = session.Space().Data.AddUserID(uid)
	//if u, ok := params.SpaceID.Data.AddUserID(uid); ok {
	//	updates = append(updates, u)
	//}

UserIdAddedToUserIDsField:

	var memberBrief *briefs4contactus.ContactBrief

	var isValidInviter bool

	for mID, m := range session.Contacts() {
		if mID == member.ID() {
			memberBrief = m
			goto MemberAdded
		} else if m.UserID == uid {
			return fmt.Errorf("current user already joined this space with different contactID=%s", mID)
		}
		if mID == inviterMemberID {
			isValidInviter = true
		}
	}
	if !isValidInviter {
		return fmt.Errorf("supplied inviterMemberID does not belong to the space: %s", inviterMemberID)
	}
	memberBrief = &briefs4contactus.ContactBrief{
		Type:   briefs4contactus.ContactTypePerson,
		Title:  user.Names.GetFullName(),
		Avatar: user.Avatar,
		RolesField: with.RolesField{
			Roles: member.ContactBase().Roles,
		},
		//Emails: user.Emails,
		//Invites: []briefs4memberus.MemberInvite{
		//	{
		//		Channel:         "none",
		//		CreatedBy:       uid,
		//		CreateTime:      time.Now(),
		//		InviterMemberID: inviterMemberID,
		//	},
		//},
	}
	session.AddContact(member.ID(), memberBrief)
MemberAdded:
	switch memberBrief.UserID {
	case "":
		panic("not implemented")
		//memberBrief.UserID = uid
		//updates = append(updates, update.Update{
		//	Field: "members",
		//	Value: params.SpaceID.Members,
		//})
	case uid: // Do nothing
	default:
		err = validation.NewErrBadRecordFieldValue("userID", "member already has different userID="+memberBrief.UserID)
	}
	return
}
