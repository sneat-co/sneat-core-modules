// Copyright 2026 Sneat.app

package facade4invitus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contract4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAuthorityClaimNilCurrentVerifierFailsBeforeUserReadOrMutation(t *testing.T) {
	session := newTakeoverSession(false)
	session.storedInvite = takeoverInvite()
	previous := contactusAccess
	t.Cleanup(func() { RegisterContactusAccess(previous) })
	RegisterContactusAccess(&fakeClaimContactusAccess{tx: mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), session: session})
	_, err := ClaimPersonalInviteWithOptions(facade.NewContextWithUserID(context.Background(), takeoverAttackerUID), ClaimPersonalInviteRequest{
		SpaceRequest:       dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{Operation: InviteClaimOperationAccept, InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin}},
	}, RequireCurrentClaimAuthority(nil))
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Empty(t, session.spaceUpdates)
	require.Empty(t, session.spaceModuleUpdates)
}

// claimRig drives the takeover fixture's claim against a mock transaction whose
// user read and writes the caller controls.
type claimRig struct {
	user          func(*dbo4userus.UserDbo) bool // returns false => user record not found
	failUserWrite error
	failEvent     error
	opts          []ClaimOption
	inserted      []dalrecord.Record
	updatedKeys   []string
}

func (r *claimRig) run(t *testing.T, session SpaceContactsSession, claimantUID string) error {
	t.Helper()
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec dalrecord.Record) error {
			if u, ok := rec.Data().(*dbo4userus.UserDbo); ok {
				existing := validExistingUser(claimantUID)
				*u = existing
				if r.user != nil && !r.user(u) {
					rec.SetError(dalrecord.ErrRecordNotFound)
					return dalrecord.ErrRecordNotFound
				}
				rec.SetError(nil)
				return nil
			}
			rec.SetError(dalrecord.ErrRecordNotFound)
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key *dalrecord.Key, _ any, _ ...any) error {
			r.updatedKeys = append(r.updatedKeys, key.Collection())
			if r.failUserWrite != nil && key.Collection() == "users" {
				return r.failUserWrite
			}
			return nil
		}).AnyTimes()
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec dalrecord.Record, _ ...dal.InsertOption) error {
			r.inserted = append(r.inserted, rec)
			if _, isEvent := rec.Data().(*contract4contactus.ContactAuthorityEvent); isEvent && r.failEvent != nil {
				return r.failEvent
			}
			return nil
		}).AnyTimes()
	prev := contactusAccess
	t.Cleanup(func() { RegisterContactusAccess(prev) })
	RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})
	_, err := ClaimPersonalInviteWithOptions(facade.NewContextWithUserID(context.Background(), claimantUID), ClaimPersonalInviteRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: takeoverSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{
			Operation:     InviteClaimOperationAccept,
			RemoteClient:  dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			InviteRequest: InviteRequest{InviteID: takeoverInviteID, Pin: takeoverPin},
		},
	}, r.opts...)
	return err
}

func unboundTakeoverSession() *fakeClaimSession {
	session := newTakeoverSession(false)
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = takeoverInvite()
	return session
}

func TestAuthorityClaimVerifierRefusalStopsBoundContactClaimBeforeAnyWrite(t *testing.T) {
	session := newTakeoverSession(true)
	session.Contacts()[takeoverOwnerContact].Roles = nil
	session.storedInvite = takeoverInvite()
	session.storedInvite.Gate = "gate.one"
	refusal := errors.New("current authority refused")
	var facts ClaimAuthorityFacts
	rig := &claimRig{opts: []ClaimOption{AllowGate("gate.one"), RequireCurrentClaimAuthority(
		func(_ context.Context, _ dal.ReadSession, f ClaimAuthorityFacts) error { facts = f; return refusal })}}
	err := rig.run(t, boundMemberSession{session, takeoverOwnerUID}, takeoverOwnerUID)
	require.ErrorIs(t, err, refusal)
	require.Equal(t, ClaimAuthorityFacts{ClaimantID: takeoverOwnerUID, InviteGate: "gate.one", TargetUserID: takeoverOwnerUID}, facts)
	require.Empty(t, rig.updatedKeys)
	require.Empty(t, rig.inserted)
	require.Empty(t, session.spaceUpdates)
	require.Empty(t, session.spaceModuleUpdates)
}

func TestAuthorityClaimVerifierApprovalLetsUnboundClaimComplete(t *testing.T) {
	session := unboundTakeoverSession()
	var facts ClaimAuthorityFacts
	rig := &claimRig{opts: []ClaimOption{RequireCurrentClaimAuthority(
		func(_ context.Context, _ dal.ReadSession, f ClaimAuthorityFacts) error { facts = f; return nil })}}
	require.NoError(t, rig.run(t, session, takeoverSecondAcctUID))
	require.Equal(t, ClaimAuthorityFacts{ClaimantID: takeoverSecondAcctUID}, facts, "an unbound target reports no target user")
	require.Equal(t, takeoverSecondAcctUID, session.Contacts()[takeoverOwnerContact].UserID)
}

func TestClaimRefusesUserWhoseSpaceBriefPointsAtAnotherContact(t *testing.T) {
	session := unboundTakeoverSession()
	rig := &claimRig{user: func(u *dbo4userus.UserDbo) bool {
		u.Spaces = map[string]*dbo4userus.UserSpaceBrief{string(takeoverSpaceID): {UserContactID: "someothercontact"}}
		return true
	}}
	err := rig.run(t, session, takeoverSecondAcctUID)
	require.ErrorIs(t, err, facade.ErrForbidden)
	require.ErrorContains(t, err, "another contact binding")
	require.Empty(t, rig.updatedKeys)
	require.Empty(t, rig.inserted)
}

func TestClaimReportsUserRecordWriteFailure(t *testing.T) {
	session := unboundTakeoverSession()
	writeErr := errors.New("user write exploded")
	rig := &claimRig{failUserWrite: writeErr}
	err := rig.run(t, session, takeoverSecondAcctUID)
	require.ErrorIs(t, err, writeErr)
	require.ErrorContains(t, err, "failed to create or update user record")
}

func TestClaimReportsAuthorityEventInsertFailure(t *testing.T) {
	session := unboundTakeoverSession()
	insertErr := errors.New("event insert exploded")
	rig := &claimRig{failEvent: insertErr}
	err := rig.run(t, session, takeoverSecondAcctUID)
	require.ErrorIs(t, err, insertErr)
	require.ErrorContains(t, err, "failed to update space member record")
}

// boundMemberSession loads the target contact already bound to a user.
type boundMemberSession struct {
	*fakeClaimSession
	userID string
}

func (s boundMemberSession) LoadMemberContact(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
	member, err := s.fakeClaimSession.LoadMemberContact(ctx, getter, contactID)
	member.ContactBase().UserID = s.userID
	return member, err
}

// badStatusMemberSession loads the target contact with a status that no
// authority event may carry.
type badStatusMemberSession struct{ *fakeClaimSession }

func (s badStatusMemberSession) LoadMemberContact(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
	member, err := s.fakeClaimSession.LoadMemberContact(ctx, getter, contactID)
	member.ContactBase().Status = "bogus-status"
	return member, err
}

func TestClaimReportsInvalidAuthorityEventWithoutInsertingIt(t *testing.T) {
	session := unboundTakeoverSession()
	rig := &claimRig{}
	err := rig.run(t, badStatusMemberSession{session}, takeoverSecondAcctUID)
	require.ErrorContains(t, err, "invalid native contact authority status")
	for _, rec := range rig.inserted {
		_, isEvent := rec.Data().(*contract4contactus.ContactAuthorityEvent)
		require.False(t, isEvent, "invalid event was inserted")
	}
}

func TestClaimCreatesUserRecordFromSpaceMemberNamesWhenContactHasNone(t *testing.T) {
	session := unboundTakeoverSession()
	rig := &claimRig{user: func(*dbo4userus.UserDbo) bool { return false }}
	require.NoError(t, rig.run(t, session, takeoverSecondAcctUID))
	var created *dbo4userus.UserDbo
	for _, rec := range rig.inserted {
		if u, ok := rec.Data().(*dbo4userus.UserDbo); ok {
			created = u
		}
	}
	require.NotNil(t, created, "a new user record is inserted")
	require.NotNil(t, created.Names)
	require.Equal(t, "Legit", created.Names.FirstName)
}
