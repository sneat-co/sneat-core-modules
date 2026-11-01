// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"slices"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

// Recording Contactus contracts backed by the owned in-memory DAL. Real InvItus
// claim logic performs the PIN/gate/role/target checks and persisted mutations.
// This fixture does not certify the separately published Contactus provider.
type ownedMember struct {
	id   string
	rec  record.Record
	data *briefs4contactus.ContactBase
}

func (m ownedMember) ID() string                                         { return m.id }
func (m ownedMember) Key() *record.Key                                   { return m.rec.Key() }
func (m ownedMember) Record() record.Record                              { return m.rec }
func (m ownedMember) ContactBase() *briefs4contactus.ContactBase         { return m.data }
func (m ownedMember) Emails() map[string]*with.CommunicationChannelProps { return nil }
func (m ownedMember) Phones() map[string]*with.CommunicationChannelProps { return nil }

type ownedModule struct {
	Contacts map[string]*briefs4contactus.ContactBrief `json:"contacts"`
	UserIDs  []string                                  `json:"userIDs"`
}
type ownedSession struct {
	facade4invitus.SpaceContactsSession
	space                       dbo4spaceus.SpaceEntry
	mod                         ownedModule
	rec                         record.Record
	moduleUpdates, spaceUpdates []update.Update
}

func newOwnedSession(id coretypes.SpaceID) *ownedSession {
	s := &ownedSession{space: dbo4spaceus.NewSpaceEntry(id)}
	s.rec = newRecord(record.NewKeyWithParentAndID(s.space.Key, "ext", "contactus"), &s.mod)
	return s
}
func (s *ownedSession) Space() dbo4spaceus.SpaceEntry                       { return s.space }
func (s *ownedSession) Contacts() map[string]*briefs4contactus.ContactBrief { return s.mod.Contacts }
func (s *ownedSession) GetContactBriefByUserID(id string) (string, *briefs4contactus.ContactBrief) {
	for k, v := range s.mod.Contacts {
		if v.UserID == id {
			return k, v
		}
	}
	return "", nil
}
func (s *ownedSession) AddContact(id string, b *briefs4contactus.ContactBrief) {
	s.mod.Contacts[id] = b
}
func (s *ownedSession) AddSpaceModuleUserID(id string) []update.Update {
	if !slices.Contains(s.mod.UserIDs, id) {
		s.mod.UserIDs = append(s.mod.UserIDs, id)
	}
	return []update.Update{update.ByFieldName("userIDs", s.mod.UserIDs)}
}
func (s *ownedSession) SpaceModuleUserIDs() []string  { return s.mod.UserIDs }
func (s *ownedSession) SpaceModuleRecordExists() bool { return s.rec.Exists() }
func (s *ownedSession) SpaceModuleRecordError() error { return s.rec.Error() }
func (s *ownedSession) SpaceModuleKey() *record.Key   { return s.rec.Key() }
func (s *ownedSession) AppendSpaceModuleUpdates(v ...update.Update) {
	s.moduleUpdates = append(s.moduleUpdates, v...)
}
func (s *ownedSession) AppendSpaceUpdates(v ...update.Update) {
	s.spaceUpdates = append(s.spaceUpdates, v...)
}
func (s *ownedSession) GetRecords(ctx context.Context, tx dal.ReadSession, records ...record.Record) error {
	for _, r := range append([]record.Record{s.rec}, records...) {
		if err := tx.Get(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
func (s *ownedSession) NewMemberContact(id string) facade4invitus.MemberContact {
	data := new(briefs4contactus.ContactBase)
	return ownedMember{id: id, data: data, rec: newRecord(record.NewKeyWithParentAndID(s.rec.Key(), "contacts", id), data)}
}
func (s *ownedSession) LoadMemberContact(ctx context.Context, tx dal.ReadSession, id string) (facade4invitus.MemberContact, error) {
	m := s.NewMemberContact(id)
	return m, tx.Get(ctx, m.Record())
}

type ownedContactAccess struct {
	facade4invitus.ContactusAccess
	db      dal.DB
	observe func(context.Context)
}

func (a ownedContactAccess) RunSpaceContactsTx(ctx facade.ContextWithUser, req dto4spaceus.SpaceRequest, fn func(facade.ContextWithUser, dal.ReadwriteTransaction, facade4invitus.SpaceContactsSession) error) error {
	return a.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if a.observe != nil {
			a.observe(txCtx)
		}
		s := newOwnedSession(req.SpaceID)
		if err := tx.Get(txCtx, s.space.Record); err != nil {
			return err
		}
		if err := fn(facade.NewContextWithUser(txCtx, ctx.User()), tx, s); err != nil {
			return err
		}
		if len(s.moduleUpdates) > 0 {
			if err := tx.Update(txCtx, s.rec.Key(), s.moduleUpdates); err != nil {
				return err
			}
		}
		if len(s.spaceUpdates) > 0 {
			return tx.Update(txCtx, s.space.Key, s.spaceUpdates)
		}
		return nil
	})
}

func inviteFixture(t *testing.T) (*Service, dal.DB, VerifiedAuthority, VerifiedAuthority, facade4invitus.ClaimPersonalInviteRequest) {
	t.Helper()
	s, db, n := fixture(t)
	contributor(t)
	owner, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	space, err := s.CreateSpace(context.Background(), owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned invite Space", RequestID: "owned-invite-space"})
	require.NoError(t, err)
	n.Subject = "owned-second-native-subject"
	n.FirebaseUID = "secondauthenticationuser"
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil })
	claimant, err := s.Enroll(context.Background(), "owned.second.token")
	require.NoError(t, err)
	mod := ownedModule{UserIDs: []string{owner.AuthorityID()}, Contacts: map[string]*briefs4contactus.ContactBrief{"owner": {Title: "Owner", WithUserID: dbmodels.WithUserID{UserID: owner.AuthorityID()}, RolesField: with.RolesField{Roles: []string{"owner", "member"}}}, "invitee": {Title: "New member", Type: briefs4contactus.ContactTypePerson, Gender: "unknown", AgeGroup: "unknown"}}}
	session := newOwnedSession(space.Space.ID)
	put(t, db, session.rec.Key(), &mod)
	member := session.NewMemberContact("invitee")
	*member.ContactBase() = minimalUser("unbound-contact", s.config.Now()).Data.ContactBase
	put(t, db, member.Key(), member.ContactBase())
	invite := facade4invitus.NewInviteEntryWithDbo("owned-authority-invite", &dbo4invitus.InviteDbo{InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal, Channel: "link", ComposeOnly: true, From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: owner.AuthorityID(), ContactID: "owner", Title: "Owner"}}, To: &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "invitee", Channel: "link", Title: "New member"}}}, Status: dbo4invitus.InviteStatusPending, Pin: "12345678901234567890", SpaceID: space.Space.ID, FromUserID: owner.AuthorityID(), ToSpaceContactID: briefs4contactus.GetFullContactID(space.Space.ID, "invitee"), Gate: s.InviteGate(), MemberRole: "member", Roles: []string{"member"}, CreatedAt: s.config.Now(), Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "owned-fixture", RemoteAddr: "127.0.0.1"}}})
	require.NoError(t, invite.Data.Validate())
	put(t, db, invite.Key, invite.Data)
	facade4invitus.RegisterContactusAccess(ownedContactAccess{db: db})
	t.Cleanup(func() { facade4invitus.RegisterContactusAccess(nil) })
	req := facade4invitus.ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: space.Space.ID}, ClaimInviteRequest: facade4invitus.ClaimInviteRequest{Operation: facade4invitus.InviteClaimOperationAccept, RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "owned-fixture", RemoteAddr: "127.0.0.1"}, InviteRequest: facade4invitus.InviteRequest{InviteID: invite.ID, Pin: invite.Data.Pin}}}
	return s, db, owner, claimant, req
}

func TestAuthorityNormalGatedInviteJoinsAsMappedPrincipal(t *testing.T) {
	s, db, owner, claimant, req := inviteFixture(t)
	response, err := s.ClaimInvite(context.Background(), claimant, req)
	require.NoError(t, err)
	require.Equal(t, dbo4invitus.InviteStatusAccepted, response.Invite.Data.Status)
	space := dbo4spaceus.NewSpaceEntry(req.SpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.ElementsMatch(t, []string{owner.AuthorityID(), claimant.AuthorityID()}, space.Data.UserIDs)
	require.NotContains(t, space.Data.UserIDs, claimant.NativeUID())
	u := dbo4userus.NewUserEntry(claimant.AuthorityID())
	require.NoError(t, db.Get(context.Background(), u.Record))
	require.Equal(t, []string{string(req.SpaceID)}, u.Data.SpaceIDs)
	require.Equal(t, "invitee", u.Data.Spaces[string(req.SpaceID)].UserContactID)
	require.Contains(t, u.Data.Spaces[string(req.SpaceID)].Roles, "member")
	session := newOwnedSession(req.SpaceID)
	require.NoError(t, db.Get(context.Background(), session.rec))
	require.Equal(t, claimant.AuthorityID(), session.mod.Contacts["invitee"].UserID)
	require.NotContains(t, session.mod.UserIDs, claimant.NativeUID())
	member := session.NewMemberContact("invitee")
	require.NoError(t, db.Get(context.Background(), member.Record()))
	require.Equal(t, claimant.AuthorityID(), member.ContactBase().UserID)
}

func TestAuthorityInviteRefusesGenericLegacyOldGatesAndRevocation(t *testing.T) {
	for _, mode := range []string{"generic-legacy", "old-invite", "wrong-realm", "wrong-space-gate", "old-target", "revoked", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			s, db, _, claimant, req := inviteFixture(t)
			var err error
			switch mode {
			case "generic-legacy":
				_, err = facade4invitus.ClaimPersonalInvite(facade.NewContextWithUserID(context.Background(), claimant.NativeUID()), req)
			case "old-invite", "wrong-realm":
				i := facade4invitus.NewInviteEntry(req.InviteID)
				require.NoError(t, db.Get(context.Background(), i.Record))
				i.Data.Gate = ""
				if mode == "wrong-realm" {
					i.Data.Gate = "other.authority"
				}
				put(t, db, i.Key, i.Data)
				_, err = s.ClaimInvite(context.Background(), claimant, req)
			case "wrong-space-gate":
				space := dbo4spaceus.NewSpaceEntry(req.SpaceID)
				require.NoError(t, db.Get(context.Background(), space.Record))
				space.Data.InviteGate = "other.authority"
				put(t, db, space.Key, space.Data)
				_, err = s.ClaimInvite(context.Background(), claimant, req)
			case "old-target":
				session := newOwnedSession(req.SpaceID)
				m := session.NewMemberContact("invitee")
				require.NoError(t, db.Get(context.Background(), m.Record()))
				m.ContactBase().UserID = claimant.NativeUID()
				put(t, db, m.Key(), m.ContactBase())
				_, err = s.ClaimInvite(context.Background(), claimant, req)
			case "revoked":
				b := loadBinding(t, s, db, claimant.native.Subject)
				b.Status = "revoked"
				put(t, db, authKey("authorityBindings", s.bindingID(claimant.native.Subject)), &b)
				_, err = s.ClaimInvite(context.Background(), claimant, req)
			case "unverified":
				_, err = s.ClaimInvite(context.Background(), VerifiedAuthority{}, req)
			}
			require.Error(t, err)
			u := dbo4userus.NewUserEntry(claimant.AuthorityID())
			require.NoError(t, db.Get(context.Background(), u.Record))
			require.Empty(t, u.Data.SpaceIDs)
		})
	}
}
