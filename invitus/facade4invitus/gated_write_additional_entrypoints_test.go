// Copyright 2026 Sneat.app

package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func seedTestUser(t *testing.T, db dal.DB, userID string) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Test", LastName: "User"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}))
}

func seedTestSpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, inviteGate string, userIDs []string) {
	t.Helper()
	spaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: string(spaceID), Status: dbmodels.StatusActive},
		UserIDs:    userIDs,
		InviteGate: inviteGate,
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: userIDs[0]},
		},
	}
	spaceDbo.IncreaseVersion(time.Now(), userIDs[0])
	spaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, spaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, spaceEntry.Record)
	}))
}

func newTestPersonalInvite(senderUID string, spaceID coretypes.SpaceID, gate string, status dbo4invitus.InviteStatus) *dbo4invitus.InviteDbo {
	from := dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: senderUID, Title: "Sender"}}
	to := &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "Recipient", Address: "user@example.com", Channel: "email"}}
	return &dbo4invitus.InviteDbo{
		Pin:              "1234",
		SpaceID:          spaceID,
		Gate:             gate,
		Status:           status,
		FromUserID:       senderUID,
		Address:          "user@example.com",
		Roles:            []string{"contributor"},
		ToSpaceContactID: string(spaceID) + ":c-to",
		CreatedAt:        time.Now(),
		Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    from,
			To:      to,
		},
	}
}

func newTestMassInvite(senderUID string, spaceID coretypes.SpaceID, gate string, status dbo4invitus.InviteStatus) *dbo4invitus.InviteDbo {
	from := dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: senderUID, Title: "Sender"}}
	return &dbo4invitus.InviteDbo{
		Pin:        "1234",
		SpaceID:    spaceID,
		Gate:       gate,
		Status:     status,
		FromUserID: senderUID,
		Roles:      []string{"contributor"},
		Limit:      10,
		TargetType: dbo4invitus.TargetTypeCMVoucher,
		TargetIDs:  []string{"v1"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From:    from,
		},
	}
}

func TestSetInviteStatus_GatedWritePolicy(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	svc := NewService(db)
	senderUID := "usrsender1"
	seedTestUser(t, db, senderUID)

	gate := "test.invitestatus.gate"
	spaceID := coretypes.SpaceID("spacesetstatus1")
	seedTestSpace(t, db, spaceID, gate, []string{senderUID})

	// Register process denial for SetInviteStatus
	var observedAction string
	var observedPayload any
	var observedTx dal.ReadSession
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(gate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			observedAction = params.Action
			observedPayload = params.Payload
			observedTx = tx
			if params.Action == contract4spaceus.WriteActionSetInviteStatus {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))

	// 1. Stamped invite on gated space with process denial -> refuses, raw status + inlineMessageID unchanged
	inviteID := "inv-stamped-1"
	inviteDbo := newTestPersonalInvite(senderUID, spaceID, gate, dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(inviteID), inviteDbo))
	}))

	ctxWithUser := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), senderUID)

	// Call Service method alias
	_, err := svc.SetInviteStatus(ctxWithUser, inviteID, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("msg-123"))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	assert.Equal(t, contract4spaceus.WriteActionSetInviteStatus, observedAction)
	assert.NotNil(t, observedTx, "authorizer must observe the active transaction")
	payload, ok := observedPayload.(SetInviteStatusPayload)
	require.True(t, ok)
	assert.Equal(t, inviteID, payload.InviteID)
	assert.Equal(t, dbo4invitus.InviteStatusPending, payload.CurrentStatus)
	assert.Equal(t, dbo4invitus.InviteStatusSent, payload.NewStatus)
	assert.Equal(t, "msg-123", payload.InlineMessageID)

	// Read back invite: verify status and inlineMessageID remain unchanged in DB
	reloadedInvite := NewInviteEntry(inviteID)
	require.NoError(t, db.Get(ctxWithUser, reloadedInvite.Record))
	assert.Equal(t, dbo4invitus.InviteStatusPending, reloadedInvite.Data.Status, "raw status must not change on denial")
	assert.Empty(t, reloadedInvite.Data.InlineMessageID, "inlineMessageID must not change on denial")

	// Call public function wrapper alias with blank stamped gate + current gated owner
	inviteID2 := "inv-blankgate-1"
	inviteDbo2 := newTestPersonalInvite(senderUID, spaceID, "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(inviteID2), inviteDbo2))
	}))

	_, err = SetInviteStatus(ctxWithUser, inviteID2, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("msg-456"))
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied, "effective gate from current Space must enforce denial")

	reloadedInvite2 := NewInviteEntry(inviteID2)
	require.NoError(t, db.Get(ctxWithUser, reloadedInvite2.Record))
	assert.Equal(t, dbo4invitus.InviteStatusPending, reloadedInvite2.Data.Status)
	assert.Empty(t, reloadedInvite2.Data.InlineMessageID)

	// 2. Missing owning space fails closed without writes
	missingSpaceInviteID := "inv-missingspace-1"
	missingSpaceInviteDbo := newTestPersonalInvite(senderUID, "nonexistent_space_404", "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(missingSpaceInviteID), missingSpaceInviteDbo))
	}))
	_, err = SetInviteStatus(ctxWithUser, missingSpaceInviteID, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent)
	require.Error(t, err)
	assert.True(t, dalrecord.IsNotFound(err), "missing owning space must fail with not found")

	// 3. Ordinary ungated space succeeds
	ungatedSpaceID := coretypes.SpaceID("spaceungated1")
	seedTestSpace(t, db, ungatedSpaceID, "", []string{senderUID})
	ungatedInviteID := "inv-ungated-1"
	ungatedInviteDbo := newTestPersonalInvite(senderUID, ungatedSpaceID, "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(ungatedInviteID), ungatedInviteDbo))
	}))
	res, err := SetInviteStatus(ctxWithUser, ungatedInviteID, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("msg-ok"))
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusSent, res.Data.Status)
	assert.Equal(t, "msg-ok", res.Data.InlineMessageID)

	// 4. Genuinely spaceless invite succeeds
	spacelessInviteID := "inv-spaceless-1"
	spacelessInviteDbo := newTestMassInvite(senderUID, "", "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(spacelessInviteID), spacelessInviteDbo))
	}))
	resSpaceless, err := SetInviteStatus(ctxWithUser, spacelessInviteID, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusSent, resSpaceless.Data.Status)

	// 5. Gate mismatch between stamped invite and current space gate refuses with ErrForbidden
	mismatchInviteID := "inv-mismatch-status"
	mismatchDbo := newTestPersonalInvite(senderUID, spaceID, "other.stamped.gate", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(mismatchInviteID), mismatchDbo))
	}))
	_, err = SetInviteStatus(ctxWithUser, mismatchInviteID, dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent)
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
}

func TestClaimInvite_GatedWritePolicy(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	svc := NewService(db)
	senderUID := "usrsender2"
	claimerUID := "usrclaimer2"
	seedTestUser(t, db, senderUID)
	seedTestUser(t, db, claimerUID)

	gate := "test.claiminvite.gate"
	spaceID := coretypes.SpaceID("spaceclaimgated1")
	seedTestSpace(t, db, spaceID, gate, []string{senderUID})

	// 1. Pre-gating personal invite (empty Gate, non-empty SpaceID) when space is now gated -> refuses!
	personalInviteID := "inv-pregate-pers"
	persInviteDbo := newTestPersonalInvite(senderUID, spaceID, "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(personalInviteID), persInviteDbo))
	}))

	claimerCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), claimerUID)

	// Attempt accept -> refused because generic claim owns NO product gate
	_, err := svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: personalInviteID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gated")

	// Read back: status and claimant remain unchanged
	reloadedPers := NewInviteEntry(personalInviteID)
	require.NoError(t, db.Get(claimerCtx, reloadedPers.Record))
	assert.Equal(t, dbo4invitus.InviteStatusPending, reloadedPers.Data.Status)
	assert.Empty(t, reloadedPers.Data.ToUserID)

	// Attempt decline -> also refused
	_, err = svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: personalInviteID, Pin: "1234"},
		Operation:     InviteClaimOperationDecline,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gated")

	// 2. Pre-gating mass invite (empty Gate, non-empty SpaceID) when space is now gated -> refuses!
	massInviteID := "inv-pregate-mass"
	massInviteDbo := newTestMassInvite(senderUID, spaceID, "", dbo4invitus.InviteStatusSending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(massInviteID), massInviteDbo))
	}))

	_, err = svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: massInviteID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gated")

	reloadedMass := NewInviteEntry(massInviteID)
	require.NoError(t, db.Get(claimerCtx, reloadedMass.Record))
	assert.Equal(t, dbo4invitus.InviteStatusSending, reloadedMass.Data.Status)
	assert.Equal(t, 0, reloadedMass.Data.AcceptedCount)
	assert.Empty(t, reloadedMass.Data.AcceptedByUserIDs)

	// 3. Missing owner space fails closed without writes
	missingSpaceInvID := "inv-claim-missingspace"
	missingSpaceInvDbo := newTestPersonalInvite(senderUID, "nonexistent_space_claim_404", "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(missingSpaceInvID), missingSpaceInvDbo))
	}))

	_, err = svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: missingSpaceInvID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.Error(t, err)
	assert.True(t, dalrecord.IsNotFound(err))

	// 4. Ordinary current space (ungated) succeeds
	ungatedSpaceID := coretypes.SpaceID("spaceclaimungated1")
	seedTestSpace(t, db, ungatedSpaceID, "", []string{senderUID})
	ungatedPersID := "inv-claim-ungated-pers"
	ungatedPersDbo := newTestPersonalInvite(senderUID, ungatedSpaceID, "", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(ungatedPersID), ungatedPersDbo))
	}))

	claimRes, err := svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: ungatedPersID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, claimRes.Data.Status)
	assert.Equal(t, claimerUID, claimRes.Data.ToUserID)

	// 5. Genuinely spaceless legacy invite succeeds
	spacelessInvID := "inv-claim-spaceless"
	spacelessInvDbo := newTestMassInvite(senderUID, "", "", dbo4invitus.InviteStatusSent)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(spacelessInvID), spacelessInvDbo))
	}))

	spacelessRes, err := svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: spacelessInvID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, spacelessRes.Data.AcceptedCount)
	assert.Contains(t, spacelessRes.Data.AcceptedByUserIDs, claimerUID)

	// 6. Gate mismatch between stamped invite and current space gate refuses
	mismatchClaimID := "inv-mismatch-claim"
	mismatchClaimDbo := newTestPersonalInvite(senderUID, spaceID, "other.stamped.gate", dbo4invitus.InviteStatusPending)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(NewInviteKey(mismatchClaimID), mismatchClaimDbo))
	}))
	_, err = svc.ClaimInvite(claimerCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: mismatchClaimID, Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
}
