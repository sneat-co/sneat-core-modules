package facade4invitus

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

// fakeMemberContact is a contactus-free test double for MemberContact.
type fakeMemberContact struct {
	id          string
	key         *dalrecord.Key
	record      dalrecord.Record
	contactBase *briefs4contactus.ContactBase
	emails      map[string]*with.CommunicationChannelProps
	phones      map[string]*with.CommunicationChannelProps
}

func newFakeMemberContact(id string) *fakeMemberContact {
	return &fakeMemberContact{
		id:          id,
		key:         dalrecord.NewKeyWithID("contacts", id),
		contactBase: &briefs4contactus.ContactBase{Status: dbmodels.StatusActive},
	}
}

func (m *fakeMemberContact) ID() string                                 { return m.id }
func (m *fakeMemberContact) Key() *dalrecord.Key                        { return m.key }
func (m *fakeMemberContact) Record() dalrecord.Record                   { return m.record }
func (m *fakeMemberContact) ContactBase() *briefs4contactus.ContactBase { return m.contactBase }
func (m *fakeMemberContact) Emails() map[string]*with.CommunicationChannelProps {
	return m.emails
}
func (m *fakeMemberContact) Phones() map[string]*with.CommunicationChannelProps {
	return m.phones
}

// fakeSpaceContactsSession is a contactus-free test double for SpaceContactsSession.
type fakeSpaceContactsSession struct {
	space              dbo4spaceus.SpaceEntry
	contacts           map[string]*briefs4contactus.ContactBrief
	moduleUserIDs      []string
	spaceModuleUpdates []update.Update
	spaceUpdates       []update.Update
}

func (s *fakeSpaceContactsSession) Space() dbo4spaceus.SpaceEntry { return s.space }

func (s *fakeSpaceContactsSession) Contacts() map[string]*briefs4contactus.ContactBrief {
	return s.contacts
}

func (s *fakeSpaceContactsSession) GetContactBriefByUserID(userID string) (id string, brief *briefs4contactus.ContactBrief) {
	for cid, c := range s.contacts {
		if c.UserID == userID {
			return cid, c
		}
	}
	return "", nil
}

// seedContact puts a brief into the session's contacts map WITHOUT queueing any
// update, the way loading the space module record does in production.
//
// Tests must use this for FIXTURE setup. AddContact is a production entry point
// that now models the real adapter (see below), so using it to build a fixture
// queues updates the real flow would never have queued.
func (s *fakeSpaceContactsSession) seedContact(contactID string, brief *briefs4contactus.ContactBrief) {
	if s.contacts == nil {
		s.contacts = make(map[string]*briefs4contactus.ContactBrief)
	}
	s.contacts[contactID] = brief
}

// AddContact models contactus's real adapter
// (contactus/backend/contactusext/invitus_contributor.go, backend/v0.3.1
// onwards): the underlying DBO helper returns a write of the WHOLE
// contacts.<id> value, and the adapter queues it ONLY for a contact the briefs
// map did not have yet.
//
// The "only when new" half is load-bearing and is why this double reproduces
// it: for a contact that already exists the caller queues contacts.<id>.userID
// and contacts.<id>.roles leaves, and queueing the parent contacts.<id> in the
// same update set is refused by Firestore (checkNoDupOrPrefix) -- see
// requireNoFieldPathPrefixOrDuplicate. A fake that never queued the parent
// could not detect that class of regression at all.
func (s *fakeSpaceContactsSession) AddContact(contactID string, brief *briefs4contactus.ContactBrief) {
	_, isExistingContact := s.contacts[contactID]
	s.seedContact(contactID, brief)
	if !isExistingContact {
		s.AppendSpaceModuleUpdates(update.ByFieldPath([]string{"contacts", contactID}, brief))
	}
}

// AddSpaceModuleUserID models the REAL implementation, which is IDEMPOTENT.
//
// The adapter forwards to dbmodels.WithUserIDs.AddUserID (sneat-go-core@v0.67.4
// models/dbmodels/with_user_ids.go:39-45):
//
//	func (v *WithUserIDs) AddUserID(uid string) (updates []update.Update) {
//	    if v.HasUserID(uid) {
//	        return nil
//	    }
//	    v.UserIDs = append(v.UserIDs, uid)
//	    return []update.Update{update.ByFieldName("userIDs", v.UserIDs)}
//	}
//
// This double used to return an update on EVERY call, which made the
// call-twice-append-once defect in updateContactusSpaceRecord invisible to the
// whole suite: the second call returned an update here where production
// returned nil.
func (s *fakeSpaceContactsSession) AddSpaceModuleUserID(userID string) []update.Update {
	if slices.Contains(s.moduleUserIDs, userID) {
		return nil
	}
	s.moduleUserIDs = append(s.moduleUserIDs, userID)
	return []update.Update{update.ByFieldName("userIDs", s.moduleUserIDs)}
}

func (s *fakeSpaceContactsSession) SpaceModuleUserIDs() []string { return s.moduleUserIDs }

// resetQueuedUpdatesForRetry models what dalgo does between transaction
// attempts: dal4spaceus rebuilds ModuleSpaceWorkerParams inside the transaction
// callback, so the QUEUED UPDATES start empty again -- but the DBO those params
// wrap is the caller's `data` argument, evaluated once outside the transaction
// and rewrapped unchanged, so the CONTACTS and USER IDS survive
// (spaceus/dal4spaceus/module_space_worker.go:144-147 and :59-71).
//
// Getting that split right is the whole point: a double call that also reset
// the DBO would hide the retry defect, and one that also kept the updates would
// invent a duplicate-field-path failure production cannot reach.
func (s *fakeSpaceContactsSession) resetQueuedUpdatesForRetry() {
	s.spaceModuleUpdates = nil
	s.spaceUpdates = nil
}

func (s *fakeSpaceContactsSession) SpaceModuleRecordExists() bool { return false }

func (s *fakeSpaceContactsSession) SpaceModuleKey() *dalrecord.Key { return nil }

func (s *fakeSpaceContactsSession) SpaceModuleRecordError() error { return nil }

func (s *fakeSpaceContactsSession) AppendSpaceModuleUpdates(updates ...update.Update) {
	s.spaceModuleUpdates = append(s.spaceModuleUpdates, updates...)
}

func (s *fakeSpaceContactsSession) AppendSpaceUpdates(updates ...update.Update) {
	s.spaceUpdates = append(s.spaceUpdates, updates...)
}

func (s *fakeSpaceContactsSession) GetRecords(_ context.Context, _ dal.ReadSession, _ ...dalrecord.Record) error {
	return nil
}

func (s *fakeSpaceContactsSession) NewMemberContact(contactID string) MemberContact {
	return newFakeMemberContact(contactID)
}

func (s *fakeSpaceContactsSession) LoadMemberContact(_ context.Context, _ dal.ReadSession, contactID string) (MemberContact, error) {
	return newFakeMemberContact(contactID), nil
}

// fakeContactusAccess is a contactus-free test double for ContactusAccess.
// It validates the space request (mirroring the real worker) so invitus flows
// surface request errors without importing the contactus module.
type fakeContactusAccess struct{}

func (fakeContactusAccess) RunSpaceContactsTx(
	_ facade.ContextWithUser,
	request dto4spaceus.SpaceRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error,
) error {
	_ = worker
	return request.Validate()
}

func (fakeContactusAccess) RunReadonlySpaceContactsTx(
	_ context.Context,
	_ facade.UserContext,
	request dto4spaceus.SpaceRequest,
	worker func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error,
) error {
	_ = worker
	return request.Validate()
}

func (fakeContactusAccess) RunContactTx(
	_ facade.ContextWithUser,
	request ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	_ = worker
	return request.Validate()
}

func (fakeContactusAccess) GetSpaceMemberContactBrief(
	_ context.Context,
	_ dal.ReadSession,
	_ coretypes.SpaceID,
	_ string,
) (*briefs4contactus.ContactBrief, error) {
	return &briefs4contactus.ContactBrief{}, nil
}

func init() {
	RegisterContactusAccess(fakeContactusAccess{})
}

func TestAcceptPersonalInvite(t *testing.T) {
	type args struct {
		ctx     facade.ContextWithUser
		request ClaimPersonalInviteRequest
	}
	ctx := facade.NewContextWithUserID(context.Background(), "123")
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name:    "nil_params",
			args:    args{ctx: ctx},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ClaimPersonalInvite(tt.args.ctx, tt.args.request); (err != nil) != tt.wantErr {
				t.Errorf("ClaimPersonalInvite() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestAcceptPersonalInviteRequest_Validate(t *testing.T) {
	type fields struct {
		InviteRequest InviteRequest
		Member        dbmodels.DtoWithID[*briefs4contactus.ContactBase]
	}
	tests := []struct {
		name    string
		fields  fields
		wantErr bool
	}{
		{
			name:    "should_return_error_for_empty",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := &ClaimPersonalInviteRequest{
				ClaimInviteRequest: ClaimInviteRequest{
					InviteRequest: tt.fields.InviteRequest,
				},
			}
			if err := v.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidatePersonalInviteClaimTarget(t *testing.T) {
	const (
		spaceID   = coretypes.SpaceID("space1")
		contactID = "contact1"
	)
	valid := NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{
		SpaceID:          spaceID,
		ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, contactID),
		InviteBase: dbo4invitus.InviteBase{
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{ContactID: contactID},
			},
		},
	})
	require.NoError(t, validatePersonalInviteClaimTarget(valid, spaceID))
	require.ErrorIs(t, validatePersonalInviteClaimTarget(valid, "space2"), ErrInviteSpaceDoesNotMatch)

	valid.Data.ToSpaceContactID = briefs4contactus.GetFullContactID(spaceID, "another-contact")
	require.ErrorIs(t, validatePersonalInviteClaimTarget(valid, spaceID), ErrInviteSpaceDoesNotMatch)
}

func TestValidatePersonalInviteClaimProof(t *testing.T) {
	const (
		spaceID   = coretypes.SpaceID("space1")
		contactID = "contact1"
		pin       = "123456"
	)
	invite := NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{
		SpaceID:          spaceID,
		ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, contactID),
		Pin:              pin,
		InviteBase: dbo4invitus.InviteBase{
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{ContactID: contactID},
			},
		},
	})

	require.NoError(t, validatePersonalInviteClaimProof(invite, spaceID, pin, "user-1"))
	require.ErrorIs(
		t,
		validatePersonalInviteClaimProof(invite, spaceID, "wrong-pin", "user-1"),
		ErrInvitePinDoesNotMatch,
	)

	invite.Data.Status = dbo4invitus.InviteStatusAccepted
	invite.Data.To.UserID = "user-1"
	require.NoError(t, validatePersonalInviteClaimProof(invite, spaceID, pin, "user-1"))
	require.ErrorIs(
		t,
		validatePersonalInviteClaimProof(invite, spaceID, pin, "user-2"),
		ErrInviteClaimedByAnother,
	)
}

func TestPersonalInviteMirrorsValidatedMemberRoles(t *testing.T) {
	for _, grant := range []string{"member", "admin"} {
		t.Run(grant, func(t *testing.T) {
			ctx := context.Background()
			spaceID := coretypes.SpaceID("workforce1")
			brief := &briefs4contactus.ContactBrief{
				Type:       briefs4contactus.ContactTypePerson,
				Names:      &person.NameFields{FirstName: "Mentor"},
				Gender:     dbmodels.GenderUnknown,
				AgeGroup:   dbmodels.AgeGroupAdult,
				RolesField: with.RolesField{Roles: []string{"member"}},
			}
			session := &fakeSpaceContactsSession{space: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
				SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Title: "TEST Workforce", Status: dbmodels.StatusActive},
			})}
			session.seedContact("mentorcontact", brief)
			member := newFakeMemberContact("mentorcontact")
			member.contactBase.ContactBrief = *brief
			finalMember, err := updateContactusSpaceRecord(ctx, "MentorUID", member.ID(), grant, session, member)
			require.NoError(t, err)
			require.Equal(t, brief.Roles, finalMember.Roles, "member record must receive the newly granted role too")
			memberTx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			memberTx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record, _ ...dal.InsertOption) error {
				require.Contains(t, r.Key().String(), "/authorityEvents/")
				return nil
			})
			memberTx.EXPECT().Update(gomock.Any(), member.Key(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ *dalrecord.Key, updates []update.Update, _ ...dal.Precondition) error {
					require.Contains(t, updates, update.ByFieldName("roles", brief.Roles), "persist the validated roles on the member document")
					return nil
				})
			require.NoError(t, updateMemberRecord(ctx, memberTx, "space1", "MentorUID", member, member.contactBase, finalMember))
			user := dbo4userus.NewUserEntry("MentorUID")
			user.Data.ContactBase = *member.contactBase
			user.Data.Status = dbmodels.StatusActive
			user.Data.CountryID = with.UnknownCountryID
			user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
			user.Record.SetError(nil)
			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			request := ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}}
			invite := NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{Roles: []string{"contributor"}})
			require.NoError(t, createOrUpdateUserRecord(ctx, tx, time.Now(), user, request, member, session, finalMember, invite, grant))
			userBrief := user.Data.GetUserSpaceInfoByID(spaceID)
			require.NotNil(t, userBrief)
			require.Equal(t, brief.Roles, userBrief.Roles, "invite resource roles are not Space membership roles")
			require.True(t, userBrief.HasRole(grant))
			finalMember.Roles[0] = "owner"
			require.NotContains(t, userBrief.Roles, "owner", "returned contact state must not alias Core roles")
			userBrief.Roles = []string{"member"}
			require.NoError(t, createOrUpdateUserRecord(ctx, tx, time.Now(), user, request, member, session, finalMember, invite, grant))
			require.Equal(t, []string{"member"}, userBrief.Roles, "retry must not restore revoked roles")
		})
	}
}

func Test_createOrUpdateUserRecord(t *testing.T) {
	ctx := context.Background()
	type args struct {
		user              dbo4userus.UserEntry
		userRecordError   error
		spaceRecordError  error
		inviteRecordError error
		request           ClaimPersonalInviteRequest
		space             dbo4spaceus.SpaceEntry
		spaceMember       dbmodels.DtoWithID[*briefs4contactus.ContactBase]
		invite            InviteEntry
	}

	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "nil_params",
			args: args{
				user:            dbo4userus.NewUserEntry("test_user_id"),
				userRecordError: dalrecord.ErrRecordNotFound,
				space: dbo4spaceus.NewSpaceEntryWithDbo("testspaceid", &dbo4spaceus.SpaceDbo{
					SpaceBrief: dbo4spaceus.SpaceBrief{
						OptionalCountryID: with.OptionalCountryID{
							CountryID: with.UnknownCountryID,
						},
						Type:  "family",
						Title: "Family",
					},
				}),
				spaceMember: dbmodels.DtoWithID[*briefs4contactus.ContactBase]{
					ID: "test_member_id2",
					Data: &briefs4contactus.ContactBase{
						ContactBrief: briefs4contactus.ContactBrief{
							Type:   briefs4contactus.ContactTypePerson,
							Gender: "unknown",
							Names: &person.NameFields{
								FirstName: "First",
							},
							//Status:   "active",
							AgeGroup: "unknown",
						},
						//WithRequiredCountryID: dbmodels.WithRequiredCountryID{
					},
				},
				invite: NewInviteEntryWithDbo("test_personal_invite_id", &dbo4invitus.InviteDbo{
					Roles: []string{"contributor"},
				}),
				request: ClaimPersonalInviteRequest{
					ClaimInviteRequest: ClaimInviteRequest{
						RemoteClient: dbmodels.RemoteClientInfo{
							HostOrApp:  "unit-test",
							RemoteAddr: "localhost",
						},
						InviteRequest: InviteRequest{
							InviteID: "test_personal_invite_id",
							Pin:      "1234",
						},
					},
					SpaceRequest: dto4spaceus.SpaceRequest{
						SpaceID: "testspaceid",
					},
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			//
			tt.args.user.Record.SetError(tt.args.userRecordError)
			tt.args.space.Record.SetError(tt.args.spaceRecordError)
			tt.args.invite.Record.SetError(tt.args.inviteRecordError)
			//
			tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
			if tt.args.userRecordError == nil && tt.args.spaceRecordError == nil && tt.args.inviteRecordError == nil {
				tx.EXPECT().Insert(gomock.Any(), tt.args.user.Record).Return(nil)
			}
			now := time.Now()
			session := &fakeSpaceContactsSession{space: tt.args.space}
			member := newFakeMemberContact("test_member_id")
			if err := createOrUpdateUserRecord(ctx, tx, now, tt.args.user, tt.args.request, member, session, tt.args.spaceMember.Data, tt.args.invite, const4contactus.SpaceMemberRoleMember); err != nil {
				if !tt.wantErr {
					t.Errorf("createOrUpdateUserRecord() error = %v, wantErr %v", err, tt.wantErr)
				}
				return
			}
			userDto := tt.args.user.Data
			assert.Equal(t, now, userDto.CreatedAt, "CreatedAt")
			assert.Equal(t, member.ContactBase().Gender, userDto.Gender, "Gender")
			assert.Equal(t, 1, len(userDto.Spaces), "len(Spaces)")
			assert.Equal(t, 1, len(userDto.SpaceIDs), "len(SpaceIDs)")
			assert.True(t, slices.Contains(userDto.SpaceIDs, string(tt.args.request.SpaceID)), "SpaceIDs contains tt.args.request.SpaceID")
			spaceBrief := userDto.Spaces[string(tt.args.request.SpaceID)]
			assert.NotNil(t, spaceBrief, "Spaces[tt.args.request.SpaceID]")
		})
	}
}

func TestCreateOrUpdateUserRecordPersistsRequiredContactID(t *testing.T) {
	const (
		userID    = "accepting-user"
		spaceID   = coretypes.SpaceID("space1")
		contactID = "invitee-contact"
	)
	userData := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				AgeGroup: "adult",
				Names:    &person.NameFields{FirstName: "Invitee"},
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	userData.CountryID = with.UnknownCountryID
	user := dbo4userus.NewUserEntryWithDbo(userID, userData)
	user.Record.SetError(nil)

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:      coretypes.SpaceTypeGroup,
			GroupKind: const4spaceus.GroupKindHousemates,
			Title:     "A group",
			Status:    "active",
		},
	})
	session := &fakeSpaceContactsSession{space: space}
	member := newFakeMemberContact(contactID)
	invite := NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{
		Roles: []string{"contributor"},
	})
	request := ClaimPersonalInviteRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
	}

	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	var persistedFields []string
	tx.EXPECT().Update(gomock.Any(), user.Key, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *dalrecord.Key, updates []update.Update, _ ...dal.Precondition) error {
			for _, u := range updates {
				if u.FieldName() != "" {
					persistedFields = append(persistedFields, u.FieldName())
				} else {
					persistedFields = append(persistedFields, strings.Join(u.FieldPath(), "."))
				}
			}
			return nil
		})

	err := createOrUpdateUserRecord(
		context.Background(),
		tx,
		time.Now(),
		user,
		request,
		member,
		session,
		&briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{RolesField: with.RolesField{Roles: []string{"member"}}}},
		invite,
		const4contactus.SpaceMemberRoleMember,
	)
	require.NoError(t, err)
	brief := user.Data.GetUserSpaceInfoByID(spaceID)
	require.NotNil(t, brief)
	require.Equal(t, contactID, brief.UserContactID)
	require.Equal(t, const4spaceus.GroupKindHousemates, brief.GroupKind)
	require.Contains(t, user.Data.SpaceIDs, string(spaceID))
	require.Contains(t, persistedFields, "spaces."+string(spaceID))
	require.Contains(t, persistedFields, "spaceIDs")
}

func Test_updateInviteRecord(t *testing.T) {
	ctx := context.Background()
	type args struct {
		uid    string
		invite InviteEntry
		status dbo4invitus.InviteStatus
	}
	now := time.Now()
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "should_pass",
			args: args{
				status: dbo4invitus.InviteStatusAccepted,
				uid:    "accepting-user",
				invite: NewInviteEntryWithDbo("test_invite_id1", &dbo4invitus.InviteDbo{
					Status:           "active",
					ToSpaceContactID: "to_member_id2",
					Address:          "to.test.user@example.com",
					Pin:              "1234",
					SpaceID:          "testspaceid1",
					Space: &dbo4invitus.InviteSpace{
						Type:  "family",
						Title: "Family",
					},
					CreatedAt: time.Now(),
					Created: dbmodels.CreatedInfo{
						Client: dbmodels.RemoteClientInfo{
							HostOrApp:  "unit-test",
							RemoteAddr: "127.0.0.1",
						},
					},
					InviteBase: dbo4invitus.InviteBase{
						Type:    "personal",
						Channel: "email",
						From: dbo4invitus.InviteFrom{
							InviteContact: dbo4invitus.InviteContact{
								UserID:    "from_user_id1",
								ContactID: "from_contact_id1",
								Title:     "From ContactID 1",
							},
						},
						To: &dbo4invitus.InviteTo{
							InviteContact: dbo4invitus.InviteContact{
								Title:     "To ContactID 2",
								ContactID: "to_contact_id2",
								Channel:   "email",
								Address:   "to.test.user@example.com",
							},
						},
					},
					Roles: []string{"contributor"}}),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
			var persistedFields []string
			tx.EXPECT().Update(ctx, tt.args.invite.Key, gomock.Any()).DoAndReturn(
				func(_ context.Context, _ *dalrecord.Key, updates []update.Update, _ ...dal.Precondition) error {
					for _, u := range updates {
						if u.FieldName() != "" {
							persistedFields = append(persistedFields, u.FieldName())
						} else {
							persistedFields = append(persistedFields, strings.Join(u.FieldPath(), "."))
						}
					}
					return nil
				})
			assert.Equal(t, "", tt.args.invite.Data.To.UserID)
			if err := updateInviteStatus(ctx, tx, tt.args.uid, now, tt.args.invite, tt.args.status); (err != nil) != tt.wantErr {
				t.Errorf("updateInviteStatus() error = %v, wantErr %v", err, tt.wantErr)
			}
			assert.Equal(t, tt.args.status, tt.args.invite.Data.Status)
			assert.Equal(t, tt.args.uid, tt.args.invite.Data.To.UserID)
			assert.Equal(t, tt.args.invite.Data.From.UserID, tt.args.invite.Data.FromUserID)
			assert.Equal(t, now, tt.args.invite.Data.Claimed)
			assert.ElementsMatch(t, []string{"claimed", "status", "to.userID", "fromUserID"}, persistedFields)
		})
	}
}

func Test_updateSpaceRecord(t *testing.T) {
	type args struct {
		uid           string
		memberID      string
		space         dbo4spaceus.SpaceEntry
		requestMember dbmodels.DtoWithID[*briefs4contactus.ContactBase]
	}
	testMember := dbmodels.DtoWithID[*briefs4contactus.ContactBase]{
		ID:   "test_member_id1",
		Data: &briefs4contactus.ContactBase{},
	}
	tests := []struct {
		name            string
		spaceRecordErr  error
		args            args
		wantSpaceMember dbmodels.DtoWithID[*briefs4contactus.ContactBase]
		wantErr         bool
	}{
		{
			name:           "should_pass",
			spaceRecordErr: nil,
			args: args{
				uid:      "test_user_id",
				memberID: "test_member_id1",
				space: dbo4spaceus.NewSpaceEntryWithDbo("testspaceid", &dbo4spaceus.SpaceDbo{
					SpaceBrief: dbo4spaceus.SpaceBrief{
						Type:  "family",
						Title: "Family",
					},
				}),
				requestMember: dbmodels.DtoWithID[*briefs4contactus.ContactBase]{
					ID: testMember.ID,
					Data: &briefs4contactus.ContactBase{
						ContactBrief: briefs4contactus.ContactBrief{
							Names: &person.NameFields{
								FirstName: "First name",
							},
						},
					},
				},
			},
			wantErr:         false,
			wantSpaceMember: testMember,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := &fakeSpaceContactsSession{space: tt.args.space}
			session.seedContact(tt.args.memberID, &tt.args.requestMember.Data.ContactBrief)
			member := newFakeMemberContact("member1")
			gotSpaceMember, err := updateContactusSpaceRecord(context.Background(), tt.args.uid, tt.args.memberID, const4contactus.SpaceMemberRoleMember, session, member)
			if (err != nil) != tt.wantErr {
				t.Errorf("updateSpaceRecord() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			assert.NotNil(t, gotSpaceMember, "gotSpaceMember is nil")
			assert.Equal(t, []string{tt.args.uid}, session.space.Data.UserIDs)
			assert.Len(t, session.spaceUpdates, 1)
			assert.Equal(t, "userIDs", session.spaceUpdates[0].FieldName())
			// Regression: an invite that specifies no role (today's shape) must
			// keep granting exactly the standard "member" role it always granted.
			// The role is applied to the session's live contacts-map entry (what
			// actually gets persisted), not the *ContactBase snapshot returned to
			// the caller for name/gender merging.
			persistedContact := session.Contacts()[tt.args.memberID]
			require.NotNil(t, persistedContact)
			assert.True(t, persistedContact.HasRole(const4contactus.SpaceMemberRoleMember), "default-role claim should grant member")

			_, err = updateContactusSpaceRecord(context.Background(), tt.args.uid, tt.args.memberID, const4contactus.SpaceMemberRoleMember, session, member)
			assert.NoError(t, err)
			assert.Equal(t, []string{tt.args.uid}, session.space.Data.UserIDs)
			assert.Len(t, session.spaceUpdates, 1, "replay must not queue another root-space update")
		})
	}
}

// TestUpdateContactusSpaceRecordGrantsCustomerNotMember proves the founder's
// 2026-08-19 invariant: a player invite that specifies MemberRole="customer"
// grants the invitee's space contact the "customer" role and NOT "member".
// This is the specific protection a sibling lane depends on when it makes
// Competios' event-owner filter require "member" -- a customer must never be
// returned by a roles query requiring "member".
func TestUpdateContactusSpaceRecordGrantsCustomerNotMember(t *testing.T) {
	const (
		uid      = "test_user_id"
		memberID = "test_member_id1"
		customer = "customer" // mirrors const4contactus.SpaceMemberRoleCustomer once ext-contactus releases it
	)
	space := dbo4spaceus.NewSpaceEntryWithDbo("testspaceid", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: "family", Title: "Family"},
	})
	session := &fakeSpaceContactsSession{space: space}
	session.seedContact(memberID, &briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Player"}})
	member := newFakeMemberContact("member1")

	gotSpaceMember, err := updateContactusSpaceRecord(context.Background(), uid, memberID, customer, session, member)
	require.NoError(t, err)
	require.NotNil(t, gotSpaceMember)

	// The role lands on the session's live contacts-map entry -- the record
	// that actually gets persisted (see AppendSpaceModuleUpdates below) -- not
	// on the *ContactBase snapshot returned for name/gender merging.
	persistedContact := session.Contacts()[memberID]
	require.NotNil(t, persistedContact)
	assert.True(t, persistedContact.HasRole(customer), "customer invite should grant customer")
	assert.False(t, persistedContact.HasRole(const4contactus.SpaceMemberRoleMember), "customer invite must NOT grant member")
	assert.False(t, persistedContact.IsSpaceMember(), "a customer must not be reported as a space member")

	// And the changes are actually queued for persistence — including the
	// brief's userID, which clients watch to show joined/pending state.
	//
	// Exactly TWO updates, and the absent third is the point: a customer gets
	// contacts.<id>.userID and contacts.<id>.roles but NO userIDs write, because
	// the module document's own userIDs is a second read gate over the whole
	// contact roster (see TestUpdateContactusSpaceRecordDoesNotAddCustomerToModuleUserIDs).
	// A member-role claim does queue it — Test_updateSpaceRecord and
	// TestUpdateContactusSpaceRecordPersistsClaimantIntoModuleUserIDs cover that.
	require.Len(t, session.spaceModuleUpdates, 2, "expect contacts.<id>.userID + contacts.<id>.roles, and NO userIDs for a customer")
	assert.Empty(t, moduleUserIDsUpdates(session.spaceModuleUpdates))
	assert.Equal(t, update.FieldPath{"contacts", memberID, "userID"}, session.spaceModuleUpdates[0].FieldPath())
	assert.Equal(t, uid, session.spaceModuleUpdates[0].Value())
	assert.Equal(t, update.FieldPath{"contacts", memberID, "roles"}, session.spaceModuleUpdates[1].FieldPath())
	assert.Equal(t, []string{customer}, session.spaceModuleUpdates[1].Value())
}

// TestUpdateContactusSpaceRecordDoesNotAddCustomerToSpaceUserIDs completes the
// founder's 2026-08-19 ruling on the AUTHORIZATION side.
//
// space.userIDs is not a membership list for display: it is the fleet's
// Firestore read gate. The deployed rule is
//
//	match /spaces/{space}/{document=**} { allow read: if ... uid in userIDs }
//
// so any uid appended to space.userIDs can read the ENTIRE space subtree --
// every module document, every contact, every child collection. Granting a
// "customer" contact role while still appending the claimant to space.userIDs
// therefore hands a non-member full read of the venue: exactly what the ruling
// forbids ("the invitee is added as a customer, never a member").
//
// A member-role claim keeps today's behaviour; see Test_updateSpaceRecord.
func TestUpdateContactusSpaceRecordDoesNotAddCustomerToSpaceUserIDs(t *testing.T) {
	const (
		uid      = "customer_user_id"
		memberID = "test_member_id1"
	)
	space := dbo4spaceus.NewSpaceEntryWithDbo("testspaceid", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Venue"},
	})
	session := &fakeSpaceContactsSession{space: space}
	session.seedContact(memberID, &briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Player"}})
	member := newFakeMemberContact("member1")

	spaceMember, err := updateContactusSpaceRecord(context.Background(), uid, memberID, const4contactus.SpaceMemberRoleCustomer, session, member)
	require.NoError(t, err, "a customer claim must still complete normally")
	require.NotNil(t, spaceMember)

	assert.NotContains(t, session.space.Data.UserIDs, uid,
		"a customer must NOT be added to space.userIDs - that grants read on the whole space subtree")
	assert.Empty(t, session.spaceUpdates,
		"a customer claim must queue no root-space update at all")

	// The claim still completes: the contact brief is linked to the user so
	// clients show the invite as joined rather than pending.
	persistedContact := session.Contacts()[memberID]
	require.NotNil(t, persistedContact)
	assert.Equal(t, uid, persistedContact.UserID, "contact brief must still be linked to the claiming user")
}

// TestGrantsSpaceUserID pins the space.userIDs decision for EVERY role
// const4contactus knows about, plus the two shapes that are not a well-known
// role at all.
//
// Only const4contactus.SpaceMemberRoleCustomer is a non-space-member role
// (founder ruling, 2026-08-19). Everything else -- including values whose
// semantics are debatable, such as "spectator" and "excluded" -- keeps today's
// behaviour on purpose: this change narrows authorisation only where a ruling
// says it must, and never guesses.
func TestGrantsSpaceUserID(t *testing.T) {
	ctx := context.Background()

	for _, role := range const4contactus.SpaceMemberWellKnownRoles {
		t.Run("well-known/"+role, func(t *testing.T) {
			want := role != const4contactus.SpaceMemberRoleCustomer
			assert.Equal(t, want, grantsSpaceUserID(ctx, role))
		})
	}

	// Belt and braces for the one value the ruling actually decided.
	assert.False(t, grantsSpaceUserID(ctx, const4contactus.SpaceMemberRoleCustomer),
		"customer must never be added to space.userIDs")

	// Fail-safe: an unrecognised role is ambiguous, so it keeps the OLD
	// behaviour (added) rather than silently losing access. The warning that
	// accompanies it is the mechanism by which such a value gets reviewed.
	assert.True(t, grantsSpaceUserID(ctx, "some-product-specific-role"),
		"an unknown role must default to the historical behaviour, not be silently narrowed")

	// An empty role never reaches here from ClaimPersonalInvite (it resolves
	// "" to SpaceMemberRoleMember first), but if that fallback ever moved the
	// safe answer is still "behave as before".
	assert.True(t, grantsSpaceUserID(ctx, ""),
		"an empty role must default to the historical behaviour")
}

// TestCustomerClaimLeavesNoTraceOnTheUserRecord replaces
// TestCustomerClaimStillWritesUserSpaceBrief, whose whole premise Option A
// reverses.
//
// That test asserted the customer's user record "still carries the space
// brief", and argued the brief was harmless because /users/{uid} is readable
// only by its owner. The second half of that argument was wrong: the brief's
// SIBLING write -- the spaceIDs append -- is the SUBJECT side of the deployed
// catch-all rule, so it granted read of every org document carrying spaceIDs.
// That is read gate 2, and closing it is exactly what this change does.
//
// The claim still completes, and the claimant's user record is still created or
// updated -- skipping that would break a first-time claimant outright. What is
// gone is the space registration: no spaces.{S} brief and no spaceIDs entry.
func TestCustomerClaimLeavesNoTraceOnTheUserRecord(t *testing.T) {
	const (
		uid       = "customer_user_id"
		spaceID   = coretypes.SpaceID("venue1")
		contactID = "player-contact"
	)

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "A venue",
			Status: dbmodels.StatusActive,
		},
	})
	session := &fakeSpaceContactsSession{space: space}
	session.seedContact(contactID, &briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "Player"}})
	member := newFakeMemberContact(contactID)

	spaceMember, err := updateContactusSpaceRecord(
		context.Background(), uid, contactID, const4contactus.SpaceMemberRoleCustomer, session, member)
	require.NoError(t, err)
	require.NotNil(t, spaceMember)
	require.NotContains(t, session.space.Data.UserIDs, uid,
		"precondition (gate 1): the customer stays out of space.userIDs")

	userData := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderUnknown,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Player"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	userData.CountryID = with.UnknownCountryID
	user := dbo4userus.NewUserEntryWithDbo(uid, userData)
	user.Record.SetError(nil)

	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	err = createOrUpdateUserRecord(
		context.Background(),
		tx,
		time.Now(),
		user,
		ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}},
		member,
		session,
		spaceMember,
		NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{
			Roles:      []string{"contributor"},
			MemberRole: const4contactus.SpaceMemberRoleCustomer,
		}),
		const4contactus.SpaceMemberRoleCustomer,
	)
	require.NoError(t, err, "a customer claim must still complete the user-record step")
	assert.Nil(t, user.Data.GetUserSpaceInfoByID(spaceID),
		"gate 2: a non-member claim must leave no space brief on the user record")
	assert.NotContains(t, user.Data.SpaceIDs, string(spaceID),
		"gate 2: and no spaceIDs entry -- that is the field the catch-all rule reads")
	assert.NotContains(t, session.space.Data.UserIDs, uid,
		"gate 1 remains closed too")
	require.NoError(t, user.Data.Validate(),
		"the record must stay valid: Spaces and SpaceIDs are still consistent")
}

// fakeClaimSession serves a stored invite record to getPersonalInviteRecords,
// so a test can drive the whole ClaimPersonalInvite flow against an invite
// that already exists in the database.
type fakeClaimSession struct {
	fakeSpaceContactsSession
	storedInvite *dbo4invitus.InviteDbo
	loadedMember MemberContact
}

func (s *fakeClaimSession) LoadMemberContact(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
	if s.loadedMember != nil {
		return s.loadedMember, nil
	}
	return s.fakeSpaceContactsSession.LoadMemberContact(ctx, getter, contactID)
}

func (s *fakeClaimSession) GetRecords(_ context.Context, _ dal.ReadSession, extraRecords ...dalrecord.Record) error {
	for _, rec := range extraRecords {
		if invite, ok := rec.Data().(*dbo4invitus.InviteDbo); ok {
			*invite = *s.storedInvite
			rec.SetError(nil)
		}
	}
	return nil
}

func (s *fakeClaimSession) SpaceModuleRecordExists() bool { return true }

// fakeClaimContactusAccess runs the ClaimPersonalInvite worker once against a
// caller-supplied transaction and session.
type fakeClaimContactusAccess struct {
	fakeContactusAccess
	tx      dal.ReadwriteTransaction
	session SpaceContactsSession
}

func (a *fakeClaimContactusAccess) RunSpaceContactsTx(
	ctx facade.ContextWithUser,
	request dto4spaceus.SpaceRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error,
) error {
	if err := request.Validate(); err != nil {
		return err
	}
	return worker(ctx, a.tx, a.session)
}

// TestClaimPersonalInviteRechecksStoredElevatedGrant drives review finding 4a
// through the LIVE claim path.
//
// InviteContactRequest.MemberRole has been accepted verbatim since tag v0.63.0
// and the deployed pin carries it, so elevated invites may already exist in
// production. The creation-side cap cannot reach them, and ClaimPersonalInvite
// used the stored grant as-is -- making every such invite a valid, claimable
// capability forever (personal invites have no expiry check on this path). The
// same hole covers an inviter demoted after minting.
func TestClaimPersonalInviteRechecksStoredElevatedGrant(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("venue1")
		inviteID         = "elevatedinvite1"
		pin              = "1234"
		inviterUID       = "inviter-uid"
		inviterContactID = "inviter-contact"
		inviteeContactID = "invitee-contact"
		claimantUID      = "claimant-uid"
	)

	newStoredInvite := func(memberRole const4contactus.SpaceMemberRole) *dbo4invitus.InviteDbo {
		invite := &dbo4invitus.InviteDbo{
			Status:           dbo4invitus.InviteStatusPending,
			Pin:              pin,
			SpaceID:          spaceID,
			ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, inviteeContactID),
			MemberRole:       string(memberRole),
			FromUserID:       inviterUID,
		}
		invite.Type = dbo4invitus.InviteTypePersonal
		invite.Channel = "link"
		invite.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
			UserID: inviterUID, ContactID: inviterContactID, Title: "Inviter",
		}}
		invite.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			ContactID: inviteeContactID, Channel: "link", Title: "Invitee",
		}}
		return invite
	}

	newRequest := func() ClaimPersonalInviteRequest {
		return ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:    InviteClaimOperationAccept,
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
				InviteRequest: InviteRequest{
					InviteID: inviteID,
					Pin:      pin,
				},
			},
		}
	}

	// runClaim wires the package-global contactus access to a one-shot double,
	// restores it afterwards, and returns whatever the claim produced.
	runClaim := func(t *testing.T, storedRole const4contactus.SpaceMemberRole, inviterRoles []const4contactus.SpaceMemberRole, contacts map[string]*briefs4contactus.ContactBrief) error {
		t.Helper()
		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeGroup,
				Title:  "A venue",
				Status: dbmodels.StatusActive,
			},
		})
		session := &fakeClaimSession{
			fakeSpaceContactsSession: fakeSpaceContactsSession{space: space, contacts: contacts},
			storedInvite:             newStoredInvite(storedRole),
		}
		if inviterRoles != nil {
			session.seedContact(inviterContactID, &briefs4contactus.ContactBrief{
				Title:      "Inviter",
				WithUserID: dbmodels.WithUserID{UserID: inviterUID},
				RolesField: with.RolesField{Roles: inviterRoles},
			})
		}

		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		// The claimant has no user record yet. This is the only read the flow
		// makes before reaching the guard -- and NO Update/Insert is expected,
		// so gomock fails the test if the refusal happens after a write.
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rec dalrecord.Record) error {
				rec.SetError(dalrecord.ErrRecordNotFound)
				return dalrecord.ErrRecordNotFound
			}).AnyTimes()

		prevAccess := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prevAccess) })
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

		ctx := facade.NewContextWithUserID(context.Background(), claimantUID)
		_, err := ClaimPersonalInvite(ctx, newRequest())
		return err
	}

	t.Run("refused: a stored owner grant whose inviter is now an ordinary member", func(t *testing.T) {
		err := runClaim(t, const4contactus.SpaceMemberRoleOwner,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember}, nil)
		require.Error(t, err,
			"BUG: a pre-cap owner-granting invite is still claimable -- the deployed pin already accepts memberRole verbatim")
		assert.ErrorIs(t, err, facade.ErrForbidden,
			"the refusal must wrap ErrForbidden so the claim route answers 403, not 401 or 500")
		assert.Contains(t, err.Error(), const4contactus.SpaceMemberRoleOwner)
	})

	t.Run("refused: the inviter is no longer a contact of the space", func(t *testing.T) {
		err := runClaim(t, const4contactus.SpaceMemberRoleAdmin, nil, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("allowed past the guard: the inviter still holds an elevated role", func(t *testing.T) {
		// The guard is not what stops this one. Execution continues into
		// updateContactusSpaceRecord and only stops there, because the space
		// has no contact for the invitee -- which is itself the proof that the
		// claim got PAST the re-check rather than being refused by it.
		err := runClaim(t, const4contactus.SpaceMemberRoleOwner,
			[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner}, nil)
		require.Error(t, err)
		assert.NotErrorIs(t, err, facade.ErrForbidden,
			"a still-elevated inviter's grant must not be refused by the claim-side re-check")
		assert.Contains(t, err.Error(), "space member is not found",
			"expected the claim to proceed past the re-check and fail later, on the missing invitee contact")
	})

	t.Run("unaffected: a non-elevated stored grant is never re-checked", func(t *testing.T) {
		// Pending member/customer invites must keep claiming exactly as
		// before, even when the inviter has left the space entirely.
		for _, storedRole := range []const4contactus.SpaceMemberRole{
			const4contactus.SpaceMemberRoleMember,
			const4contactus.SpaceMemberRoleCustomer,
			"",
		} {
			err := runClaim(t, storedRole, nil, nil)
			require.Error(t, err)
			assert.NotErrorIs(t, err, facade.ErrForbidden,
				"a stored %q grant must not be refused by the elevated-grant re-check", storedRole)
			assert.Contains(t, err.Error(), "space member is not found")
		}
	})
}

// TestCustomerClaimClosesTheSecondReadGate is the CLOSURE of the hole that
// TestCustomerClaimOpensTheSecondReadGate used to pin open.
//
// That test asserted the leak on purpose, so that whoever closed the gate had
// to come here and change it deliberately. This is that moment: the founder
// ratified Option A of WINDOW-MODEL delivery step 1.
//
// There are TWO read gates into a space's data:
//
//   - GATE 1, spaces/{S}.userIDs -- closed by PR #186: grantsSpaceUserID keeps a
//     customer out, so `match /spaces/{space}/{document=**}` does not open.
//   - GATE 2, users/{uid}.spaceIDs -- the deployed rules end with a CATCH-ALL
//     `match /{document=**} { allow list, read: if isGrantedToSpaceUser(db); }`
//     which grants read whenever
//     resource.data.spaceIDs.hasAny(users/{uid}.spaceIDs). Firestore evaluates
//     EVERY matching rule and ORs the results, so gate 1 being shut is not
//     sufficient.
//
// createOrUpdateUserRecord used to call SetSpaceBrief unconditionally, and
// SetSpaceBrief appends to spaceIDs (user_dbo.go:111-114) -- so a customer
// claim put the org's spaceID on the claimant's user record and gate 2 opened
// on every org document carrying spaceIDs (schoolus Enrolment/Class/
// Attendance/Grade all embed dbmodels.WithSpaceIDs).
//
// Option A skips SetSpaceBrief ENTIRELY for a non-member role, rather than
// suppressing only the spaceIDs append: SetSpaceBrief writes spaces.{S} and
// spaceIDs together and validateSpaces() (user_dbo.go:249-262) requires their
// cardinality to match, so a partial suppression would fail Validate() and
// error the whole claim. Option B -- relaxing that invariant fleet-wide -- was
// rejected: it is load-bearing in five other readers.
//
// The gate uses the SAME predicate as gate 1 (grantsSpaceUserID, backed by
// nonSpaceMemberRoles), so there is one table and the two gates cannot drift.
func TestCustomerClaimClosesTheSecondReadGate(t *testing.T) {
	const (
		uid       = "customer_user_id"
		spaceID   = coretypes.SpaceID("venue1")
		contactID = "player-contact"
	)

	newUser := func() dbo4userus.UserEntry {
		userData := &dbo4userus.UserDbo{
			ContactBase: briefs4contactus.ContactBase{
				ContactBrief: briefs4contactus.ContactBrief{
					Type:     briefs4contactus.ContactTypePerson,
					Gender:   dbmodels.GenderUnknown,
					AgeGroup: dbmodels.AgeGroupAdult,
					Names:    &person.NameFields{FirstName: "Player"},
				},
				Status: dbmodels.StatusActive,
			},
			Created: dbmodels.CreatedInfo{
				Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			},
		}
		userData.CountryID = with.UnknownCountryID
		user := dbo4userus.NewUserEntryWithDbo(uid, userData)
		user.Record.SetError(nil) // an EXISTING user record
		return user
	}

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "A venue",
			Status: dbmodels.StatusActive,
		},
	})
	invite := NewInviteEntryWithDbo("invite1", &dbo4invitus.InviteDbo{Roles: []string{"contributor"}})
	request := ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}}

	runClaim := func(t *testing.T, grantedRole const4contactus.SpaceMemberRole) dbo4userus.UserEntry {
		t.Helper()
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		user := newUser()
		require.NoError(t, createOrUpdateUserRecord(
			context.Background(), tx, time.Now(), user, request,
			newFakeMemberContact(contactID), &fakeSpaceContactsSession{space: space},
			&briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{RolesField: with.RolesField{Roles: []string{grantedRole}}}}, invite, grantedRole))
		return user
	}

	t.Run("a customer claim leaves NO spaceID on the user record", func(t *testing.T) {
		user := runClaim(t, const4contactus.SpaceMemberRoleCustomer)

		assert.NotContains(t, user.Data.SpaceIDs, string(spaceID),
			"BUG: read gate 2 is open -- this spaceID grants read of every org document"+
				" carrying spaceIDs (schoolus Enrolment/Class/Attendance/Grade)")
		assert.Nil(t, user.Data.GetUserSpaceInfoByID(spaceID),
			"Option A leaves NO trace on the user record: the holder is not a member,"+
				" so they must not appear in a member-space switcher."+
				" The home-Space mirror is what tells them the window exists.")
		require.NoError(t, user.Data.Validate(),
			"the record must stay valid: validateSpaces() requires len(Spaces)==len(SpaceIDs),"+
				" which is why suppressing only the spaceIDs append (Option B) was rejected")
	})

	t.Run("a member claim is unchanged", func(t *testing.T) {
		user := runClaim(t, const4contactus.SpaceMemberRoleMember)

		require.Contains(t, user.Data.SpaceIDs, string(spaceID),
			"an ordinary member claim must still register the space")
		brief := user.Data.GetUserSpaceInfoByID(spaceID)
		require.NotNil(t, brief, "a member must still get their user-space brief")
		require.Equal(t, contactID, brief.UserContactID)
		require.NoError(t, user.Data.Validate())
	})

	t.Run("gate 1 and gate 2 share one predicate", func(t *testing.T) {
		// The two gates must never drift: a role that does not make you a user
		// OF the space must not put the space on your user record either.
		for _, role := range const4contactus.SpaceMemberWellKnownRoles {
			user := runClaim(t, role)
			assert.Equal(t, grantsSpaceUserID(context.Background(), role),
				slices.Contains(user.Data.SpaceIDs, string(spaceID)),
				"role %q: gate 2 must follow the same rule as gate 1", role)
		}
	})
}

func TestRoleOnlyInviteClaimWithoutUserIDsAcrossAffectedCopies(t *testing.T) {
	const gate = "cm.role_only_invite_gate"
	const spaceID = coretypes.SpaceID("cm_role_only_space")
	const claimantUID = "claimant-uid-1"
	const contactID = "contact-mentor-1"

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{spaceID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "cm",
		ReservedRoles:       []string{"mentor", "cm-system"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}))

	ctx := context.Background()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		InviteGate: gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeCompany,
			Title:  "Test Company",
			Status: dbmodels.StatusActive,
		},
		WithUserIDs: dbmodels.WithUserIDs{
			UserIDs: []string{"owner-uid"},
		},
	})

	session := &fakeSpaceContactsSession{
		space: space,
	}
	brief := &briefs4contactus.ContactBrief{
		Type:       briefs4contactus.ContactTypePerson,
		RolesField: with.RolesField{Roles: []string{}},
	}
	session.seedContact(contactID, brief)

	member := newFakeMemberContact(contactID)
	member.contactBase.ContactBrief = *brief

	// 1. grantsSpaceUserID must be false for role-only invite role "mentor"
	assert.False(t, grantsSpaceUserID(ctx, "mentor", gate), "role-only invite role mentor must not grant space user ID")

	// 2. updateContactusSpaceRecord with role-only role
	spaceMember, err := updateContactusSpaceRecord(ctx, claimantUID, contactID, "mentor", session, member, gate)
	require.NoError(t, err)
	assert.Contains(t, spaceMember.Roles, "mentor")

	// Check Copy 1: space.UserIDs
	assert.False(t, session.Space().Data.HasUserID(claimantUID), "Copy 1: space.UserIDs must NOT contain claimant UID")

	// Check Copy 2: space module UserIDs
	assert.NotContains(t, session.SpaceModuleUserIDs(), claimantUID, "Copy 2: space module UserIDs must NOT contain claimant UID")

	// Check Copy 3: user record spaces and spaceIDs
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	user := dbo4userus.NewUserEntry(claimantUID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Claimant"}
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.Status = dbmodels.StatusActive
	user.Data.CountryID = with.UnknownCountryID
	user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}

	invite := NewInviteEntryWithDbo("inv1", &dbo4invitus.InviteDbo{
		Gate:       gate,
		MemberRole: "mentor",
	})
	req := ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}}

	err = createOrUpdateUserRecord(ctx, tx, time.Now(), user, req, member, session, spaceMember, invite, "mentor")
	require.NoError(t, err)

	assert.NotContains(t, user.Data.SpaceIDs, string(spaceID), "Copy 3: user.Data.SpaceIDs must NOT contain spaceID")
	assert.Nil(t, user.Data.GetUserSpaceInfoByID(spaceID), "Copy 3: user.Data.Spaces must NOT contain space brief")
}

func TestReservedRoleClaimAndRebindingGuards(t *testing.T) {
	const gate = "cm.claim_guard_gate"
	const spaceID = coretypes.SpaceID("cm_claim_guard_space")

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{spaceID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "cm",
		ReservedRoles:       []string{"cm-system", "mentor"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}))

	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("attacker-uid"))

	t.Run("unauthorized claim of reserved role on generic route refused", func(t *testing.T) {
		session := newTakeoverSession(false)
		session.storedInvite = takeoverInvite()
		session.storedInvite.Gate = gate
		session.storedInvite.MemberRole = "cm-system" // reserved role!
		session.space.Data.InviteGate = gate

		prev := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prev) })
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

		// Generic claim without AllowGate or required authority
		_, err := ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)

		// Even with AllowGate, native authority is required for reserved role
		_, err = ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(gate))
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("unauthorized claim targeting contact with reserved role refused", func(t *testing.T) {
		session := newTakeoverSession(false)
		session.storedInvite = takeoverInvite()
		session.storedInvite.Gate = gate
		session.storedInvite.MemberRole = "" // ordinary role
		session.space.Data.InviteGate = gate

		// Target contact already holds reserved role
		session.contacts[takeoverOwnerContact].Roles = []string{"cm-system"}

		prev := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prev) })
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

		_, err := ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)

		// Even with AllowGate, native authority is required to take over reserved contact
		_, err = ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(gate))
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
	})

	t.Run("cannot rebind contact with reserved role without native authority", func(t *testing.T) {
		session := newTakeoverSession(false)
		session.storedInvite = takeoverInvite()
		session.storedInvite.Gate = gate
		session.storedInvite.MemberRole = "member" // ordinary role
		session.space.Data.InviteGate = gate

		// Ensure target contact brief in session.Contacts has no reserved roles
		delete(session.contacts, takeoverOwnerContact)

		// Member contact loaded from LoadMemberContact has another user's ID and a reserved role
		rebindMember := newFakeMemberContact(takeoverOwnerContact)
		rebindMember.contactBase.UserID = "victim-uid"
		rebindMember.contactBase.Roles = []string{"cm-system"}
		session.loadedMember = rebindMember

		prev := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prev) })
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

		_, err := ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(gate))
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
		assert.Contains(t, err.Error(), "cannot rebind contact with reserved role")
	})

	t.Run("mentor role-only claim requires authority and checks inviter", func(t *testing.T) {
		const mentorGate = "cm.mentor_claim_gate"
		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:                mentorGate,
			ReservedSpaceIDs:    []coretypes.SpaceID{takeoverSpaceID},
			RequiredSpaceType:   coretypes.SpaceTypeCompany,
			RequiredMarker:      "committed",
			ReservedRoles:       []string{"mentor", "cm-system"},
			RoleOnlyInviteRoles: []string{"mentor"},
		}))

		session := newTakeoverSession(true)
		session.storedInvite = takeoverInvite()
		session.storedInvite.FromUserID = takeoverOwnerUID
		session.storedInvite.From.UserID = takeoverOwnerUID
		session.storedInvite.From.ContactID = takeoverOwnerContact
		session.storedInvite.Gate = mentorGate
		session.storedInvite.MemberRole = "mentor"
		session.space.Data.InviteGate = mentorGate

		prev := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prev) })
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})

		// 1. Missing authority callback is rejected
		_, err := ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(mentorGate))
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
		assert.Empty(t, session.spaceModuleUpdates)
		assert.Empty(t, session.spaceUpdates)

		// 2. Demoted inviter is rejected
		session.contacts[takeoverOwnerContact].Roles = []string{"ordinary_member"} // Demoted!
		called := false
		authOpt := RequireCurrentClaimAuthority(func(ctx context.Context, tx dal.ReadSession, facts ClaimAuthorityFacts) error {
			called = true
			return nil
		})
		_, err = ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(mentorGate), authOpt)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
		assert.Empty(t, session.spaceModuleUpdates)
		assert.Empty(t, session.spaceUpdates)

		// 3. Mismatched gate is rejected
		session.contacts[takeoverOwnerContact].Roles = []string{const4contactus.SpaceMemberRoleMember, const4contactus.SpaceMemberRoleOwner} // Restored elevated
		session.storedInvite.Gate = "other.mismatched_gate"
		_, err = ClaimPersonalInviteWithOptions(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(mentorGate), authOpt)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrForbidden)
		assert.Empty(t, session.spaceModuleUpdates)
		assert.Empty(t, session.spaceUpdates)

		// 4. Authorized positive: valid inviter, matching gate, valid callback -> succeeds
		session.seedContact("mentorcontact", &briefs4contactus.ContactBrief{Title: "Mentor Invitee", Names: &person.NameFields{FirstName: "Mentor"}})
		session.storedInvite.ToSpaceContactID = briefs4contactus.GetFullContactID(takeoverSpaceID, "mentorcontact")
		session.storedInvite.To.ContactID = "mentorcontact"
		session.storedInvite.Gate = mentorGate
		session.storedInvite.FromUserID = takeoverOwnerUID
		session.storedInvite.From.UserID = takeoverOwnerUID
		session.storedInvite.From.ContactID = takeoverOwnerContact
		called = false

		claimantUser := dbo4userus.NewUserEntry(takeoverSecondAcctUID)
		claimantUser.Data.Type = briefs4contactus.ContactTypePerson
		claimantUser.Data.Status = dbmodels.StatusActive
		claimantUser.Data.Names = &person.NameFields{FirstName: "Claimant", LastName: "User"}
		claimantUser.Data.Gender = "unknown"
		claimantUser.Data.AgeGroup = "unknown"
		claimantUser.Data.CountryID = with.UnknownCountryID
		claimantUser.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}

		var observedUserDbo *dbo4userus.UserDbo
		var inviteUpdateApplied bool
		var userUpdates []update.Update

		txPositive := mock_dal.NewMockReadwriteTransaction(ctrl)
		txPositive.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, record dalrecord.Record) error {
			if strings.Contains(record.Key().String(), takeoverSecondAcctUID) {
				if u, ok := record.Data().(*dbo4userus.UserDbo); ok {
					*u = *claimantUser.Data
					observedUserDbo = u
					return nil
				}
			}
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()
		txPositive.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, key *dalrecord.Key, updates []update.Update, _ ...dal.Precondition) error {
				if key != nil && (key.ID == string(takeoverInviteID) || strings.Contains(key.String(), string(takeoverInviteID))) {
					for _, u := range updates {
						if u.FieldName() == "status" {
							if statusVal, ok := u.Value().(dbo4invitus.InviteStatus); ok {
								session.storedInvite.Status = statusVal
								inviteUpdateApplied = true
							} else if statusStr, ok := u.Value().(string); ok {
								session.storedInvite.Status = dbo4invitus.InviteStatus(statusStr)
								inviteUpdateApplied = true
							}
						}
					}
					return nil
				}
				if key != nil && strings.Contains(key.String(), takeoverSecondAcctUID) {
					userUpdates = append(userUpdates, updates...)
					return nil
				}
				return nil
			}).AnyTimes()
		txPositive.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: txPositive, session: session})

		claimCtx := facade.NewContextWithUserID(context.Background(), takeoverSecondAcctUID)
		res, err := ClaimPersonalInviteWithOptions(claimCtx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     InviteClaimOperationAccept,
				InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
			},
		}, AllowGate(mentorGate), authOpt)
		require.NoError(t, err)
		assert.NotNil(t, res)
		assert.True(t, called)
		// Role-only: claimant should not be added to space.UserIDs
		assert.NotContains(t, session.space.Data.UserIDs, takeoverSecondAcctUID)
		assert.NotContains(t, session.SpaceModuleUserIDs(), takeoverSecondAcctUID)
		assert.Equal(t, takeoverSecondAcctUID, session.contacts["mentorcontact"].UserID)
		assert.Contains(t, session.contacts["mentorcontact"].Roles, "mentor")

		// Invite status update must be captured and applied from exact update
		assert.True(t, inviteUpdateApplied, "exact invite status update must be applied")
		assert.Equal(t, dbo4invitus.InviteStatusAccepted, session.storedInvite.Status)

		// Assert zero user record updates written
		assert.Empty(t, userUpdates, "no updates should be written to claimant user record for role-only claim")

		// Assert real loaded claimant user state: active with valid person details, zero space registration
		require.NotNil(t, observedUserDbo, "claimant user record must be loaded by production")
		assert.Equal(t, dbmodels.StatusActive, observedUserDbo.Status)
		require.NotNil(t, observedUserDbo.Names)
		assert.Equal(t, "Claimant", observedUserDbo.Names.FirstName)
		assert.Equal(t, "User", observedUserDbo.Names.LastName)
		assert.Nil(t, observedUserDbo.GetUserSpaceInfoByID(takeoverSpaceID))
		assert.False(t, slices.Contains(observedUserDbo.SpaceIDs, string(takeoverSpaceID)))
		assert.Empty(t, observedUserDbo.Spaces)
		assert.Empty(t, observedUserDbo.SpaceIDs)
	})
}
