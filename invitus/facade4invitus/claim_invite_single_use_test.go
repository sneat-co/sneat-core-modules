package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	sneatcoretesting "github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

func TestValidateClaimable(t *testing.T) {
	now := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	accept, decline := InviteClaimOperationAccept, InviteClaimOperationDecline
	mass := func(mutate func(*dbo4invitus.InviteDbo)) dbo4invitus.InviteDbo {
		v := dbo4invitus.InviteDbo{InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass}, Status: dbo4invitus.InviteStatusPending}
		mutate(&v)
		return v
	}
	personal := func(mutate func(*dbo4invitus.InviteDbo)) dbo4invitus.InviteDbo {
		v := dbo4invitus.InviteDbo{InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal}, Status: dbo4invitus.InviteStatusSent}
		mutate(&v)
		return v
	}
	cases := []struct {
		name   string
		invite dbo4invitus.InviteDbo
		op     InviteClaimOperation
		want   error
	}{
		{"open mass", mass(func(*dbo4invitus.InviteDbo) {}), accept, nil},
		{"revoked", mass(func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked }), accept, ErrInviteIsRevoked},
		{"expired status", mass(func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusExpired }), accept, ErrInviteExpired},
		{"expired time", mass(func(v *dbo4invitus.InviteDbo) { v.Expires = now }), accept, ErrInviteExpired},
		{"not yet expired", mass(func(v *dbo4invitus.InviteDbo) { v.Expires = now.Add(time.Second) }), accept, nil},
		{"limit reached", mass(func(v *dbo4invitus.InviteDbo) {
			v.Limit, v.AcceptedCount, v.AcceptedByUserIDs = 1, 1, []string{"u-other"}
		}), accept, ErrInviteLimitReached},
		{"limit reached, repeat by same user", mass(func(v *dbo4invitus.InviteDbo) {
			v.Limit, v.AcceptedCount, v.AcceptedByUserIDs = 1, 1, []string{"u-1"}
		}), accept, nil},
		{"limit reached, decline", mass(func(v *dbo4invitus.InviteDbo) { v.Limit, v.AcceptedCount = 1, 1 }), decline, nil},
		{"unclaimed personal", personal(func(*dbo4invitus.InviteDbo) {}), accept, nil},
		{"personal claimed by another", personal(func(v *dbo4invitus.InviteDbo) {
			v.Status, v.Claimed, v.ToUserID = dbo4invitus.InviteStatusAccepted, now, "u-other"
		}), accept, ErrInviteClaimedByAnother},
		{"legacy personal claimed, no claimant recorded", personal(func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusDeclined }), accept, ErrInviteClaimedByAnother},
		{"personal repeat by claimant", personal(func(v *dbo4invitus.InviteDbo) {
			v.Status, v.Claimed, v.ToUserID = dbo4invitus.InviteStatusAccepted, now, "u-1"
		}), decline, nil},
	}
	for _, c := range cases {
		err := validateClaimable(c.invite, "u-1", now, c.op)
		if c.want == nil {
			assert.NoError(t, err, c.name)
		} else {
			assert.ErrorIs(t, err, c.want, c.name)
		}
	}
}

// A single-use (Limit=1) mass invite, as CommittedMe uses for a gift voucher,
// is accepted once; a personal invite records its claimant and refuses others.
func TestClaimInvite_SingleUse(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	from := dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}}
	voucher := &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "email", From: from},
		FromUserID: "u-from", Status: dbo4invitus.InviteStatusSent, Pin: "1234", Limit: 1,
		Address: "ann@example.com", TargetType: dbo4invitus.TargetTypeCMVoucher, TargetIDs: []string{"v1", "1"},
		CreatedAt: time.Now(), Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
	}
	personal := &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal, Channel: "email", From: from,
			To: &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "To", Address: "a@b.com", Channel: "email"}}},
		FromUserID: "u-from", Status: dbo4invitus.InviteStatusPending, Pin: "1234", SpaceID: "space1", Roles: []string{"contributor"},
		ToSpaceContactID: "space1:c-to", Address: "a@b.com",
		CreatedAt: time.Now(), Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}},
	}
	spaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Space 1", Status: dbmodels.StatusActive},
		UserIDs:    []string{"u-from"},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: "u-from"},
		},
	}
	spaceDbo.IncreaseVersion(time.Now(), "u-from")
	spaceEntry := dbo4spaceus.NewSpaceEntryWithDbo("space1", spaceDbo)
	require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, spaceEntry.Record); err != nil {
			return err
		}
		if err := tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-voucher"), voucher)); err != nil {
			return err
		}
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-pers"), personal))
	}))
	claim := func(uid, id string) (InviteEntry, error) {
		return svc.ClaimInvite(testUserCtx(uid), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: id, Pin: "1234"}, Operation: InviteClaimOperationAccept,
		})
	}
	res, err := claim("u-ann", "i-voucher")
	require.NoError(t, err)
	assert.Equal(t, 1, res.Data.AcceptedCount)
	_, err = claim("u-ann", "i-voucher")
	assert.NoError(t, err, "repeat by the same user is idempotent")
	_, err = claim("u-eve", "i-voucher")
	assert.ErrorIs(t, err, ErrInviteLimitReached)

	res, err = claim("u-ann", "i-pers")
	require.NoError(t, err)
	assert.Equal(t, "u-ann", res.Data.ToUserID)
	_, err = claim("u-eve", "i-pers")
	assert.ErrorIs(t, err, ErrInviteClaimedByAnother)
}
