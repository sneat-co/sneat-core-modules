package facade4invitus

import (
	"context"
	"net/mail"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	sneatcoretesting "github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Review H1: a product-owned (cm_*) invite can not be minted through the
// public create path, where the caller chooses the target IDs and the PIN;
// only CreateMassInviteWithID (in-process, reserved ID) writes one.
func TestCreateMassInvite_RefusesProductOwnedTargetTypes(t *testing.T) {
	svc := NewService(sneatcoretesting.NewMemoryDB())
	attacker := facade.NewContextWithUserID(context.Background(), "u-attacker")
	for _, targetType := range []string{dbo4invitus.TargetTypeCMVoucher, dbo4invitus.TargetTypeCMGroup, dbo4invitus.TargetTypeCMReferral} {
		inv := spacelessInvite()
		inv.TargetType, inv.TargetIDs, inv.Pin = targetType, []string{"victim", "0"}, "0000"
		_, err := svc.CreateMassInvite(attacker, CreateMassInviteRequest{Invite: inv}, remoteClientInfo)
		assert.ErrorContains(t, err, "owned by its product", targetType)
	}
	id, err := NewMassInviteID()
	require.NoError(t, err)
	inv := spacelessInvite()
	inv.TargetType, inv.TargetIDs = dbo4invitus.TargetTypeCMReferral, []string{"u-attacker"}
	_, err = svc.CreateMassInviteWithID(attacker, id, CreateMassInviteRequest{Invite: inv}, remoteClientInfo)
	assert.NoError(t, err, "the reserved in-process path still mints it")
	assert.False(t, dbo4invitus.IsProductOwnedTargetType("commitment"))
}

// Review M1: on a Limit invite the claimant can not decline after accepting
// (that would free the single slot for a second user); a repeat accept still
// works. Without a Limit, decline-after-accept decrements AcceptedCount.
func TestClaimInvite_DeclineAfterAccept(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	from := dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}}
	seed := func(id string, limit int) {
		inv := &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link", From: from},
			FromUserID: "u-from", Status: dbo4invitus.InviteStatusSent, Pin: "1234", Limit: limit,
			CreatedAt: time.Now(), Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		}
		require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey(id), inv))
		}))
	}
	op := func(id, uid string, o InviteClaimOperation) (InviteEntry, error) {
		return svc.ClaimInvite(testUserCtx(uid), ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: id, Pin: "1234"}, Operation: o})
	}
	seed("i-limited", 1)
	_, err := op("i-limited", "u-ann", InviteClaimOperationAccept)
	require.NoError(t, err)
	_, err = op("i-limited", "u-ann", InviteClaimOperationDecline)
	assert.ErrorIs(t, err, ErrInviteAlreadyAccepted)
	r, err := op("i-limited", "u-ann", InviteClaimOperationAccept)
	require.NoError(t, err)
	assert.Equal(t, []string{"u-ann"}, r.Data.AcceptedByUserIDs)
	assert.Empty(t, r.Data.DeclinedByUserIDs)
	_, err = op("i-limited", "u-bob", InviteClaimOperationAccept)
	assert.ErrorIs(t, err, ErrInviteLimitReached)

	seed("i-open", 0)
	_, err = op("i-open", "u-ann", InviteClaimOperationAccept)
	require.NoError(t, err)
	r, err = op("i-open", "u-ann", InviteClaimOperationDecline)
	require.NoError(t, err)
	assert.Equal(t, 0, r.Data.AcceptedCount)
	assert.Equal(t, 1, r.Data.DeclinedCount)
}

// Review L1: a hostile display name can not add a From address or a header.
func TestInviteEmailFrom_HeaderInjection(t *testing.T) {
	from := InviteEmailFrom("Bob\" <ceo@evil.example>, \"x\r\nBcc: victim@example.com")
	list, err := mail.ParseAddressList(from)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "inviter@sneat.app", list[0].Address)
	assert.NotContains(t, from, "\r")
	assert.NotContains(t, from, "\n")
	assert.Equal(t, `"Bob" <inviter@sneat.app>`, InviteEmailFrom("Bob"))
	subject := InviteEmailSubject(context.Background(), InviteToSend{FromTitle: "Bob\r\nBcc: x", Template: InviteEmailTemplateCMVoucher})
	assert.Equal(t, "Bob  Bcc: x sent you a CommittedMe gift voucher", subject)
}
