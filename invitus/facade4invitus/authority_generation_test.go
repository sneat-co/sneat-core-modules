package facade4invitus

import (
	"context"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contract4contactus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestInvitationBindingWritesFreshAuthorityEpochs(t *testing.T) {
	member := newFakeMemberContact("invitee")
	member.contactBase.MembershipGeneration = "old_membership"
	member.contactBase.BindingGeneration = "old_binding"
	request := &briefs4contactus.ContactBase{MembershipGeneration: "forged_membership", BindingGeneration: "forged_binding"}
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record, _ ...dal.InsertOption) error {
		require.Contains(t, r.Key().String(), "spaces/space1/ext/contactus/authorityEvents/")
		event := r.Data().(*contract4contactus.ContactAuthorityEvent)
		require.Equal(t, contract4contactus.ContactAuthorityTransitionNative, event.TransitionKind,
			"a real binding change is a native authority transition")
		return nil
	})
	tx.EXPECT().Update(gomock.Any(), member.Key(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *record.Key, updates []update.Update, _ ...dal.Precondition) error {
		require.Len(t, member.contactBase.MembershipGeneration, 32)
		require.Len(t, member.contactBase.BindingGeneration, 32)
		require.Contains(t, updates, update.ByFieldName("membershipGeneration", member.contactBase.MembershipGeneration))
		require.Contains(t, updates, update.ByFieldName("bindingGeneration", member.contactBase.BindingGeneration))
		require.NotEqual(t, request.MembershipGeneration, member.contactBase.MembershipGeneration)
		require.NotEqual(t, request.BindingGeneration, member.contactBase.BindingGeneration)
		return nil
	})
	require.NoError(t, updateMemberRecord(context.Background(), tx, "space1", "invitee_uid", member, request, &briefs4contactus.ContactBase{}))
}

func TestUnchangedInvitationBindingPreservesAuthorityEpochs(t *testing.T) {
	member := newFakeMemberContact("invitee")
	member.contactBase.UserID = "existing_uid"
	member.contactBase.Roles = []string{"member"}
	member.contactBase.MembershipGeneration = "current_membership"
	member.contactBase.BindingGeneration = "current_binding"
	request := &briefs4contactus.ContactBase{MembershipGeneration: "forged", BindingGeneration: "forged"}
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Update(gomock.Any(), member.Key(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *record.Key, updates []update.Update, _ ...dal.Precondition) error {
		for _, u := range updates {
			require.NotEqual(t, "membershipGeneration", u.FieldName())
			require.NotEqual(t, "bindingGeneration", u.FieldName())
		}
		return nil
	})
	require.NoError(t, updateMemberRecord(context.Background(), tx, "space1", "existing_uid", member, request, &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Roles: []string{"member", "contributor"}}}))
	require.Equal(t, "current_membership", member.contactBase.MembershipGeneration)
	require.Equal(t, "current_binding", member.contactBase.BindingGeneration)
}

func TestNativeInviteMissingBriefRepairAdvancesEpochs(t *testing.T) {
	const spaceID = coretypes.SpaceID("space")
	space := &dbo4spaceus.SpaceDbo{}
	space.UserIDs = []string{"uid"}
	user := &dbo4userus.UserDbo{}
	user.SpaceIDs = []string{"space"}
	member := newFakeMemberContact("contact")
	member.contactBase.UserID = "uid"
	member.contactBase.Roles = []string{"member"}
	member.contactBase.MembershipGeneration = "old_generation"
	member.contactBase.BindingGeneration = "old_binding"
	repairs := inviteRepairsMembership(space, user, spaceID, "uid", "contact")
	require.True(t, repairs, "ID arrays must not conceal a missing reciprocal user brief")
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r record.Record, _ ...dal.InsertOption) error {
		require.Contains(t, r.Key().String(), "/authorityEvents/")
		event := r.Data().(*contract4contactus.ContactAuthorityEvent)
		require.Equal(t, contract4contactus.ContactAuthorityTransitionMetadataRepair, event.TransitionKind,
			"an index/root repair with unchanged scalar facts is metadata, not a native transition")
		return nil
	})
	tx.EXPECT().Update(gomock.Any(), member.Key(), gomock.Any()).Return(nil)
	require.NoError(t, updateMemberRecord(context.Background(), tx, "space1", "uid", member, member.contactBase, &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Roles: []string{"member"}}}, repairs))
	require.NotEqual(t, "old_generation", member.contactBase.MembershipGeneration)
	require.NotEqual(t, "old_binding", member.contactBase.BindingGeneration)
	user.Spaces = map[string]*dbo4userus.UserSpaceBrief{"space": {UserContactID: "contact"}}
	require.False(t, inviteRepairsMembership(space, user, spaceID, "uid", "contact"))
	user.Spaces["space"].UserContactID = "other"
	require.True(t, inviteRepairsMembership(space, user, spaceID, "uid", "contact"))
}
