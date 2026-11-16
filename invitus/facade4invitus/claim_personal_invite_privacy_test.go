package facade4invitus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

// Issue #394: a claim whose user record fails validation reports fields, never the phone number.
func TestClaimInvalidUserRecordErrorHasNoUserValues(t *testing.T) {
	const (
		userID  = "claiming-user"
		spaceID = coretypes.SpaceID("space1")
		phone   = "+10000000008"
	)
	invalidPhones := func() map[string]*with.CommunicationChannelProps {
		return map[string]*with.CommunicationChannelProps{phone: {Type: "personal"}} // no created fields
	}
	for _, tc := range []struct {
		name, what string
		user       func() dbo4userus.UserEntry
		member     func() *fakeMemberContact
	}{
		{
			name: "existing_user_update", what: "user record prepared for update is not valid",
			user: func() dbo4userus.UserEntry {
				data := &dbo4userus.UserDbo{
					ContactBase: briefs4contactus.ContactBase{
						ContactBrief: briefs4contactus.ContactBrief{
							Type: briefs4contactus.ContactTypePerson, Gender: "unknown", AgeGroup: "adult",
							Names: &person.NameFields{FirstName: "Invitee"},
						},
						Status: "active",
					},
					Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
				}
				data.CountryID = with.UnknownCountryID
				data.Phones = invalidPhones()
				user := dbo4userus.NewUserEntryWithDbo(userID, data)
				user.Record.SetError(nil)
				return user
			},
			member: func() *fakeMemberContact { return newFakeMemberContact("invitee-contact") },
		},
		{
			name: "new_user_insert", what: "user record prepared for insert is not valid",
			user: func() dbo4userus.UserEntry {
				user := dbo4userus.NewUserEntry(userID)
				// Set here so the record fails only on the phones the member brings.
				user.Data.Status, user.Data.AgeGroup = "active", "adult"
				user.Record.SetError(dalrecord.ErrRecordNotFound)
				return user
			},
			member: func() *fakeMemberContact {
				m := newFakeMemberContact("invitee-contact")
				m.contactBase.Names = &person.NameFields{FirstName: "Invitee"}
				m.phones = invalidPhones()
				return m
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{
				Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindHousemates, Title: "A group", Status: "active",
			}})
			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)) // no write is expected
			err := createOrUpdateUserRecord(context.Background(), tx, time.Now(), tc.user(),
				ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}},
				tc.member(), &fakeSpaceContactsSession{space: space},
				&briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{
					Names:      &person.NameFields{FirstName: "Invitee", LastName: "Member"},
					RolesField: with.RolesField{Roles: []string{"member"}},
				}},
				NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{Roles: []string{"contributor"}}),
				const4contactus.SpaceMemberRoleMember)
			if err == nil {
				t.Fatal("expected the user validation error")
			}
			text := err.Error()
			if strings.Contains(text, phone) || !strings.Contains(text, tc.what) || !strings.Contains(text, "userID="+userID) ||
				!strings.Contains(text, "fields=[phones") {
				t.Errorf("error = %s, want the user ID and the phones field without the number", text)
			}
		})
	}
}
