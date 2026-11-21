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

// Only the product writes the status of its PIN-less invites (a referral
// code, a discount voucher or code, a free-show code): a generic status
// change would, say, close a free-show code before AskStage claims it. Any
// other invite's status changes as before.
func TestSetInviteStatus_RefusesProductClaimedInvites(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	put := func(id, targetType string) {
		require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			// Stored as fields: the generic path must refuse whatever the body.
			return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey(id), map[string]any{
				"type": string(dbo4invitus.InviteTypeMass), "status": string(dbo4invitus.InviteStatusPending),
				"targetType": targetType, "pin": "1234", "createdAt": time.Now(),
			}))
		}))
	}
	for id, targetType := range map[string]string{
		"FREECODE22": dbo4invitus.TargetTypeAskStageFreeShows,
		"ASK7QX2P":   dbo4invitus.TargetTypeAskStageDiscountCode,
		"VOUCHER222": dbo4invitus.TargetTypeAskStageVoucher,
		"mi_ref":     dbo4invitus.TargetTypeReferral,
	} {
		put(id, targetType)
		_, err := svc.SetInviteStatus(context.Background(), id, "", dbo4invitus.InviteStatusRevoked)
		require.Error(t, err, targetType)
		assert.True(t, errors.Is(err, facade.ErrBadRequest), "%s: %v", targetType, err)
		var stored dbo4invitus.InviteDbo
		require.NoError(t, memDB.Get(context.Background(), dalrecord.NewRecordWithData(NewInviteKey(id), &stored)))
		assert.Equal(t, dbo4invitus.InviteStatusPending, stored.Status, "%s: unchanged", targetType)
	}

	from := dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}}
	require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-cm"), &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "email", From: from},
			FromUserID: "u-from", Status: dbo4invitus.InviteStatusPending, Pin: "1234", Limit: 1,
			Address: "ann@example.com", TargetType: dbo4invitus.TargetTypeCMVoucher, TargetIDs: []string{"v1", "1"},
			CreatedAt: time.Now(), Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		}))
	}))
	invite, err := svc.SetInviteStatus(context.Background(), "i-cm", dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent)
	require.NoError(t, err, "a product's own generic invite still moves")
	assert.Equal(t, dbo4invitus.InviteStatusSent, invite.Data.Status)
}
