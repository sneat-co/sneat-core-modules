package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// fakeContactSession is a minimal ContactSession test double. Only the
// methods exercised by the "personal space does not support invites" early
// return in createOrReuseInviteToContact are meaningfully implemented; the
// rest panic because the tests here never reach them.
type fakeContactSession struct {
	space dbo4spaceus.SpaceEntry
}

func (f *fakeContactSession) Space() dbo4spaceus.SpaceEntry { return f.space }
func (f *fakeContactSession) GetRecords(_ context.Context, _ dal.ReadSession, _ ...record.Record) error {
	return nil
}
func (f *fakeContactSession) Contacts() map[string]*briefs4contactus.ContactBrief {
	panic("not implemented")
}
func (f *fakeContactSession) GetContactBriefByUserID(string) (string, *briefs4contactus.ContactBrief) {
	panic("not implemented")
}
func (f *fakeContactSession) AddContact(string, *briefs4contactus.ContactBrief) {
	panic("not implemented")
}
func (f *fakeContactSession) AddSpaceModuleUserID(string) []update.Update { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleUserIDs() []string                { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleRecordExists() bool               { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleKey() *record.Key                 { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleRecordError() error               { panic("not implemented") }
func (f *fakeContactSession) AppendSpaceModuleUpdates(...update.Update)   { panic("not implemented") }
func (f *fakeContactSession) AppendSpaceUpdates(...update.Update)         { panic("not implemented") }
func (f *fakeContactSession) NewMemberContact(string) MemberContact       { panic("not implemented") }
func (f *fakeContactSession) LoadMemberContact(context.Context, dal.ReadSession, string) (MemberContact, error) {
	panic("not implemented")
}
func (f *fakeContactSession) Contact() MemberContact { panic("not implemented") }
func (f *fakeContactSession) GetContactInviteBriefByChannelAndInviterUserID(dbo4invitus.InviteChannel, string) string {
	panic("not implemented")
}
func (f *fakeContactSession) AppendContactDeleteInviteBrief(string) { panic("not implemented") }
func (f *fakeContactSession) AppendContactAddInviteBrief(string, string, dbo4invitus.InviteChannel, time.Time) {
	panic("not implemented")
}

// fakeContactusAccessWithSpaceType runs RunContactTx against a session whose
// space carries the given (possibly legacy) stored type; the other
// ContactusAccess methods are unused by these tests.
type fakeContactusAccessWithSpaceType struct {
	spaceType coretypes.SpaceType
}

func (f *fakeContactusAccessWithSpaceType) RunSpaceContactsTx(
	facade.ContextWithUser, dto4spaceus.SpaceRequest,
	func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented")
}

func (f *fakeContactusAccessWithSpaceType) RunReadonlySpaceContactsTx(
	context.Context, facade.UserContext, dto4spaceus.SpaceRequest,
	func(context.Context, dal.ReadTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented")
}

func (f *fakeContactusAccessWithSpaceType) RunContactTx(
	ctx facade.ContextWithUser,
	request ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	space := dbo4spaceus.NewSpaceEntryWithDbo(request.SpaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   f.spaceType,
			Status: dbmodels.StatusActive,
		},
	})
	return worker(ctx, nil, &fakeContactSession{space: space})
}

func (f *fakeContactusAccessWithSpaceType) GetSpaceMemberContactBrief(
	context.Context, dal.ReadSession, coretypes.SpaceID, string,
) (*briefs4contactus.ContactBrief, error) {
	panic("not implemented")
}

// A space record stored before the "private" -> "personal" rename (see
// coretypes.CanonicalSpaceType) must be refused invites exactly like a
// modern "personal" space: fixing only the crash in SpaceBrief.Validate would
// leave this raw comparison silently allowing invites into a legacy user's
// personal space.
func TestCreateOrReuseInviteToContact_RefusesLegacyPrivateSpace(t *testing.T) {
	tests := []struct {
		name      string
		spaceType coretypes.SpaceType
	}{
		{name: "legacy_private", spaceType: coretypes.SpaceType("private")},
		{name: "current_personal", spaceType: coretypes.SpaceTypePersonal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := NewService(
				sneatcoretesting.NewMemoryDB(),
				WithContactusAccess(&fakeContactusAccessWithSpaceType{spaceType: tt.spaceType}),
			)

			ctx := facade.NewContextWithUserID(context.Background(), "inviter-1")
			request := InviteContactRequest{
				ContactRequest: ContactRequest{
					SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
					ContactID:    "invitee_1",
				},
				To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
					Channel:   "link",
					ContactID: "invitee_1",
				}},
			}

			_, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
				return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "personal space does not support invites")
		})
	}
}
