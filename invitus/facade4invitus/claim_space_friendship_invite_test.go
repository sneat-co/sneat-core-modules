package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/dalgo/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

const (
	testFriendshipInviteID = "friendship_invite_1"
	testInviterUserID      = "user_a"
	testClaimerUserID      = "user_b"
	testInvitingSpaceID    = coretypes.SpaceID("familyx") // Space X - creates the invite
	testClaimerSpaceID     = coretypes.SpaceID("familyy") // Space Y - accepts the invite
)

func newTestFriendshipInviteDbo() *dbo4invitus.InviteDbo {
	return &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeSpaceFriendship,
			Channel: "link",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{
					UserID:    testInviterUserID,
					ContactID: "contact_a",
					Title:     "Adult A",
				},
			},
		},
		Status:     dbo4invitus.InviteStatusPending,
		Pin:        "1234",
		SpaceID:    testInvitingSpaceID,
		FromUserID: testInviterUserID,
		Roles:      []string{dbo4linkage.RelationshipRoleFriend},
		CreatedAt:  time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{
				HostOrApp:  "unit-test",
				RemoteAddr: "127.0.0.1",
			},
		},
	}
}

func newTestClaimerUserDbo() *dbo4userus.UserDbo {
	userDbo := new(dbo4userus.UserDbo)
	userDbo.Type = "person"
	userDbo.Gender = "unknown"
	userDbo.AgeGroup = "unknown"
	userDbo.CountryID = with.UnknownCountryID
	userDbo.Names = &person.NameFields{FirstName: "Adult", LastName: "B"}
	userDbo.Spaces = map[string]*dbo4userus.UserSpaceBrief{
		string(testClaimerSpaceID): {
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:  "family",
				Title: "Family Y",
				OptionalCountryID: with.OptionalCountryID{
					CountryID: with.UnknownCountryID,
				},
			},
			Roles: []string{"contributor"},
		},
	}
	userDbo.SpaceIDs = []string{string(testClaimerSpaceID)}
	return userDbo
}

// newFriendshipClaimTx returns a strict mock transaction that serves the
// friendship invite and the claimer's user record and records every write.
// Any tx call that is not explicitly expected fails the test - this is what
// proves the friendship claim path never touches membership records
// (contacts, space userIDs, user.spaces).
type friendshipClaimTxRecorder struct {
	tx       *mock_dal.MockReadwriteTransaction
	inserted map[string]dal.Record
	updates  map[string][]update.Update
}

func newFriendshipClaimTx(
	t *testing.T,
	inviteDbo *dbo4invitus.InviteDbo,
	userDbo *dbo4userus.UserDbo,
) *friendshipClaimTxRecorder {
	mockCtrl := gomock.NewController(t)
	r := &friendshipClaimTxRecorder{
		tx:       mock_dal.NewMockReadwriteTransaction(mockCtrl),
		inserted: make(map[string]dal.Record),
		updates:  make(map[string][]update.Update),
	}
	r.tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec dal.Record) error {
			switch key := rec.Key().String(); key {
			case InvitesCollection + "/" + testFriendshipInviteID:
				if inviteDbo == nil {
					rec.SetError(dal.ErrRecordNotFound)
					return dal.ErrRecordNotFound
				}
				rec.SetError(nil)
				*rec.Data().(*dbo4invitus.InviteDbo) = *inviteDbo
				return nil
			case dbo4userus.UsersCollection + "/" + testClaimerUserID:
				if userDbo == nil {
					rec.SetError(dal.ErrRecordNotFound)
					return dal.ErrRecordNotFound
				}
				rec.SetError(nil)
				*rec.Data().(*dbo4userus.UserDbo) = *userDbo
				return nil
			case "spaces/" + string(testInvitingSpaceID) + "/ext/linkage",
				"spaces/" + string(testClaimerSpaceID) + "/ext/linkage":
				rec.SetError(dal.ErrRecordNotFound)
				return dal.ErrRecordNotFound
			default:
				t.Errorf("unexpected tx.Get for key: %s", key)
				rec.SetError(dal.ErrRecordNotFound)
				return dal.ErrRecordNotFound
			}
		}).AnyTimes()
	r.tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec dal.Record, _ ...dal.InsertOption) error {
			r.inserted[rec.Key().String()] = rec
			return nil
		}).AnyTimes()
	r.tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key *dal.Key, updates []update.Update, _ ...dal.Precondition) error {
			r.updates[key.String()] = append(r.updates[key.String()], updates...)
			return nil
		}).AnyTimes()
	return r
}

func (r *friendshipClaimTxRecorder) assertNoMembershipMutations(t *testing.T) {
	t.Helper()
	allowedWrites := map[string]bool{
		InvitesCollection + "/" + testFriendshipInviteID:         true,
		"spaces/" + string(testInvitingSpaceID) + "/ext/linkage": true,
		"spaces/" + string(testClaimerSpaceID) + "/ext/linkage":  true,
	}
	for key := range r.inserted {
		if !allowedWrites[key] {
			t.Errorf("unexpected insert of record: %s", key)
		}
	}
	for key := range r.updates {
		if !allowedWrites[key] {
			t.Errorf("unexpected update of record: %s", key)
		}
	}
	// The claimer must NOT become a member of the inviting space and no user,
	// space or contactus record may be touched at all.
	assert.NotContains(t, r.inserted, dbo4userus.UsersCollection+"/"+testClaimerUserID)
	assert.NotContains(t, r.updates, dbo4userus.UsersCollection+"/"+testClaimerUserID)
	assert.NotContains(t, r.updates, "spaces/"+string(testInvitingSpaceID))
	assert.NotContains(t, r.updates, "spaces/"+string(testClaimerSpaceID))
	assert.NotContains(t, r.updates, "spaces/"+string(testInvitingSpaceID)+"/ext/contactus")
	assert.NotContains(t, r.updates, "spaces/"+string(testClaimerSpaceID)+"/ext/contactus")
}

func newFriendshipClaimRequest(operation InviteClaimOperation, toSpaceID coretypes.SpaceID) ClaimSpaceFriendshipInviteRequest {
	return ClaimSpaceFriendshipInviteRequest{
		ClaimInviteRequest: ClaimInviteRequest{
			InviteRequest: InviteRequest{
				InviteID: testFriendshipInviteID,
				Pin:      "1234",
			},
			Operation: operation,
		},
		ToSpaceID: toSpaceID,
	}
}

func TestClaimSpaceFriendshipInviteTx(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	t.Run("accept_writes_friend_edge_and_never_joins", func(t *testing.T) {
		r := newFriendshipClaimTx(t, newTestFriendshipInviteDbo(), newTestClaimerUserDbo())
		request := newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID)

		invite, err := claimSpaceFriendshipInviteTx(ctx, r.tx, now, testClaimerUserID, request)
		if err != nil {
			t.Fatalf("claimSpaceFriendshipInviteTx() unexpected error: %v", err)
		}

		// The `friend` edge exists between Space X and Space Y, visible from both sides.
		assertFriendEdge := func(spaceID, relatedSpaceID coretypes.SpaceID) {
			t.Helper()
			key := "spaces/" + string(spaceID) + "/ext/linkage"
			rec := r.inserted[key]
			if rec == nil {
				t.Fatalf("expected a linkage record write for %s", key)
			}
			data := rec.Data().(*dbo4linkage.WithRelatedAndIDs)
			relatedItem := dbo4linkage.GetRelatedItemByRef(data.Related, dbo4linkage.ItemRef{
				ExtID:      const4spaceus.ExtensionID,
				Collection: dbo4spaceus.SpacesCollection,
				ItemID:     string(relatedSpaceID) + dbo4linkage.SpaceItemIDSeparator + string(relatedSpaceID),
			}, false)
			if relatedItem == nil {
				t.Fatalf("%s: expected a related item for space %s", key, relatedSpaceID)
			}
			assert.NotNil(t, relatedItem.RolesOfItem[dbo4linkage.RelationshipRoleFriend], "%s: rolesOfItem[friend]", key)
			assert.NotNil(t, relatedItem.RolesToItem[dbo4linkage.RelationshipRoleFriend], "%s: rolesToItem[friend]", key)
		}
		assertFriendEdge(testInvitingSpaceID, testClaimerSpaceID)
		assertFriendEdge(testClaimerSpaceID, testInvitingSpaceID)

		// The invite is claimed...
		assert.Equal(t, dbo4invitus.InviteStatusAccepted, invite.Data.Status)
		assert.Equal(t, testClaimerUserID, invite.Data.ToUserID)
		assert.NotEmpty(t, r.updates[InvitesCollection+"/"+testFriendshipInviteID], "expected invite record update")

		// ...and B did NOT join Space X, and no member of X joined Space Y.
		r.assertNoMembershipMutations(t)
	})

	t.Run("decline_only_updates_invite", func(t *testing.T) {
		r := newFriendshipClaimTx(t, newTestFriendshipInviteDbo(), newTestClaimerUserDbo())
		request := newFriendshipClaimRequest(InviteClaimOperationDecline, "")

		invite, err := claimSpaceFriendshipInviteTx(ctx, r.tx, now, testClaimerUserID, request)
		if err != nil {
			t.Fatalf("claimSpaceFriendshipInviteTx() unexpected error: %v", err)
		}
		assert.Equal(t, dbo4invitus.InviteStatusDeclined, invite.Data.Status)
		assert.Empty(t, r.inserted, "decline must not create any records")
		assert.Len(t, r.updates, 1, "decline must only update the invite record")
		assert.NotEmpty(t, r.updates[InvitesCollection+"/"+testFriendshipInviteID])
		r.assertNoMembershipMutations(t)
	})

	t.Run("errors", func(t *testing.T) {
		personalInvite := newTestFriendshipInviteDbo()
		personalInvite.Type = dbo4invitus.InviteTypePersonal

		acceptedInvite := newTestFriendshipInviteDbo()
		acceptedInvite.Status = dbo4invitus.InviteStatusAccepted

		revokedInvite := newTestFriendshipInviteDbo()
		revokedInvite.Status = dbo4invitus.InviteStatusRevoked

		expiredInvite := newTestFriendshipInviteDbo()
		expiredInvite.Expires = now.Add(-time.Hour)

		userNotInClaimerSpace := newTestClaimerUserDbo()
		delete(userNotInClaimerSpace.Spaces, string(testClaimerSpaceID))
		userNotInClaimerSpace.SpaceIDs = nil

		badPinRequest := newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID)
		badPinRequest.Pin = "0000"

		tests := []struct {
			name    string
			invite  *dbo4invitus.InviteDbo
			user    *dbo4userus.UserDbo
			request ClaimSpaceFriendshipInviteRequest
		}{
			{ // Regression guard: the friendship claim path rejects legacy invite types
				name:    "rejects_personal_invite",
				invite:  personalInvite,
				user:    newTestClaimerUserDbo(),
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			},
			{
				name:    "rejects_wrong_pin",
				invite:  newTestFriendshipInviteDbo(),
				user:    newTestClaimerUserDbo(),
				request: badPinRequest,
			},
			{
				name:    "rejects_already_accepted",
				invite:  acceptedInvite,
				user:    newTestClaimerUserDbo(),
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			},
			{
				name:    "rejects_revoked",
				invite:  revokedInvite,
				user:    newTestClaimerUserDbo(),
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			},
			{
				name:    "rejects_expired",
				invite:  expiredInvite,
				user:    newTestClaimerUserDbo(),
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			},
			{
				name:    "rejects_befriending_own_space",
				invite:  newTestFriendshipInviteDbo(),
				user:    newTestClaimerUserDbo(),
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testInvitingSpaceID),
			},
			{
				name:    "rejects_claimer_not_member_of_accepting_space",
				invite:  newTestFriendshipInviteDbo(),
				user:    userNotInClaimerSpace,
				request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				r := newFriendshipClaimTx(t, tt.invite, tt.user)
				if _, err := claimSpaceFriendshipInviteTx(ctx, r.tx, now, testClaimerUserID, tt.request); err == nil {
					t.Error("claimSpaceFriendshipInviteTx() expected an error")
				}
				assert.Empty(t, r.inserted, "failed claim must not create any records")
				assert.Empty(t, r.updates, "failed claim must not update any records")
			})
		}
	})
}

func TestClaimSpaceFriendshipInviteRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		request ClaimSpaceFriendshipInviteRequest
		wantErr bool
	}{
		{
			name:    "empty",
			request: ClaimSpaceFriendshipInviteRequest{},
			wantErr: true,
		},
		{
			name:    "valid_accept",
			request: newFriendshipClaimRequest(InviteClaimOperationAccept, testClaimerSpaceID),
			wantErr: false,
		},
		{
			name:    "accept_requires_to_space_id",
			request: newFriendshipClaimRequest(InviteClaimOperationAccept, ""),
			wantErr: true,
		},
		{
			name:    "decline_does_not_require_to_space_id",
			request: newFriendshipClaimRequest(InviteClaimOperationDecline, ""),
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.request.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
