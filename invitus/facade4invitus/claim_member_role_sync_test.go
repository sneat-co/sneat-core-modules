package facade4invitus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

// A member who claims an invite with a higher role must get it in their user
// record too: archiving and deleting a Space read the caller's roles there.
func TestClaimByAMemberCopiesTheAddedRoleToTheUserRecord(t *testing.T) {
	const memberUID, memberContact = "member-uid", "membercontact"
	const member, admin = const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleAdmin
	failure := errors.New("simulated failure")
	for _, tt := range []struct {
		name          string
		contactRoles  []string
		ownInvite     bool // the member claims an invite they made
		granted       string
		userRoles     []string
		invalidUser   bool
		updateErr     error
		wantUserRoles []string // nil: the user record's roles are not written
		wantErr       string
	}{
		{name: "added_role", contactRoles: []string{member}, userRoles: []string{member}, wantUserRoles: []string{member, admin}},
		{name: "role_held_already", contactRoles: []string{member, admin}, userRoles: []string{member}},
		{name: "own_invite_adding_a_role", contactRoles: []string{member, admin}, userRoles: []string{member, admin}, ownInvite: true,
			granted: const4contactus.SpaceMemberRoleOwner, wantErr: ErrCannotElevateOwnContact.Error()},
		{name: "own_invite_with_a_role_held", contactRoles: []string{member, admin}, userRoles: []string{member, admin}, ownInvite: true},
		{name: "invalid_user_record", contactRoles: []string{member}, userRoles: []string{member}, invalidUser: true, wantErr: "not valid"},
		{name: "failed_update", contactRoles: []string{member}, userRoles: []string{member}, updateErr: failure,
			wantUserRoles: []string{member, admin}, wantErr: failure.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			session := newTakeoverSession(true)
			session.seedContact(memberContact, &briefs4contactus.ContactBrief{
				Title:      "Member",
				Names:      &person.NameFields{FirstName: "Member"},
				WithUserID: dbmodels.WithUserID{UserID: memberUID},
				RolesField: with.RolesField{Roles: tt.contactRoles},
			})
			invite := takeoverInvite()
			invite.ToSpaceContactID = briefs4contactus.GetFullContactID(takeoverSpaceID, memberContact)
			invite.MemberRole = admin
			invite.FromUserID, invite.From.UserID, invite.From.ContactID = takeoverOwnerUID, takeoverOwnerUID, takeoverOwnerContact
			invite.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: memberContact, Channel: "link", Title: "Member"}}
			if tt.granted != "" {
				invite.MemberRole = tt.granted
			}
			if tt.ownInvite {
				invite.FromUserID, invite.From.UserID, invite.From.ContactID = memberUID, memberUID, memberContact
			}
			session.storedInvite = invite

			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec dalrecord.Record) error {
				u, ok := rec.Data().(*dbo4userus.UserDbo)
				if !ok {
					rec.SetError(dalrecord.ErrRecordNotFound)
					return dalrecord.ErrRecordNotFound
				}
				u.Type = briefs4contactus.ContactTypePerson
				u.Gender = dbmodels.GenderUnknown
				u.AgeGroup = dbmodels.AgeGroupAdult
				u.Names = &person.NameFields{FirstName: "Member"}
				u.Status = dbmodels.StatusActive
				u.CountryID = with.UnknownCountryID
				u.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
				u.SetSpaceBrief(takeoverSpaceID, &dbo4userus.UserSpaceBrief{
					SpaceBrief: session.Space().Data.SpaceBrief, UserContactID: memberContact, Roles: tt.userRoles,
				})
				if tt.invalidUser {
					u.SpaceIDs = nil
				}
				rec.SetError(nil)
				return nil
			}).AnyTimes()
			tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			var written any
			tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, key *dalrecord.Key, updates []update.Update, _ ...dal.Precondition) error {
					if key.Collection() != dbo4userus.Kind {
						return nil
					}
					require.Len(t, updates, 1)
					require.Equal(t, update.FieldPath{"spaces", string(takeoverSpaceID), "roles"}, updates[0].FieldPath())
					written = updates[0].Value()
					return tt.updateErr
				}).AnyTimes()

			previous := contactusAccess
			t.Cleanup(func() { RegisterContactusAccess(previous) })
			RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

			_, err := ClaimPersonalInvite(facade.NewContextWithUserID(context.Background(), memberUID), ClaimPersonalInviteRequest{
				SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
				ClaimInviteRequest: ClaimInviteRequest{
					Operation:     InviteClaimOperationAccept,
					RemoteClient:  dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
					InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
				},
			})
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
			if tt.wantUserRoles == nil {
				require.Nil(t, written)
			} else {
				require.Equal(t, tt.wantUserRoles, written)
			}
		})
	}
}
