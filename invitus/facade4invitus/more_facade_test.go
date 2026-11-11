package facade4invitus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

type mockEmailsClient struct {
	sendFunc func(ctx context.Context, email emails.Email) (emails.Sent, error)
}

func (m mockEmailsClient) Send(ctx context.Context, email emails.Email) (emails.Sent, error) {
	if m.sendFunc != nil {
		return m.sendFunc(ctx, email)
	}
	return nil, nil
}

type mockSent struct {
	id string
}

func (m mockSent) MessageID() string {
	return m.id
}

type dummyUser struct {
	id string
}

func (u dummyUser) GetUserID() string { return u.id }

func testUserCtx(uid string) facade.ContextWithUser {
	return facade.NewContextWithUser(context.Background(), dummyUser{id: uid})
}

func testCtxWithDBErr() context.Context {
	return facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated db provider err")
	})
}

func testUserCtxWithDBErr(uid string) facade.ContextWithUser {
	return facade.NewContextWithUser(testCtxWithDBErr(), dummyUser{id: uid})
}

func TestContactusAccess_ContactRequest_Validate(t *testing.T) {
	req := ContactRequest{}
	assert.Error(t, req.Validate()) // missing SpaceRequest

	req.SpaceID = "space1"
	assert.Error(t, req.Validate()) // missing ContactID

	req.ContactID = "   "
	assert.Error(t, req.Validate())

	req.ContactID = "c-1"
	assert.NoError(t, req.Validate())
}

func TestGrantableMemberRole_UnspecifiedRole(t *testing.T) {
	assert.NoError(t, ValidateGrantableSpaceMemberRole([]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember}, ""))
}

func TestInviteRequest_Validate(t *testing.T) {
	req := &InviteRequest{}
	assert.Error(t, req.Validate())

	req.InviteID = "inv-1"
	assert.Error(t, req.Validate())

	req.Pin = "1234"
	assert.NoError(t, req.Validate())
}

func TestSendInvite_IsInProd(t *testing.T) {
	t.Setenv("K_SERVICE", "service-test")

	invite := InviteToSend{
		InviteID:    "inv-1",
		FromTitle:   "Inviter",
		FromAddress: "inviter@test.com",
		SpaceTitle:  "Space 1",
		SpaceType:   "family",
		Pin:         "1234",
		Locale:      "en",
	}

	html, err := RenderInviteEmail(context.Background(), invite)
	assert.NoError(t, err)
	assert.Contains(t, html, "sneat.app/pwa")

	smsBody := inviteJoinURL(invite)
	assert.Contains(t, smsBody, "sneat.app/pwa")

	smsText := InviteSmsText(context.Background(), invite)
	assert.Contains(t, smsText, "sneat.app/pwa")
}

func TestService_OptionsAndPanics(t *testing.T) {
	assert.Panics(t, func() {
		WithContactusAccess(nil)
	})
	assert.Panics(t, func() {
		WithSendInviteEmail(nil)
	})
	assert.Panics(t, func() {
		WithSendInviteSMS(nil)
	})
	assert.Panics(t, func() {
		NewService(nil)
	})
	memDB := sneatcoretesting.NewMemoryDB()
	assert.Panics(t, func() {
		NewService(memDB, nil)
	})

	svc := NewService(memDB,
		WithContactusAccess(fakeContactusAccess{}),
		WithSendInviteEmail(func(ctx context.Context, invite InviteToSend) (string, error) { return "e1", nil }),
		WithSendInviteSMS(func(ctx context.Context, invite InviteToSend) (string, error) { return "s1", nil }),
	)
	assert.NotNil(t, svc)

	// serviceFromContext with DB error
	ctxErr := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("db error")
	})
	_, err := serviceFromContext(ctxErr)
	assert.Error(t, err)

	// serviceFromContext with DB
	ctxWithDB := facade.WithSneatDB(context.Background(), memDB)
	svc2, err := serviceFromContext(ctxWithDB)
	assert.NoError(t, err)
	assert.NotNil(t, svc2)

	// s.context
	uCtx := testUserCtx("u-1")
	uCtx2 := svc.context(uCtx)
	assert.Equal(t, "u-1", uCtx2.User().GetUserID())
}

func TestSendInviteEmail_And_DefaultSendInviteEmail(t *testing.T) {
	// defaultSendInviteEmail with empty ToAddress
	_, err := defaultSendInviteEmail(context.Background(), InviteToSend{})
	assert.Error(t, err)

	// emails.Send error
	emails.Init(mockEmailsClient{
		sendFunc: func(ctx context.Context, email emails.Email) (emails.Sent, error) {
			return nil, errors.New("smtp down")
		},
	})
	toSend := InviteToSend{
		ToAddress:   "recipient@test.com",
		FromTitle:   "Inviter",
		FromAddress: "inviter@test.com",
		SpaceTitle:  "Space 1",
		SpaceType:   "family",
		Pin:         "1234",
	}
	_, err = defaultSendInviteEmail(context.Background(), toSend)
	assert.Error(t, err)

	// emails.Send success
	emails.Init(mockEmailsClient{
		sendFunc: func(ctx context.Context, email emails.Email) (emails.Sent, error) {
			return mockSent{id: "msg-123"}, nil
		},
	})
	msgID, err := defaultSendInviteEmail(context.Background(), toSend)
	assert.NoError(t, err)
	assert.Equal(t, "msg-123", msgID)

	// sendInviteEmail wrapper
	inv := NewInviteEntryWithDbo("i-1", &dbo4invitus.InviteDbo{
		Pin: "1234",
		InviteBase: dbo4invitus.InviteBase{
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{Title: "From"},
			},
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{Title: "To", Address: "recipient@test.com"},
			},
		},
	})
	msgID2, err := sendInviteEmail(context.Background(), inv)
	assert.NoError(t, err)
	assert.Equal(t, "msg-123", msgID2)

	// sendInviteSms wrapper
	prevSms := SendInviteSms
	defer func() { SendInviteSms = prevSms }()
	SendInviteSms = func(ctx context.Context, invite InviteToSend) (string, error) {
		return "sms-123", nil
	}
	msgID3, err := sendInviteSms(context.Background(), inv)
	assert.NoError(t, err)
	assert.Equal(t, "sms-123", msgID3)
}

func TestSetInviteStatus(t *testing.T) {
	// WithInlineMessageID
	f := new(inviteFields)
	WithInlineMessageID("inline-1")(f)
	assert.Equal(t, "inline-1", f.inlineMessageID)

	// SetInviteStatus without DB in ctx
	_, err := SetInviteStatus(testCtxWithDBErr(), "i-1", "", dbo4invitus.InviteStatusSent)
	assert.Error(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)

	// Invite not found in DB
	_, err = SetInviteStatus(ctx, "nonexistent", "", dbo4invitus.InviteStatusSent)
	assert.Error(t, err)

	// Seed space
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
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceEntry.Record)
	}))

	// Seed invite
	inv := dbo4invitus.InviteDbo{
		Pin:     "1234",
		SpaceID: "space1",
		Status:  dbo4invitus.InviteStatusPending,
		Address: "a@b.com",
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-1", Title: "From"},
			},
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{Title: "To", Address: "a@b.com", ContactID: "c-to", Channel: "email"},
			},
		},
		ToSpaceContactID: "space1:c-to",
		FromUserID:       "u-1",
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		Roles:     []string{"contributor"},
		CreatedAt: time.Now(),
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-1"), &inv))
	}))

	// currentStatus mismatch
	_, err = SetInviteStatus(ctx, "i-1", dbo4invitus.InviteStatusSending, dbo4invitus.InviteStatusSent)
	assert.Error(t, err)

	// newStatus == currentStatus (no-op)
	res, err := SetInviteStatus(ctx, "i-1", dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusPending)
	assert.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusPending, res.Data.Status)

	// In transition to Sent: if current status is neither Pending nor Sending (e.g. Accepted)
	invAccepted := inv
	invAccepted.Status = dbo4invitus.InviteStatusAccepted
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-acc"), &invAccepted))
	}))
	_, err = SetInviteStatus(ctx, "i-acc", "", dbo4invitus.InviteStatusSent)
	assert.Error(t, err)

	// Validation error on invite.Data (e.g. invalid status)
	_, err = SetInviteStatus(ctx, "i-1", dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatus("invalid_status"))
	assert.Error(t, err)

	// Successful update with inlineMessageID
	res, err = SetInviteStatus(ctx, "i-1", dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSent, WithInlineMessageID("msg-101"))
	assert.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusSent, res.Data.Status)
	assert.Equal(t, "msg-101", res.Data.InlineMessageID)
}

func TestUpdateInviteStatus_Branches(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	now := time.Now()

	makeInvite := func(status dbo4invitus.InviteStatus, claimed time.Time, expires time.Time) InviteEntry {
		return NewInviteEntryWithDbo("i-1", &dbo4invitus.InviteDbo{
			Pin:              "1234",
			SpaceID:          "space1",
			Status:           status,
			Claimed:          claimed,
			Expires:          expires,
			Address:          "a@b.com",
			ToSpaceContactID: "space1:c-to",
			FromUserID:       "u-from",
			Created: dbmodels.CreatedInfo{
				Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
			},
			Roles:     []string{"contributor"},
			CreatedAt: now,
			InviteBase: dbo4invitus.InviteBase{
				Type:    dbo4invitus.InviteTypePersonal,
				Channel: "email",
				From: dbo4invitus.InviteFrom{
					InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
				},
				To: &dbo4invitus.InviteTo{
					InviteContact: dbo4invitus.InviteContact{Title: "To", Address: "a@b.com", UserID: "u-old", ContactID: "c-to", Channel: "email"},
				},
			},
		})
	}

	// 1. Claimed invite moved to sending/pending
	invClaimed := makeInvite(dbo4invitus.InviteStatusAccepted, now, time.Time{})
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invClaimed, dbo4invitus.InviteStatusSending))
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invClaimed, dbo4invitus.InviteStatusPending))

	// 2. Expired invite
	invExpired := makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, now.Add(-time.Hour))
	assert.ErrorIs(t, updateInviteStatus(context.Background(), tx, "u-1", now, invExpired, dbo4invitus.InviteStatusAccepted), ErrInviteExpired)

	// 3. Move to Pending refused
	invSending := makeInvite(dbo4invitus.InviteStatusSending, time.Time{}, time.Time{})
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invSending, dbo4invitus.InviteStatusPending))

	// 4. Move to Sending when current != Pending
	invSent := makeInvite(dbo4invitus.InviteStatusSent, time.Time{}, time.Time{})
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invSent, dbo4invitus.InviteStatusSending))

	// Move to Sending when current == Pending
	invPendingFresh := makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, time.Time{})
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
	assert.NoError(t, updateInviteStatus(context.Background(), tx, "u-1", now, invPendingFresh, dbo4invitus.InviteStatusSending))

	// 5. Move to Sent when current not Pending/Sending
	invAccepted := makeInvite(dbo4invitus.InviteStatusAccepted, time.Time{}, time.Time{})
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invAccepted, dbo4invitus.InviteStatusSent))

	// 6. Move to Accepted when current is Revoked -> ErrInviteIsRevoked
	invRevoked := makeInvite(dbo4invitus.InviteStatusRevoked, time.Time{}, time.Time{})
	assert.ErrorIs(t, updateInviteStatus(context.Background(), tx, "u-1", now, invRevoked, dbo4invitus.InviteStatusAccepted), ErrInviteIsRevoked)

	// 7. Move to Accepted when current is Accepted -> ErrInviteAlreadyAccepted
	assert.ErrorIs(t, updateInviteStatus(context.Background(), tx, "u-1", now, invAccepted, dbo4invitus.InviteStatusAccepted), ErrInviteAlreadyAccepted)

	// 8. Move to Declined when current is Revoked -> ErrInviteIsRevoked
	assert.ErrorIs(t, updateInviteStatus(context.Background(), tx, "u-1", now, invRevoked, dbo4invitus.InviteStatusDeclined), ErrInviteIsRevoked)

	// 9. Move to Declined when current is Declined -> nil
	invDeclined := makeInvite(dbo4invitus.InviteStatusDeclined, time.Time{}, time.Time{})
	assert.NoError(t, updateInviteStatus(context.Background(), tx, "u-1", now, invDeclined, dbo4invitus.InviteStatusDeclined))

	// 10. Move to Expired:
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invAccepted, dbo4invitus.InviteStatusExpired))
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invDeclined, dbo4invitus.InviteStatusExpired))
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invRevoked, dbo4invitus.InviteStatusExpired))
	invPendingFresh = makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, time.Time{})
	assert.NoError(t, updateInviteStatus(context.Background(), tx, "u-1", now, invPendingFresh, dbo4invitus.InviteStatusExpired))

	// 11. Repair fromUserID when FromUserID is empty and From.UserID is not empty
	invRepair := makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, time.Time{})
	invRepair.Data.FromUserID = ""
	invRepair.Data.From.UserID = "u-inviter"
	tx.EXPECT().Update(gomock.Any(), invRepair.Key, gomock.Any()).Return(nil)
	assert.NoError(t, updateInviteStatus(context.Background(), tx, "u-claimer", now, invRepair, dbo4invitus.InviteStatusAccepted))
	assert.Equal(t, "u-inviter", invRepair.Data.FromUserID)
	assert.Equal(t, "u-claimer", invRepair.Data.To.UserID)

	// 12. Validate error
	invInvalid := makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, time.Time{})
	invInvalid.Data.Pin = ""
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invInvalid, dbo4invitus.InviteStatusAccepted))

	// 13. tx.Update error
	invValid := makeInvite(dbo4invitus.InviteStatusPending, time.Time{}, time.Time{})
	tx.EXPECT().Update(gomock.Any(), invValid.Key, gomock.Any()).Return(errors.New("tx update err"))
	assert.Error(t, updateInviteStatus(context.Background(), tx, "u-1", now, invValid, dbo4invitus.InviteStatusAccepted))
}

type customContactusAccess struct {
	fakeContactusAccess
	getSpaceMemberContactBriefFunc func(ctx context.Context, getter dal.ReadSession, spaceID coretypes.SpaceID, contactID string) (*briefs4contactus.ContactBrief, error)
	runReadonlySpaceContactsTxFunc func(ctx context.Context, user facade.UserContext, request dto4spaceus.SpaceRequest, worker func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error) error
	runContactTxFunc               func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error
	runSpaceContactsTxFunc         func(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error) error
}

func (c *customContactusAccess) GetSpaceMemberContactBrief(ctx context.Context, getter dal.ReadSession, spaceID coretypes.SpaceID, contactID string) (*briefs4contactus.ContactBrief, error) {
	if c.getSpaceMemberContactBriefFunc != nil {
		return c.getSpaceMemberContactBriefFunc(ctx, getter, spaceID, contactID)
	}
	return c.fakeContactusAccess.GetSpaceMemberContactBrief(ctx, getter, spaceID, contactID)
}

func (c *customContactusAccess) RunReadonlySpaceContactsTx(ctx context.Context, user facade.UserContext, request dto4spaceus.SpaceRequest, worker func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error) error {
	if c.runReadonlySpaceContactsTxFunc != nil {
		return c.runReadonlySpaceContactsTxFunc(ctx, user, request, worker)
	}
	return c.fakeContactusAccess.RunReadonlySpaceContactsTx(ctx, user, request, worker)
}

func (c *customContactusAccess) RunContactTx(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
	if c.runContactTxFunc != nil {
		return c.runContactTxFunc(ctx, request, worker)
	}
	return c.fakeContactusAccess.RunContactTx(ctx, request, worker)
}

func (c *customContactusAccess) RunSpaceContactsTx(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error) error {
	if c.runSpaceContactsTxFunc != nil {
		return c.runSpaceContactsTxFunc(ctx, request, worker)
	}
	return c.fakeContactusAccess.RunSpaceContactsTx(ctx, request, worker)
}

func TestJoinInfo_Comprehensive(t *testing.T) {
	// JoinInfoRequest.Validate()
	req := JoinInfoRequest{}
	assert.Error(t, req.Validate()) // missing id
	req.InviteID = "i-1"
	assert.Error(t, req.Validate()) // missing pin
	req.Pin = "abc"
	assert.Error(t, req.Validate()) // non-numeric pin
	req.Pin = "1234"
	assert.NoError(t, req.Validate())

	// InviteInfo.Validate()
	invInfo := InviteInfo{}
	assert.Error(t, invInfo.Validate()) // status
	invInfo.Status = dbo4invitus.InviteStatusPending
	assert.Error(t, invInfo.Validate()) // created
	invInfo.Created = time.Now()
	assert.Error(t, invInfo.Validate()) // from
	invInfo.From = dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
	}
	invInfo.To = &dbo4invitus.InviteTo{
		InviteContact: dbo4invitus.InviteContact{Channel: "unknown-channel"},
	}
	assert.Error(t, invInfo.Validate()) // to invalid
	invInfo.To = &dbo4invitus.InviteTo{
		InviteContact: dbo4invitus.InviteContact{Title: "To", Channel: "email", Address: "a@b.com"},
	}
	assert.NoError(t, invInfo.Validate())

	// JoinInfoResponse.Validated()
	resp := JoinInfoResponse{}
	assert.Error(t, resp.Validated()) // space invalid
	resp.Space = dbo4invitus.InviteSpace{Type: "family", Title: "Space 1"}
	assert.Error(t, resp.Validated()) // invite invalid
	resp.Invite = invInfo
	assert.Error(t, resp.Validated()) // member nil
	resp.Member = &dbmodels.DtoWithID[*briefs4contactus.ContactBrief]{}
	assert.Error(t, resp.Validated()) // member invalid (missing ID)
	resp.Member = &dbmodels.DtoWithID[*briefs4contactus.ContactBrief]{
		ID: "c-1",
		Data: &briefs4contactus.ContactBrief{
			Type:  briefs4contactus.ContactTypePerson,
			Names: &person.NameFields{FirstName: "John"},
		},
	}
	assert.NoError(t, resp.Validated())

	// GetSpaceJoinInfo without DB -> err
	_, err := GetSpaceJoinInfo(testCtxWithDBErr(), req)
	assert.Error(t, err)

	// GetSpaceJoinInfo with invalid req -> err
	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)
	_, err = GetSpaceJoinInfo(ctx, JoinInfoRequest{})
	assert.Error(t, err)

	svc := NewService(memDB)
	// Service.GetSpaceJoinInfo invalid req -> err
	_, err = svc.GetSpaceJoinInfo(ctx, JoinInfoRequest{})
	assert.Error(t, err)

	// Invite not found in DB
	_, err = svc.GetSpaceJoinInfo(ctx, req)
	assert.Error(t, err)

	// Seed space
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
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceEntry.Record)
	}))

	// Seed invite
	invDbo := &dbo4invitus.InviteDbo{
		Pin:       "1234",
		SpaceID:   "space1",
		Status:    dbo4invitus.InviteStatusPending,
		CreatedAt: time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		Roles:            []string{"contributor"},
		FromUserID:       "u-from",
		ToSpaceContactID: "space1:c-to",
		Address:          "a@b.com",
		Space:            &dbo4invitus.InviteSpace{Type: "family", Title: "Space 1"},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
			},
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{Title: "To", Address: "a@b.com", ContactID: "c-to", Channel: "email"},
			},
		},
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-1"), invDbo))
	}))

	// Pin mismatch
	_, err = svc.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: "9999"})
	assert.Error(t, err)

	// Mock contactusAccess error on GetSpaceMemberContactBrief
	prevCA := contactusAccess
	defer func() { contactusAccess = prevCA }()
	contactusAccess = &customContactusAccess{
		getSpaceMemberContactBriefFunc: func(ctx context.Context, getter dal.ReadSession, spaceID coretypes.SpaceID, contactID string) (*briefs4contactus.ContactBrief, error) {
			return nil, errors.New("contact brief err")
		},
	}
	_, err = svc.GetSpaceJoinInfo(ctx, req)
	assert.Error(t, err)

	// Success
	contactusAccess = &customContactusAccess{
		getSpaceMemberContactBriefFunc: func(ctx context.Context, getter dal.ReadSession, spaceID coretypes.SpaceID, contactID string) (*briefs4contactus.ContactBrief, error) {
			return &briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "ToUser"}}, nil
		},
	}
	joinResp, err := svc.GetSpaceJoinInfo(ctx, req)
	assert.NoError(t, err)
	assert.Equal(t, coretypes.SpaceID("space1"), joinResp.SpaceID)
	assert.Equal(t, "ToUser", joinResp.Member.Data.Names.FirstName)

	// GetSpaceJoinInfo package-level success
	joinResp2, err := GetSpaceJoinInfo(ctx, req)
	assert.NoError(t, err)
	assert.Equal(t, coretypes.SpaceID("space1"), joinResp2.SpaceID)
}

func TestGetInvite_Comprehensive(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	// GetPersonalInviteByID
	_, err := GetPersonalInviteByID(ctx, memDB, "i-missing")
	assert.Error(t, err)

	// GetInviteByInlineQueryID on empty DB -> ErrRecordNotFound
	_, err = GetInviteByInlineQueryID(ctx, memDB, "query-1")
	assert.ErrorIs(t, err, dalrecord.ErrRecordNotFound)

	// Seed space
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
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceEntry.Record)
	}))

	// Seed invite with inlineQueryID
	invDbo := &dbo4invitus.InviteDbo{
		Pin:           "1234",
		InlineQueryID: "query-1",
		Status:        dbo4invitus.InviteStatusPending,
		CreatedAt:     time.Now(),
		FromUserID:    "u-1",
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-1", Title: "From"},
			},
		},
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-inline"), invDbo))
	}))

	entry, err := GetInviteByInlineQueryID(ctx, memDB, "query-1")
	assert.NoError(t, err)
	assert.Equal(t, "i-inline", entry.ID)
}

func TestGetPendingInviteForTarget_Comprehensive(t *testing.T) {
	// without DB in ctx
	_, err := GetPendingInviteForTarget(testCtxWithDBErr(), "u-1", "space1", "user", "t-1")
	assert.Error(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), memDB)

	// Not found in memDB
	entry, err := GetPendingInviteForTarget(ctx, "u-1", "space1", "user", "t-1")
	assert.NoError(t, err)
	assert.Empty(t, entry.ID)

	// Seed space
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
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceEntry.Record)
	}))

	// Seed invite
	invDbo := &dbo4invitus.InviteDbo{
		Pin:        "1234",
		FromUserID: "u-1",
		SpaceID:    "space1",
		Roles:      []string{"contributor"},
		TargetType: "user",
		TargetIDs:  []string{"t-1"},
		Status:     dbo4invitus.InviteStatusPending,
		CreatedAt:  time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-1", Title: "From"},
			},
		},
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-pending"), invDbo))
	}))

	entry, err = GetPendingInviteForTarget(ctx, "u-1", "space1", "user", "t-1")
	assert.NoError(t, err)
	assert.Equal(t, "i-pending", entry.ID)
}

type sessionWithExistingSpace struct {
	fakeSpaceContactsSession
	exists bool
}

func (s *sessionWithExistingSpace) SpaceModuleRecordExists() bool {
	return s.exists
}

func (s *sessionWithExistingSpace) GetRecords(ctx context.Context, getter dal.ReadSession, extraRecords ...dalrecord.Record) error {
	for _, rec := range extraRecords {
		_ = getter.Get(ctx, rec)
	}
	return nil
}

func TestGetPersonalInvite_Comprehensive(t *testing.T) {
	// Validate
	req := GetPersonalInviteRequest{}
	assert.Error(t, req.Validate()) // missing space
	req.SpaceID = "space1"
	assert.Error(t, req.Validate()) // missing invite
	req.InviteID = "i-1"
	assert.NoError(t, req.Validate())

	memDB := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	// getPersonalInviteRecords: inviteID == ""
	sess := &sessionWithExistingSpace{exists: true}
	_, _, err := getPersonalInviteRecords(ctx, memDB, sess, "")
	assert.Error(t, err)

	// !session.SpaceModuleRecordExists()
	sessNotExists := &sessionWithExistingSpace{exists: false}
	_, _, err = getPersonalInviteRecords(ctx, memDB, sessNotExists, "i-1")
	assert.Error(t, err)

	// !invite.Record.Exists()
	_, _, err = getPersonalInviteRecords(ctx, memDB, sess, "i-1")
	assert.Error(t, err)

	// Seed space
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
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceEntry.Record)
	}))

	// Seed invite with mass type -> validateInviteIsClaimableAsPersonal fails
	massInv := &dbo4invitus.InviteDbo{
		Pin:        "1234",
		SpaceID:    "space1",
		Status:     dbo4invitus.InviteStatusPending,
		FromUserID: "u-from",
		Roles:      []string{"contributor"},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
			},
		},
		CreatedAt: time.Now(),
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-mass"), massInv))
	}))
	_, _, err = getPersonalInviteRecords(ctx, memDB, sess, "i-mass")
	assert.Error(t, err)

	// Seed valid personal invite
	personalInv := &dbo4invitus.InviteDbo{
		Pin:              "1234",
		SpaceID:          "space1",
		Status:           dbo4invitus.InviteStatusPending,
		ToSpaceContactID: "space1:c-to",
		FromUserID:       "u-from",
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		Roles:   []string{"contributor"},
		Address: "a@b.com",
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
			},
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "To", Channel: "email", Address: "a@b.com"},
			},
		},
		CreatedAt: time.Now(),
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-valid"), personalInv))
	}))

	// Member record does not exist
	fakeMemContact := newFakeMemberContact("c-to")
	fakeMemContact.record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("contacts", "c-to"), nil)
	fakeMemContact.record.SetError(dalrecord.ErrRecordNotFound)
	customSess := &customSpaceContactsSession{
		sessionWithExistingSpace: *sess,
		loadMemberContactFunc: func(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
			return fakeMemContact, nil
		},
	}
	_, _, err = getPersonalInviteRecords(ctx, memDB, customSess, "i-valid")
	assert.Error(t, err)

	// Member record exists -> success
	fakeMemContact.record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("contacts", "c-to"), &briefs4contactus.ContactBrief{
		Type:  briefs4contactus.ContactTypePerson,
		Names: &person.NameFields{FirstName: "C"},
	})
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, fakeMemContact.record)
	}))
	invEntry, memContact, err := getPersonalInviteRecords(ctx, memDB, customSess, "i-valid")
	assert.NoError(t, err)
	assert.Equal(t, "i-valid", invEntry.ID)
	assert.Equal(t, "c-to", memContact.ID())

	// GetPersonal: invalid request
	uCtx := testUserCtx("u-1")
	_, err = GetPersonal(uCtx, GetPersonalInviteRequest{})
	assert.Error(t, err)

	// GetPersonal: success
	prevCA := contactusAccess
	defer func() { contactusAccess = prevCA }()
	contactusAccess = &customContactusAccess{
		runReadonlySpaceContactsTxFunc: func(ctx context.Context, user facade.UserContext, request dto4spaceus.SpaceRequest, worker func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error) error {
			return memDB.RunReadonlyTransaction(ctx, func(c context.Context, tx dal.ReadTransaction) error {
				return worker(c, tx, customSess)
			})
		},
	}
	reqValid := GetPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}, InviteID: "i-valid"}
	resp, err := GetPersonal(uCtx, reqValid)
	assert.NoError(t, err)
	assert.Empty(t, resp.Invite.Pin) // Hidden PIN
}

type customSpaceContactsSession struct {
	sessionWithExistingSpace
	loadMemberContactFunc func(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error)
}

func (s *customSpaceContactsSession) LoadMemberContact(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
	if s.loadMemberContactFunc != nil {
		return s.loadMemberContactFunc(ctx, getter, contactID)
	}
	return s.sessionWithExistingSpace.LoadMemberContact(ctx, getter, contactID)
}

func TestClaimInvite_Comprehensive(t *testing.T) {
	// ClaimInviteRequest.Validate()
	req := ClaimInviteRequest{}
	assert.Error(t, req.Validate()) // missing invite request
	req.InviteID = "i-1"
	req.Pin = "1234"
	assert.Error(t, req.Validate()) // missing operation
	req.Operation = "invalid_op"
	assert.Error(t, req.Validate())
	req.Operation = InviteClaimOperationAccept
	assert.NoError(t, req.Validate())

	uCtx := testUserCtx("u-claimer")

	// ClaimInvite without DB
	_, err := ClaimInvite(testUserCtxWithDBErr("u-claimer"), req)
	assert.Error(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)

	// tx.Get error (not found)
	_, err = svc.ClaimInvite(uCtx, req)
	assert.Error(t, err)

	// Seed mass invite
	massInv := &dbo4invitus.InviteDbo{
		Pin:        "1234",
		SpaceID:    "space1",
		Status:     dbo4invitus.InviteStatusSending,
		CreatedAt:  time.Now(),
		FromUserID: "u-from",
		Roles:      []string{"contributor"},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypeMass,
			Channel: "link",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
			},
		},
		DeclinedByUserIDs: []string{"u-claimer"},
		DeclinedCount:     1,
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
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-mass"), massInv))
	}))

	// Pin mismatch
	_, err = svc.ClaimInvite(uCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-mass", Pin: "9999"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)

	// Mass invite: Accept while in DeclinedByUserIDs
	res, err := svc.ClaimInvite(uCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-mass", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusSent, res.Data.Status) // sending moved to sent
	assert.Contains(t, res.Data.AcceptedByUserIDs, "u-claimer")
	assert.NotContains(t, res.Data.DeclinedByUserIDs, "u-claimer")
	assert.Equal(t, 0, res.Data.DeclinedCount)
	assert.Equal(t, 1, res.Data.AcceptedCount)

	// Mass invite: Decline while in AcceptedByUserIDs
	res, err = svc.ClaimInvite(uCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-mass", Pin: "1234"},
		Operation:     InviteClaimOperationDecline,
	})
	assert.NoError(t, err)
	assert.Contains(t, res.Data.DeclinedByUserIDs, "u-claimer")
	assert.NotContains(t, res.Data.AcceptedByUserIDs, "u-claimer")

	// Personal invite: Accept and Decline
	personalInv := &dbo4invitus.InviteDbo{
		Pin:              "1234",
		SpaceID:          "space1",
		Status:           dbo4invitus.InviteStatusPending,
		CreatedAt:        time.Now(),
		FromUserID:       "u-from",
		ToSpaceContactID: "space1:c-to",
		Roles:            []string{"contributor"},
		Address:          "a@b.com",
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From: dbo4invitus.InviteFrom{
				InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"},
			},
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "To", Address: "a@b.com", Channel: "email"},
			},
		},
	}
	require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-pers"), personalInv))
	}))

	res, err = svc.ClaimInvite(uCtx, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-pers", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, res.Data.Status)
	assert.False(t, res.Data.Claimed.IsZero())

	// Package-level ClaimInvite
	ctxWithDB := facade.WithSneatDB(context.Background(), memDB)
	uCtxWithDB := facade.NewContextWithUser(ctxWithDB, dummyUser{id: "u-claimer"})
	personalInv2 := *personalInv
	personalInv2.Status = dbo4invitus.InviteStatusPending
	require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-pers2"), &personalInv2))
	}))
	res2, err := ClaimInvite(uCtxWithDB, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-pers2", Pin: "1234"},
		Operation:     InviteClaimOperationDecline,
	})
	assert.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusDeclined, res2.Data.Status)
}

func TestClaimPersonalInvite_UnitBranches(t *testing.T) {
	// 1. updatePersonDetails
	personBase := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Names:  &person.NameFields{},
			Gender: "",
		},
	}
	memberBase := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Names:  &person.NameFields{FirstName: "MFirst"},
			Gender: "unknown",
		},
	}
	spaceMemberBase := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Names:  &person.NameFields{LastName: "SLast", FullName: "SFull"},
			Gender: "female",
		},
	}
	updates := updatePersonDetails(personBase, memberBase, spaceMemberBase, []update.Update{})
	assert.Equal(t, "MFirst", personBase.Names.FirstName)
	assert.Equal(t, "SLast", personBase.Names.LastName)
	assert.Equal(t, "SFull", personBase.Names.FullName)
	assert.Equal(t, "unknown", personBase.Gender)
	assert.NotEmpty(t, updates)

	// When member.Names is nil
	updates2 := updatePersonDetails(personBase, &briefs4contactus.ContactBase{}, spaceMemberBase, nil)
	assert.Nil(t, updates2)

	// When personContact.Names is nil
	personNilNames := &briefs4contactus.ContactBase{}
	_ = updatePersonDetails(personNilNames, memberBase, spaceMemberBase, nil)
	assert.NotNil(t, personNilNames.Names)

	// 2. validateInviteIsClaimableAsPersonal
	assert.ErrorIs(t, validateInviteIsClaimableAsPersonal(InviteEntry{}), ErrInviteSpaceDoesNotMatch)
	assert.Error(t, validateInviteIsClaimableAsPersonal(NewInviteEntryWithDbo("i", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
	})))
	assert.ErrorIs(t, validateInviteIsClaimableAsPersonal(NewInviteEntryWithDbo("i", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal},
	})), ErrInviteSpaceDoesNotMatch) // To is nil

	// 3. validatePersonalInviteClaimProof & validatePersonalInviteClaimTarget
	validInvite := NewInviteEntryWithDbo("i", &dbo4invitus.InviteDbo{
		SpaceID:          "space1",
		Pin:              "1234",
		Roles:            []string{"contributor"},
		ToSpaceContactID: briefs4contactus.GetFullContactID("space1", "c-1"),
		InviteBase: dbo4invitus.InviteBase{
			Type: dbo4invitus.InviteTypePersonal,
			To: &dbo4invitus.InviteTo{
				InviteContact: dbo4invitus.InviteContact{ContactID: "c-1"},
			},
		},
	})
	assert.Error(t, validatePersonalInviteClaimProof(validInvite, "s-wrong", "1234", "u-1"))
	assert.ErrorIs(t, validatePersonalInviteClaimProof(validInvite, "space1", "wrong-pin", "u-1"), ErrInvitePinDoesNotMatch)
	assert.NoError(t, validatePersonalInviteClaimProof(validInvite, "space1", "1234", "u-1"))

	// 4. updateMemberRecord error
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update err"))
	fakeMem := newFakeMemberContact("c-1")
	assert.Error(t, updateMemberRecord(context.Background(), mockTx, "space1", "u-1", fakeMem, &briefs4contactus.ContactBase{}, &briefs4contactus.ContactBase{}))

	// 5. updateContactusSpaceRecord panics
	assert.Panics(t, func() {
		_, _ = updateContactusSpaceRecord(context.Background(), "", "s:c", "member", &fakeSpaceContactsSession{}, fakeMem)
	})
	assert.Panics(t, func() {
		_, _ = updateContactusSpaceRecord(context.Background(), "u-1", "s:c", "", &fakeSpaceContactsSession{}, fakeMem)
	})

	// 6. createOrUpdateUserRecord
	assert.Panics(t, func() {
		_ = createOrUpdateUserRecord(context.Background(), mockTx, time.Now(), dbo4userus.UserEntry{}, ClaimPersonalInviteRequest{}, fakeMem, &fakeSpaceContactsSession{}, nil, validInvite, const4contactus.SpaceMemberRoleMember)
	})

	// Existing user re-claim idempotency (spaceInfo != nil)
	existingUser := dbo4userus.NewUserEntryWithDbo("u-1", &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			"space1": {
				UserContactID: "c-1",
				Roles:         []string{"contributor"},
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:  "family",
					Title: "Family",
				},
			},
		},
		SpaceIDs: []string{"space1"},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				AgeGroup: "unknown",
				Names:    &person.NameFields{FirstName: "U1"},
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
	})
	existingUser.Record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("users", "u-1"), existingUser.Data)
	require.NoError(t, sneatcoretesting.NewMemoryDB().RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, existingUser.Record)
	}))
	err := createOrUpdateUserRecord(context.Background(), mockTx, time.Now(), existingUser, ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}}, fakeMem, &fakeSpaceContactsSession{}, &briefs4contactus.ContactBase{}, validInvite, const4contactus.SpaceMemberRoleMember)
	assert.NoError(t, err)

	// New user creation error (mock tx.Insert error)
	newUser := dbo4userus.NewUserEntry("u-new")
	newUser.Record.SetError(dalrecord.ErrRecordNotFound)
	newUser.Data.Status = "active"
	newUser.Data.AgeGroup = "unknown"
	fakeMemWithEmails := newFakeMemberContact("c-1")
	chProps := &with.CommunicationChannelProps{
		CreatedFields: with.CreatedFields{CreatedAt: time.Now(), CreatedBy: "u-1"},
	}
	fakeMemWithEmails.emails = map[string]*with.CommunicationChannelProps{"a@b.com": chProps}
	fakeMemWithEmails.phones = map[string]*with.CommunicationChannelProps{"+123456789": chProps}
	fakeMemWithEmails.contactBase.Names = &person.NameFields{FirstName: "Test"}
	spaceForNewUser := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:  "family",
			Title: "Space 1",
		},
	})
	sessionForNewUser := &fakeSpaceContactsSession{space: spaceForNewUser}
	spaceMemberBaseNew := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			RolesField: with.RolesField{Roles: []string{"member"}},
			Type:       briefs4contactus.ContactTypePerson,
			Names:      &person.NameFields{FirstName: "Test"},
			Gender:     "unknown",
		},
	}
	mockTx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("insert user err"))
	err = createOrUpdateUserRecord(
		context.Background(), mockTx, time.Now(), newUser,
		ClaimPersonalInviteRequest{
			ClaimInviteRequest: ClaimInviteRequest{
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
			},
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
		},
		fakeMemWithEmails, sessionForNewUser, spaceMemberBaseNew, validInvite, const4contactus.SpaceMemberRoleMember,
	)
	if err != nil {
		t.Logf("err: %v", err)
	}
	assert.Error(t, err)
}

func TestCreateInviteToContact_Comprehensive(t *testing.T) {
	// 1. InviteContactRequest.Validate()
	req := InviteContactRequest{}
	assert.Error(t, req.Validate()) // missing space
	req.SpaceID = "space1"
	req.ContactID = "c-1"
	req.To = dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-different"}}
	assert.Error(t, req.Validate()) // to.ContactID != ContactID
	req.To.ContactID = "c-1"
	assert.Error(t, req.Validate()) // To.Validate() fails (missing channel)
	req.To.Channel = "telegram"
	req.Send = true
	assert.Error(t, req.Validate()) // Send=true with telegram channel
	req.Send = false
	req.Message = strings.Repeat("A", 1001)
	assert.Error(t, req.Validate()) // message exceeds maxMessageSize
	req.Message = "Hello"
	req.To.Channel = "email"
	req.To.Address = "a@b.com"
	assert.NoError(t, req.Validate())

	// 2. validateCreateOrReuseInviteToContactArgs
	assert.Panics(t, func() {
		_ = validateCreateOrReuseInviteToContactArgs(nil, req, func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} })
	})
	uCtx := testUserCtx("u-1")
	assert.Panics(t, func() {
		_ = validateCreateOrReuseInviteToContactArgs(uCtx, req, nil)
	})
	assert.Error(t, validateCreateOrReuseInviteToContactArgs(uCtx, InviteContactRequest{}, func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} }))

	// 3. CreateOrReuseInviteToContact without DB
	_, err := CreateOrReuseInviteToContact(testUserCtxWithDBErr("u-1"), req, func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} })
	assert.Error(t, err)

	// 4. Service.CreateOrReuseInviteToContact with s.contactusAccess == nil
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	svc.contactusAccess = nil
	_, err = svc.CreateOrReuseInviteToContact(uCtx, req, func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} })
	assert.Error(t, err)

	// 5. s.contactusAccess returning error
	svc.contactusAccess = &customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			return errors.New("contact tx fail")
		},
	}
	_, err = svc.CreateOrReuseInviteToContact(uCtx, req, func() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} })
	assert.Error(t, err)

	// 6. createPersonalInvite panics and validations
	assert.Panics(t, func() {
		_, _ = createPersonalInvite(nil, nil, "u-1", req, nil, nil) //nolint:staticcheck // nil context is the panic under test
	})
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	assert.Panics(t, func() {
		_, _ = createPersonalInvite(context.Background(), tx, "u-1", req, nil, nil)
	})
	sess := &fakeContactSession{}
	assert.Panics(t, func() {
		_, _ = createPersonalInvite(context.Background(), tx, "u-1", req, sess, nil)
	})
	getRemote := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}
	}
	_, err = createPersonalInvite(context.Background(), tx, "", req, sess, getRemote)
	assert.Error(t, err)
	_, err = createPersonalInvite(context.Background(), tx, "  u-1  ", req, sess, getRemote)
	assert.Error(t, err)
	reqNoSpace := req
	reqNoSpace.SpaceID = ""
	_, err = createPersonalInvite(context.Background(), tx, "u-1", reqNoSpace, sess, getRemote)
	assert.Error(t, err)
	reqNoContact := req
	reqNoContact.To.ContactID = ""
	_, err = createPersonalInvite(context.Background(), tx, "u-1", reqNoContact, sess, getRemote)
	assert.Error(t, err)

	// To contact not in space
	sess.contacts = map[string]*briefs4contactus.ContactBrief{}
	_, err = createPersonalInvite(context.Background(), tx, "u-1", req, sess, getRemote)
	assert.Error(t, err)

	// Space record does not exist
	sess.contacts["c-1"] = &briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "ToName"}}
	sess.contacts["c-from"] = &briefs4contactus.ContactBrief{UserID: "u-1", Names: &person.NameFields{FirstName: "FromName"}}
	sess.space = dbo4spaceus.NewSpaceEntry("space1") // Record Exists() false
	_, err = createPersonalInvite(context.Background(), tx, "u-1", req, sess, getRemote)
	assert.Error(t, err)

	// SMS delivery error & success
	reqSMS := req
	reqSMS.Send = true
	reqSMS.To.Channel = "sms"
	reqSMS.To.Phone = "+123456789"
	reqSMS.To.Address = ""
	spaceSMS := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "A venue",
			Status: dbmodels.StatusActive,
		},
	})
	sessionSMS := &fakeRetryingContactSession{
		space: spaceSMS,
		contacts: map[string]*briefs4contactus.ContactBrief{
			"c-from": {
				Title:      "Inviter",
				WithUserID: dbmodels.WithUserID{UserID: "u-1"},
				RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}},
			},
			"c-1": {Title: "Invitee"},
		},
	}
	txSMS := mock_dal.NewMockReadwriteTransaction(ctrl)
	txSMS.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	svcSMS := NewService(memDB,
		WithContactusAccess(&fakeOneShotContactusAccess{tx: txSMS, session: sessionSMS}),
		WithSendInviteSMS(func(ctx context.Context, invite InviteToSend) (string, error) {
			return "", errors.New("sms carrier down")
		}),
	)
	// We call createOrReuseInviteToContact with Send=true -> SMS error
	_, err = svcSMS.CreateOrReuseInviteToContact(uCtx, reqSMS, getRemote)
	assert.Error(t, err)

	// SMS success with messageID persist error (invite not in memDB)
	txSMS2 := mock_dal.NewMockReadwriteTransaction(ctrl)
	txSMS2.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	svcSMS2 := NewService(memDB,
		WithContactusAccess(&fakeOneShotContactusAccess{tx: txSMS2, session: sessionSMS}),
		WithSendInviteSMS(func(ctx context.Context, invite InviteToSend) (string, error) {
			return "msg-sms-ok", nil
		}),
	)
	_, err = svcSMS2.CreateOrReuseInviteToContact(uCtx, reqSMS, getRemote)
	assert.Error(t, err) // failed to persist invite messageID

	// SMS success with messageID persist success
	txSMS3 := mock_dal.NewMockReadwriteTransaction(ctrl)
	txSMS3.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record, opts ...dal.InsertOption) error {
		return memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(c, rec)
		})
	})
	svcSMS3 := NewService(memDB,
		WithContactusAccess(&fakeOneShotContactusAccess{tx: txSMS3, session: sessionSMS}),
		WithSendInviteSMS(func(ctx context.Context, invite InviteToSend) (string, error) {
			return "msg-sms-ok", nil
		}),
	)
	respSMS3, err := svcSMS3.CreateOrReuseInviteToContact(uCtx, reqSMS, getRemote)
	assert.NoError(t, err)
	assert.Equal(t, "msg-sms-ok", respSMS3.Invite.Data.MessageID)
}

func TestCreateMassInvite_Comprehensive(t *testing.T) {
	uCtx := testUserCtx("u-1")
	req := CreateMassInviteRequest{
		Invite: dbo4invitus.InviteDbo{
			Status: dbo4invitus.InviteStatusPending,
			InviteBase: dbo4invitus.InviteBase{
				Type:    dbo4invitus.InviteTypeMass,
				Channel: "link",
			},
			Pin: "1234",
			Created: dbmodels.CreatedInfo{
				Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
			},
		},
	}
	getRemote := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}
	}

	// 1. CreateMassInvite without DB in ctx
	_, err := CreateMassInvite(testUserCtxWithDBErr("u-1"), req, getRemote)
	assert.Error(t, err)

	// 2. User context required
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	_, err = svc.CreateMassInvite(facade.NewContextWithUser(context.Background(), nil), req, getRemote)
	assert.Error(t, err)

	// 3. Spaceless mass invite: s.db == nil
	svfNilDB := &Service{}
	_, err = svfNilDB.CreateMassInvite(uCtx, req, getRemote)
	assert.Error(t, err)

	// 4. Spaceless mass invite: nil getRemote -> error, valid getRemote -> success
	_, err = svc.CreateMassInvite(uCtx, req, nil)
	assert.Error(t, err)

	res, err := svc.CreateMassInvite(uCtx, req, getRemote)
	assert.NoError(t, err)
	assert.NotEmpty(t, res.Invite.ID)

	// 5. Space mass invite with s.contactusAccess == nil
	reqSpace := req
	reqSpace.Invite.SpaceID = "space1"
	reqSpace.Invite.Roles = []string{"contributor"}
	reqSpace.Invite.Space = &dbo4invitus.InviteSpace{Type: "family", Title: "Space 1"}
	svcNoCA := NewService(memDB)
	svcNoCA.contactusAccess = nil
	_, err = svcNoCA.CreateMassInvite(uCtx, reqSpace, getRemote)
	assert.Error(t, err)

	// 6. createMassInviteTx insert error
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("insert fail"))
	_, err = createMassInviteTx(context.Background(), tx, req)
	assert.Error(t, err)
}

func TestCreatePersonalInvite_TxBranches(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	remoteClient := dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}

	from := dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{UserID: "u-1", Title: "From", Channel: "link"},
	}
	to := dbo4invitus.InviteTo{
		InviteContact: dbo4invitus.InviteContact{ContactID: "c-1", Title: "To", Channel: "email", Address: "a@b.com"},
	}
	space := &dbo4invitus.InviteSpace{Type: "family", Title: "Space 1"}

	// 1. space.Validate() fails
	invalidSpace := &dbo4invitus.InviteSpace{Type: ""}
	_, err := createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "space1", invalidSpace, from, to, false, "msg", nil, "", "")
	assert.Error(t, err)

	// 2. to.Validate() fails
	invalidTo := dbo4invitus.InviteTo{}
	_, err = createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "space1", space, from, invalidTo, false, "msg", nil, "", "")
	assert.Error(t, err)

	// 3. from.Validate() fails
	invalidFrom := dbo4invitus.InviteFrom{}
	_, err = createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "space1", space, invalidFrom, to, false, "msg", nil, "", "")
	assert.Error(t, err)

	// 4. spaceID == ""
	_, err = createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "", space, from, to, false, "msg", nil, "", "")
	assert.Error(t, err)

	// 5. to.Address invalid parse
	invalidAddrTo := to
	invalidAddrTo.Channel = "link"
	invalidAddrTo.Address = "invalid @@@ address"
	_, err = createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "space1", space, from, invalidAddrTo, false, "msg", nil, "", "")
	assert.Error(t, err)

	// 6. tx.Insert error
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("tx insert fail"))
	_, err = createInviteToContactTx(context.Background(), tx, "u-1", remoteClient, "space1", space, from, to, false, "msg", nil, "", "")
	assert.Error(t, err)
}

func TestClaimInvite_TxEdgeCases(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	now := time.Now()

	// 1. claimInviteTx: mass invite invalid operation
	massInv := NewInviteEntryWithDbo("i-mass", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
	})
	massInv.Record = dalrecord.NewRecordWithData(NewInviteKey("i-mass"), massInv.Data)
	err := claimInviteTx(context.Background(), tx, now, "u-1", massInv, ClaimInviteRequest{Operation: "invalid-op"})
	assert.Error(t, err)

	// 2. claimInviteTx: personal invite invalid operation
	persInv := NewInviteEntryWithDbo("i-pers", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal},
	})
	persInv.Record = dalrecord.NewRecordWithData(NewInviteKey("i-pers"), persInv.Data)
	err = claimInviteTx(context.Background(), tx, now, "u-1", persInv, ClaimInviteRequest{Operation: "invalid-op"})
	assert.Error(t, err)

	// 3. claimInviteTx: tx.Set returns error
	tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("tx set err"))
	err = claimInviteTx(context.Background(), tx, now, "u-1", persInv, ClaimInviteRequest{Operation: InviteClaimOperationAccept})
	assert.Error(t, err)
}

func TestClaimPersonalInvite_AdditionalCoverage(t *testing.T) {
	// 1. validatePersonalInviteClaimTarget with unknown type
	invalidTypeInv := NewInviteEntryWithDbo("i-inv", &dbo4invitus.InviteDbo{
		SpaceID: "space1",
		InviteBase: dbo4invitus.InviteBase{
			Type: "unknown_type",
			To:   &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-1"}},
		},
	})
	assert.Error(t, validatePersonalInviteClaimTarget(invalidTypeInv, "space1"))

	// 2. updatePersonDetails when member.Names.FirstName == "" and spaceMember.Names.FirstName != ""
	pBase := &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Names: &person.NameFields{}}}
	mBase := &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: ""}}}
	sBase := &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Names: &person.NameFields{FirstName: "SpaceFirst"}, RolesField: with.RolesField{Roles: []string{"member"}}}}
	updates := updatePersonDetails(pBase, mBase, sBase, []update.Update{})
	assert.Equal(t, "SpaceFirst", pBase.Names.FirstName)
	assert.NotEmpty(t, updates)

	// 3. createOrUpdateUserRecord: userSpaceInfo.Validate() fails (SpaceBrief.Type == "")
	ctrl := gomock.NewController(t)
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	spaceInvalid := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: ""},
	})
	sessInvalidSpace := &fakeSpaceContactsSession{space: spaceInvalid}
	fakeMem := newFakeMemberContact("c-1")
	validInv := NewInviteEntryWithDbo("i-1", &dbo4invitus.InviteDbo{
		Roles:   []string{"contributor"},
		SpaceID: "space1",
		InviteBase: dbo4invitus.InviteBase{
			Type: dbo4invitus.InviteTypePersonal,
			To:   &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-1"}},
		},
	})
	existingUser := dbo4userus.NewUserEntryWithDbo("u-1", &dbo4userus.UserDbo{
		Spaces:   map[string]*dbo4userus.UserSpaceBrief{},
		SpaceIDs: []string{},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				AgeGroup: "unknown",
				Names:    &person.NameFields{FirstName: "U1"},
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}},
	})
	existingUser.Record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("users", "u-1"), existingUser.Data)
	err := createOrUpdateUserRecord(context.Background(), mockTx, time.Now(), existingUser, ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}}, fakeMem, sessInvalidSpace, sBase, validInv, const4contactus.SpaceMemberRoleMember)
	assert.Error(t, err)

	// 4. createOrUpdateUserRecord: user.Data.Validate() fails on existingUser
	spaceValid := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: "family", Title: "Fam"},
	})
	sessValidSpace := &fakeSpaceContactsSession{space: spaceValid}
	userInvalid := dbo4userus.NewUserEntryWithDbo("u-1", &dbo4userus.UserDbo{
		Spaces:   map[string]*dbo4userus.UserSpaceBrief{},
		SpaceIDs: []string{},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{Type: ""}, // invalid
		},
	})
	userInvalid.Record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("users", "u-1"), userInvalid.Data)
	err = createOrUpdateUserRecord(context.Background(), mockTx, time.Now(), userInvalid, ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}}, fakeMem, sessValidSpace, sBase, validInv, const4contactus.SpaceMemberRoleMember)
	assert.Error(t, err)

	// 5. createOrUpdateUserRecord: tx.Update fails on existingUser
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update err"))
	existingUser2 := dbo4userus.NewUserEntryWithDbo("u-1", &dbo4userus.UserDbo{
		Spaces:   map[string]*dbo4userus.UserSpaceBrief{},
		SpaceIDs: []string{},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				AgeGroup: "unknown",
				Names:    &person.NameFields{FirstName: "U1"},
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}},
	})
	existingUser2.Record = dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("users", "u-1"), existingUser2.Data)
	err = createOrUpdateUserRecord(context.Background(), mockTx, time.Now(), existingUser2, ClaimPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}}, fakeMem, sessValidSpace, sBase, validInv, const4contactus.SpaceMemberRoleMember)
	assert.Error(t, err)
}

func TestClaimPersonalInvite_WorkerBranches(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	uCtx := testUserCtx("u-claimer")

	// Seed space and personal invite in DB
	personalInv := &dbo4invitus.InviteDbo{
		Pin:              "1234",
		SpaceID:          "space1",
		Status:           dbo4invitus.InviteStatusPending,
		CreatedAt:        time.Now(),
		FromUserID:       "u-inviter",
		ToSpaceContactID: "space1:c-1",
		Roles:            []string{"contributor"},
		Address:          "a@b.com",
		Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-inviter", Title: "Inviter"}},
			To:      &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-1", Title: "Invitee", Address: "a@b.com", Channel: "email"}},
		},
	}
	require.NoError(t, memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-claim"), personalInv))
	}))

	space := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: "family", Title: "Space 1"},
	})
	session := &fakeClaimSession{
		fakeSpaceContactsSession: fakeSpaceContactsSession{
			space: space,
			contacts: map[string]*briefs4contactus.ContactBrief{
				"c-inviter": {
					UserID:     "u-inviter",
					RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}},
				},
				"c-1": {Title: "Invitee"},
			},
		},
		storedInvite: personalInv,
	}

	// 1. ClaimPersonalInvite: validatePersonalInviteClaimProof returns error (wrong pin)
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	prevCA := contactusAccess
	defer func() { contactusAccess = prevCA }()
	contactusAccess = &fakeClaimContactusAccess{tx: tx, session: session}
	reqWrongPin := ClaimPersonalInviteRequest{
		ClaimInviteRequest: ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: "i-claim", Pin: "wrong-pin"}, Operation: InviteClaimOperationAccept},
		SpaceRequest:       dto4spaceus.SpaceRequest{SpaceID: "space1"},
	}
	_, err := ClaimPersonalInvite(uCtx, reqWrongPin)
	assert.Error(t, err)

	// 2. ClaimPersonalInvite: dal4userus.GetUser returns non-notfound error
	txGetUserErr := mock_dal.NewMockReadwriteTransaction(ctrl)
	txGetUserErr.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db error on get user"))
	contactusAccess = &fakeClaimContactusAccess{tx: txGetUserErr, session: session}
	reqValid := ClaimPersonalInviteRequest{
		ClaimInviteRequest: ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: "i-claim", Pin: "1234"}, Operation: InviteClaimOperationAccept},
		SpaceRequest:       dto4spaceus.SpaceRequest{SpaceID: "space1"},
	}
	_, err = ClaimPersonalInvite(uCtx, reqValid)
	assert.Error(t, err)

	// 3. ClaimPersonalInvite: updateMemberRecord fails
	txUpdateMemErr := mock_dal.NewMockReadwriteTransaction(ctrl)
	txUpdateMemErr.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	txUpdateMemErr.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("update member fail"))
	contactusAccess = &fakeClaimContactusAccess{tx: txUpdateMemErr, session: session}
	_, err = ClaimPersonalInvite(uCtx, reqValid)
	assert.Error(t, err)

	// 4. ClaimPersonalInvite: createOrUpdateUserRecord fails (new user validate error)
	txInsertUserErr := mock_dal.NewMockReadwriteTransaction(ctrl)
	txInsertUserErr.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record) error {
		rec.SetError(dalrecord.ErrRecordNotFound)
		return dalrecord.ErrRecordNotFound
	})
	txInsertUserErr.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil) // member record update
	contactusAccess = &fakeClaimContactusAccess{tx: txInsertUserErr, session: session}
	_, err = ClaimPersonalInvite(uCtx, reqValid)
	assert.Error(t, err)

	// 5. ClaimPersonalInvite: decline operation with updateInviteStatus error
	txDeclineErr := mock_dal.NewMockReadwriteTransaction(ctrl)
	txDeclineErr.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	txDeclineErr.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("update invite status fail"))
	contactusAccess = &fakeClaimContactusAccess{tx: txDeclineErr, session: session}
	reqDecline := ClaimPersonalInviteRequest{
		ClaimInviteRequest: ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: "i-claim", Pin: "1234"}, Operation: InviteClaimOperationDecline},
		SpaceRequest:       dto4spaceus.SpaceRequest{SpaceID: "space1"},
	}
	_, err = ClaimPersonalInvite(uCtx, reqDecline)
	assert.Error(t, err)
}

func TestCreateOrReuseInviteToContact_AdditionalBranches(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(memDB)
	uCtx := testUserCtx("u-1")
	getRemote := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	}
	req := InviteContactRequest{
		ContactRequest: ContactRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}, ContactID: "c-1"},
		To:             dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-1", Channel: "email", Address: "a@b.com"}},
	}

	// 1. Package-level CreateOrReuseInviteToContact validation error
	_, err := CreateOrReuseInviteToContact(uCtx, InviteContactRequest{}, getRemote)
	assert.Error(t, err)

	// 2. Service CreateOrReuseInviteToContact validation error
	_, err = svc.CreateOrReuseInviteToContact(uCtx, InviteContactRequest{}, getRemote)
	assert.Error(t, err)

	// 3. createPersonalInvite: tx == nil panics
	assert.Panics(t, func() {
		_, _ = createPersonalInvite(context.Background(), nil, "u-1", req, &fakeContactSession{}, getRemote)
	})

	// 4. createPersonalInvite: space record does not exist
	sessNoSpace := &fakeContactSession{
		contacts: map[string]*briefs4contactus.ContactBrief{
			"c-1":    {Title: "Invitee"},
			"c-from": {UserID: "u-1", Title: "Inviter"},
		},
		space: dbo4spaceus.NewSpaceEntry("space1"),
	}
	sessNoSpace.space.Record.SetError(dalrecord.ErrRecordNotFound)
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	_, err = createPersonalInvite(context.Background(), tx, "u-1", req, sessNoSpace, getRemote)
	assert.Error(t, err)

	// 5. createOrReuseInviteToContact: session.GetRecords returns error
	svcGetRecErr := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			sess := &customContactSession{getRecordsFunc: func(ctx context.Context, tx dal.ReadSession, extra ...dalrecord.Record) error {
				return errors.New("get records fail")
			}}
			return worker(ctx, tx, sess)
		},
	}))
	_, err = svcGetRecErr.CreateOrReuseInviteToContact(uCtx, req, getRemote)
	assert.Error(t, err)

	// 6. createOrReuseInviteToContact: fromContactBrief == nil (user not in space)
	svcNoBrief := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			sess := &fakeContactSession{
				space:    dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{Type: "group", Title: "Group"}}),
				contacts: map[string]*briefs4contactus.ContactBrief{},
			}
			return worker(ctx, tx, sess)
		},
	}))
	_, err = svcNoBrief.CreateOrReuseInviteToContact(uCtx, req, getRemote)
	assert.Error(t, err)

	// 7. createOrReuseInviteToContact: GetPersonalInviteByID fails
	svcGetInvErr := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			sess := &fakeRetryingContactSession{
				space: dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{Type: "group", Title: "Group"}}),
				contacts: map[string]*briefs4contactus.ContactBrief{
					"c-from": {UserID: "u-1", Title: "Inviter", RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}}},
				},
				existingInviteBriefID: "i-fail",
			}
			mockTx2 := mock_dal.NewMockReadwriteTransaction(ctrl)
			mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db get fail"))
			return worker(ctx, mockTx2, sess)
		},
	}))
	_, err = svcGetInvErr.CreateOrReuseInviteToContact(uCtx, req, getRemote)
	assert.Error(t, err)

	// 8. createOrReuseInviteToContact: revokeInvite fails
	svcRevokeErr := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			sess := &fakeRetryingContactSession{
				space: dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{Type: "group", Title: "Group"}}),
				contacts: map[string]*briefs4contactus.ContactBrief{
					"c-from": {UserID: "u-1", Title: "Inviter", RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}}},
				},
				existingInviteBriefID: "i-revoke",
			}
			mockTx2 := mock_dal.NewMockReadwriteTransaction(ctrl)
			// Return an invite whose requested role does not match, triggering revoke
			mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record) error {
				inv := rec.Data().(*dbo4invitus.InviteDbo)
				inv.Status = dbo4invitus.InviteStatusPending
				inv.MemberRole = "customer" // requested is contributor/empty
				return nil
			})
			mockTx2.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("revoke update fail"))
			return worker(ctx, mockTx2, sess)
		},
	}))
	_, err = svcRevokeErr.CreateOrReuseInviteToContact(uCtx, req, getRemote)
	assert.Error(t, err)

	// 9. createOrReuseInviteToContact: createPersonalInvite fails
	svcCreatePersErr := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runContactTxFunc: func(ctx facade.ContextWithUser, request ContactRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error) error {
			sess := &fakeRetryingContactSession{
				space: dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{Type: "group", Title: "Group"}}),
				contacts: map[string]*briefs4contactus.ContactBrief{
					"c-from": {UserID: "u-1", Title: "Inviter", RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}}},
				},
			}
			// Space has no 'to' contact -> createPersonalInvite fails
			return worker(ctx, tx, sess)
		},
	}))
	_, err = svcCreatePersErr.CreateOrReuseInviteToContact(uCtx, req, getRemote)
	assert.Error(t, err)

	// 10. Package-level CreateOrReuseInviteToContact success
	ctxWithDB := facade.WithSneatDB(context.Background(), memDB)
	uCtxWithDB := facade.NewContextWithUser(ctxWithDB, dummyUser{id: "u-1"})
	spaceSMS := dbo4spaceus.NewSpaceEntryWithDbo("space1", &dbo4spaceus.SpaceDbo{SpaceBrief: dbo4spaceus.SpaceBrief{Type: "group", Title: "Venue", Status: dbmodels.StatusActive}})
	sessSuccess := &fakeRetryingContactSession{
		space: spaceSMS,
		contacts: map[string]*briefs4contactus.ContactBrief{
			"c-from": {UserID: "u-1", Title: "Inviter", RolesField: with.RolesField{Roles: []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner}}},
			"c-1":    {Title: "Invitee"},
		},
	}
	prevCA := contactusAccess
	defer func() { contactusAccess = prevCA }()
	txSuccess := mock_dal.NewMockReadwriteTransaction(ctrl)
	txSuccess.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	contactusAccess = &fakeOneShotContactusAccess{tx: txSuccess, session: sessSuccess}
	respSuccess, err := CreateOrReuseInviteToContact(uCtxWithDB, req, getRemote)
	assert.NoError(t, err)
	assert.NotEmpty(t, respSuccess.Invite.ID)
}

type customContactSession struct {
	fakeContactSession
	getRecordsFunc func(ctx context.Context, tx dal.ReadSession, extra ...dalrecord.Record) error
}

func (s *customContactSession) GetRecords(ctx context.Context, tx dal.ReadSession, extra ...dalrecord.Record) error {
	if s.getRecordsFunc != nil {
		return s.getRecordsFunc(ctx, tx, extra...)
	}
	return s.fakeContactSession.GetRecords(ctx, tx, extra...)
}

func TestCreateMassInvite_MoreBranches(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	uCtx := testUserCtx("u-1")
	getRemote := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	}

	// 1. Package-level CreateMassInvite success
	ctxWithDB := facade.WithSneatDB(context.Background(), memDB)
	uCtxWithDB := facade.NewContextWithUser(ctxWithDB, dummyUser{id: "u-1"})
	req := CreateMassInviteRequest{
		Invite: dbo4invitus.InviteDbo{
			Status:     dbo4invitus.InviteStatusPending,
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link"},
			Pin:        "1234",
			Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}},
		},
	}
	res, err := CreateMassInvite(uCtxWithDB, req, getRemote)
	assert.NoError(t, err)
	assert.NotEmpty(t, res.Invite.ID)

	// 2. CreateMassInvite with space where session.GetRecords returns error
	reqSpace := req
	reqSpace.Invite.SpaceID = "space1"
	reqSpace.Invite.Roles = []string{"contributor"}
	reqSpace.Invite.Space = &dbo4invitus.InviteSpace{Type: "family", Title: "Space 1"}
	svcWithSessErr := NewService(memDB, WithContactusAccess(&customContactusAccess{
		runSpaceContactsTxFunc: func(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest, worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error) error {
			sess := &customSpaceContactsSession{
				sessionWithExistingSpace: sessionWithExistingSpace{exists: true},
			}
			sess.fakeSpaceContactsSession = fakeSpaceContactsSession{}
			ctrl := gomock.NewController(t)
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			// Pass a custom session whose GetRecords returns error
			customSess := &customSpaceContactsSessionWithGetRecordsErr{sessionWithExistingSpace: sessionWithExistingSpace{exists: true}}
			return worker(uCtx, tx, customSess)
		},
	}))
	_, err = svcWithSessErr.CreateMassInvite(uCtx, reqSpace, getRemote)
	assert.Error(t, err)
}

type customSpaceContactsSessionWithGetRecordsErr struct {
	sessionWithExistingSpace
}

func (s *customSpaceContactsSessionWithGetRecordsErr) GetRecords(_ context.Context, _ dal.ReadSession, _ ...dalrecord.Record) error {
	return errors.New("session get records fail")
}

func TestGetInviteByInlineQueryID_Error(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockReadSession := mock_dal.NewMockReadSession(ctrl)
	mockReadSession.EXPECT().ExecuteQueryToRecordsReader(gomock.Any(), gomock.Any()).Return(nil, errors.New("query reader error"))
	_, err := GetInviteByInlineQueryID(context.Background(), mockReadSession, "q-1")
	assert.Error(t, err)
}

func TestGetPersonalInviteRecords_RemainingErrors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()

	// 1. session.GetRecords fails
	sessErr := &customSpaceContactsSessionWithGetRecordsErr{sessionWithExistingSpace: sessionWithExistingSpace{exists: true}}
	_, _, err := getPersonalInviteRecords(ctx, memDB, sessErr, "i-1")
	assert.Error(t, err)

	// 2. session.LoadMemberContact fails
	personalInv := &dbo4invitus.InviteDbo{
		Pin:              "1234",
		SpaceID:          "space1",
		Status:           dbo4invitus.InviteStatusPending,
		ToSpaceContactID: "space1:c-to",
		FromUserID:       "u-from",
		Roles:            []string{"contributor"},
		Address:          "a@b.com",
		Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}},
			To:      &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "To", Channel: "email", Address: "a@b.com"}},
		},
		CreatedAt: time.Now(),
	}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(NewInviteKey("i-loaderr"), personalInv))
	}))
	sessLoadErr := &customSpaceContactsSession{
		sessionWithExistingSpace: sessionWithExistingSpace{exists: true},
		loadMemberContactFunc: func(ctx context.Context, getter dal.ReadSession, contactID string) (MemberContact, error) {
			return nil, errors.New("load member contact error")
		},
	}
	_, _, err = getPersonalInviteRecords(ctx, memDB, sessLoadErr, "i-loaderr")
	assert.Error(t, err)

	// 3. GetPersonal: callback error when getPersonalInviteRecords fails
	uCtx := testUserCtx("u-1")
	prevCA := contactusAccess
	defer func() { contactusAccess = prevCA }()
	contactusAccess = &customContactusAccess{
		runReadonlySpaceContactsTxFunc: func(ctx context.Context, user facade.UserContext, request dto4spaceus.SpaceRequest, worker func(ctx context.Context, tx dal.ReadTransaction, session SpaceContactsSession) error) error {
			return memDB.RunReadonlyTransaction(ctx, func(c context.Context, tx dal.ReadTransaction) error {
				return worker(c, tx, sessErr)
			})
		},
	}
	_, err = GetPersonal(uCtx, GetPersonalInviteRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}, InviteID: "i-loaderr"})
	assert.Error(t, err)
}

type dbWithGetErr struct {
	dal.DB
}

func (d dbWithGetErr) Get(ctx context.Context, record dalrecord.Record) error {
	return errors.New("db connection failure")
}

func TestJoinInfo_GetInviteError(t *testing.T) {
	memDB := sneatcoretesting.NewMemoryDB()
	svc := NewService(dbWithGetErr{DB: memDB})
	ctx := context.Background()
	_, err := svc.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: "1234"})
	assert.Error(t, err)
}

func TestUpdateInviteStatus_SendingToSent(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
	invSending := NewInviteEntryWithDbo("i-sending", &dbo4invitus.InviteDbo{
		Status:           dbo4invitus.InviteStatusSending,
		Pin:              "1234",
		SpaceID:          "space1",
		ToSpaceContactID: "space1:c-to",
		FromUserID:       "u-from",
		Roles:            []string{"contributor"},
		Address:          "a@b.com",
		Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}},
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: "u-from", Title: "From"}},
			To:      &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{ContactID: "c-to", Title: "To", Channel: "email", Address: "a@b.com"}},
		},
	})
	invSending.Record = dalrecord.NewRecordWithData(NewInviteKey("i-sending"), invSending.Data)
	err := updateInviteStatus(context.Background(), tx, "u-1", time.Now(), invSending, dbo4invitus.InviteStatusSent)
	assert.NoError(t, err)
}
