package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// qnaStageGuestRequest is the envelope QnAStage mints: a spaceless,
// single-use mass link invite naming [spaceID, showID, inviterUserID].
func qnaStageGuestRequest(inviterUID string) CreateMassInviteRequest {
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "link"
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "abcdefghjk"
	invite.Limit = 1
	invite.TargetType = dbo4invitus.TargetTypeQnAStageGuest
	invite.TargetIDs = []string{"space1", "show1", inviterUID}
	invite.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: inviterUID, Title: "Host"}}
	return CreateMassInviteRequest{Invite: invite}
}

func TestQnAStageGuestInvite_CreateAndClaim(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	host := testUserCtx("u-host")

	_, err := svc.CreateMassInvite(host, qnaStageGuestRequest("u-host"), remoteClientInfo)
	assert.ErrorContains(t, err, "owned by its product", "the public create route refuses qnastage_guest")

	id, err := NewMassInviteID()
	require.NoError(t, err)
	created, err := svc.CreateMassInviteWithID(host, id, qnaStageGuestRequest("u-host"), remoteClientInfo)
	require.NoError(t, err)
	assert.Equal(t, id, created.Invite.ID)
	assert.Empty(t, created.Invite.Data.SpaceID)

	// Another user can not mint one naming the host as inviter: the server
	// overwrites fromUserID, so TargetIDs[2] no longer matches it.
	otherID, err := NewMassInviteID()
	require.NoError(t, err)
	_, err = svc.CreateMassInviteWithID(testUserCtx("u-eve"), otherID, qnaStageGuestRequest("u-host"), remoteClientInfo)
	assert.ErrorContains(t, err, "inviter must be the invite's creator")

	claim := func(uid string) (InviteEntry, error) {
		return svc.ClaimInvite(testUserCtx(uid), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: id, Pin: "abcdefghjk"}, Operation: InviteClaimOperationAccept,
		})
	}
	res, err := claim("u-guest")
	require.NoError(t, err)
	assert.Equal(t, []string{"u-guest"}, res.Data.AcceptedByUserIDs)
	_, err = claim("u-guest")
	assert.NoError(t, err, "repeat by the same guest is idempotent")
	_, err = claim("u-eve")
	assert.ErrorIs(t, err, ErrInviteLimitReached, "Limit 1: a second user can not claim it")
}

func TestListInvitesByTargetID(t *testing.T) {
	_, err := ListInvitesByTargetID(testCtxWithDBErr(), dbo4invitus.TargetTypeQnAStageGuest, "show1", 10)
	assert.Error(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)
	for _, c := range []struct {
		targetType, targetID string
		limit                int
	}{
		{"", "show1", 10},
		{dbo4invitus.TargetTypeQnAStageGuest, "", 10},
		{dbo4invitus.TargetTypeQnAStageGuest, "show1", 0},
		{dbo4invitus.TargetTypeQnAStageGuest, "show1", 101},
	} {
		_, err = ListInvitesByTargetID(ctx, c.targetType, c.targetID, c.limit)
		assert.Error(t, err, c)
	}

	seed := func(id, targetType string, targetIDs []string) {
		inv := &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link",
				From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-host"}}},
			FromUserID: "u-host", Status: dbo4invitus.InviteStatusPending, Pin: "1234", Limit: 1,
			TargetType: targetType, TargetIDs: targetIDs,
			CreatedAt: time.Now(), Created: dbmodels.CreatedInfo{Client: remoteClientInfo()},
		}
		require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey(id), inv))
		}))
	}
	seed("i-guest-1", dbo4invitus.TargetTypeQnAStageGuest, []string{"space1", "show1", "u-host"})
	seed("i-guest-2", dbo4invitus.TargetTypeQnAStageGuest, []string{"space1", "show1", "u-host"})
	seed("i-other-show", dbo4invitus.TargetTypeQnAStageGuest, []string{"space1", "show2", "u-host"})
	seed("i-other-type", "commitment", []string{"show1"})

	got, err := ListInvitesByTargetID(ctx, dbo4invitus.TargetTypeQnAStageGuest, "show1", 10)
	require.NoError(t, err)
	ids := make([]string, 0, len(got))
	for _, invite := range got {
		ids = append(ids, invite.ID)
		assert.Equal(t, "show1", invite.Data.TargetIDs[1])
	}
	assert.ElementsMatch(t, []string{"i-guest-1", "i-guest-2"}, ids)

	got, err = ListInvitesByTargetID(ctx, dbo4invitus.TargetTypeQnAStageGuest, "no-such-show", 10)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// queryErrDB fails every query.
type queryErrDB struct{ dal.DB }

func (queryErrDB) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return nil, errors.New("query failed")
}

func TestListInvitesByTargetID_QueryError(t *testing.T) {
	db := queryErrDB{DB: sneatcoretesting.NewMemoryDB()}
	_, err := NewService(db).ListInvitesByTargetID(context.Background(), dbo4invitus.TargetTypeQnAStageGuest, "show1", 5)
	assert.ErrorContains(t, err, "query failed")
}

// The guest's "no" is final: the host sees it and invites again when needed.
func TestQnAStageGuestInvite_DeclineIsFinal(t *testing.T) {
	svc := NewService(sneatcoretesting.NewMemoryDB())
	claim := func(id, uid string, operation InviteClaimOperation) error {
		_, err := svc.ClaimInvite(testUserCtx(uid), ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: id, Pin: "abcdefghjk"}, Operation: operation})
		return err
	}
	for name, tc := range map[string]struct {
		request CreateMassInviteRequest
		want    error
	}{
		"a guest": {qnaStageGuestRequest("u-host"), ErrInviteIsDeclined},
		"any other claim": {func() CreateMassInviteRequest {
			r := qnaStageGuestRequest("u-host")
			r.Invite.TargetType, r.Invite.TargetIDs = "", nil
			return r
		}(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := NewMassInviteID()
			require.NoError(t, err)
			_, err = svc.CreateMassInviteWithID(testUserCtx("u-host"), id, tc.request, remoteClientInfo)
			require.NoError(t, err)
			require.NoError(t, claim(id, "u-guest", InviteClaimOperationDecline))
			require.NoError(t, claim(id, "u-guest", InviteClaimOperationDecline), "a repeated decline")
			assert.ErrorIs(t, claim(id, "u-guest", InviteClaimOperationAccept), tc.want)
			if tc.want != nil {
				assert.ErrorIs(t, claim(id, "u-other", InviteClaimOperationAccept), tc.want)
			}
		})
	}
}
