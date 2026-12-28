package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func hextlersInviteReq() contract4invitus.HextlersHostingInviteIssue {
	created := time.Date(2026, 12, 28, 12, 0, 0, 123456000, time.UTC)
	return contract4invitus.HextlersHostingInviteIssue{
		Code:       contract4invitus.HextlersHostingInviteCode([24]byte{0x34, 0x98, 0xe9}),
		FromUserID: "test-owner", Address: "Sam+tag@bücher.example", Days: 37,
		CreatedAt: created, Expires: created.AddDate(0, 0, 60),
	}
}

func testIssueHostingInvite(ctx context.Context, db dal.DB, req contract4invitus.HextlersHostingInviteIssue) (contract4invitus.HextlersHostingInvite, error) {
	var receipt contract4invitus.HextlersHostingInvite
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		receipt, err = (HextlersHostingInvites{}).Issue(ctx, tx, req)
		return err
	})
	if err != nil {
		return contract4invitus.HextlersHostingInvite{}, err
	}
	return receipt, nil
}

// specscore:verifies https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#ac:hextlers-issue-recovery
func TestHextlersHostingInviteTransactionAndReplay(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	req := hextlersInviteReq()
	port := HextlersHostingInvites{}

	fault := &reservedInviteFaultDB{DB: db, lose: true}
	first, err := testIssueHostingInvite(ctx, fault, req)
	require.ErrorContains(t, err, "committed reply lost")
	require.Zero(t, first)

	loaded, err := port.Read(ctx, db, req.Code)
	require.NoError(t, err)
	require.Equal(t, contract4invitus.HextlersHostingInvite{HextlersHostingInviteIssue: req}, loaded)
	entry := NewInviteEntry(req.Code)
	require.NoError(t, db.Get(ctx, entry.Record))
	require.Equal(t, NewInviteKey(req.Code), entry.Record.Key())
	require.Equal(t, "invitus", entry.Key.Parent().ID)
	require.Equal(t, "ext", entry.Key.Parent().Collection())
	require.Equal(t, "test", entry.Data.Environment)
	require.Equal(t, dbo4invitus.TargetTypeHextlersHostDays, entry.Data.TargetType)
	require.Equal(t, 1, entry.Data.Limit)
	require.NoError(t, entry.Data.Validate())

	entry.Data.Status = dbo4invitus.InviteStatusAccepted
	entry.Data.Claimed, entry.Data.Sent, entry.Data.ToUserID = req.CreatedAt.Add(time.Minute), req.CreatedAt.Add(time.Second), "test-recipient"
	claimHash, err := contract4invitus.HextlersClaimAttemptHash(req,
		contract4invitus.HextlersClaimIdentity{UID: entry.Data.ToUserID, Space: "test_personal", VerifiedEmail: req.Address, ObservedAt: req.CreatedAt, IdentityUntil: req.Expires},
		contract4invitus.HextlersClaimWindow{SnapshotAt: req.CreatedAt})
	require.NoError(t, err)
	entry.Data.HostClaim = &dbo4invitus.HextlersClaim{
		AttemptHash: claimHash, UID: entry.Data.ToUserID, Space: "test_personal",
		ObservedAt: req.CreatedAt, IdentityUntil: req.Expires, SnapshotAt: req.CreatedAt,
		From: entry.Data.Claimed, Until: entry.Data.Claimed.AddDate(0, 0, req.Days),
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}))
	replayReq := req
	replayReq.Address = "  Sam+tag@XN--BCHER-KVA.EXAMPLE\t"
	replayReq.CreatedAt = req.CreatedAt.In(time.FixedZone("test-shift", 3600))
	replayReq.Expires = req.Expires.In(replayReq.CreatedAt.Location())
	receipt, err := testIssueHostingInvite(ctx, &reservedInviteFaultDB{DB: db, insertErr: errors.New("replay must be read only")}, replayReq)
	require.NoError(t, err)
	require.Equal(t, req, receipt.HextlersHostingInviteIssue)
	require.Equal(t, "test-recipient", receipt.ToUserID)
	require.Equal(t, entry.Data.Sent, receipt.Sent)
	require.Equal(t, entry.Data.Claimed, receipt.Claimed)

	for name, mutate := range map[string]func(*contract4invitus.HextlersHostingInviteIssue){
		"issuer":  func(v *contract4invitus.HextlersHostingInviteIssue) { v.FromUserID = "other-owner" },
		"address": func(v *contract4invitus.HextlersHostingInviteIssue) { v.Address = "sam+tag@bücher.example" },
		"days":    func(v *contract4invitus.HextlersHostingInviteIssue) { v.Days++ },
		"created": func(v *contract4invitus.HextlersHostingInviteIssue) { v.CreatedAt = v.CreatedAt.Add(-time.Second) },
		"expiry":  func(v *contract4invitus.HextlersHostingInviteIssue) { v.Expires = v.Expires.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := req
			mutate(&changed)
			refused, err := testIssueHostingInvite(ctx, db, changed)
			require.ErrorIs(t, err, contract4invitus.ErrHextlersHostingInviteConflict)
			require.Zero(t, refused)
			unchanged, err := port.Read(ctx, db, req.Code)
			require.NoError(t, err)
			require.Equal(t, receipt, unchanged)
		})
	}
}

func TestHextlersHostingInviteRefusesMissingMismatchedAndInvalidStorage(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	port := HextlersHostingInvites{}
	input := hextlersInviteReq()
	for _, code := range []string{"ordinary-code", "hi_short", input.Code[:len(input.Code)-1] + "/", input.Code} {
		receipt, err := port.Read(ctx, db, code)
		require.True(t, record.IsNotFound(err), "%v", err)
		require.Zero(t, receipt)
	}
	for field, mutate := range map[string]func(*contract4invitus.HextlersHostingInviteIssue){
		"code":    func(v *contract4invitus.HextlersHostingInviteIssue) { v.Code = "ordinary-code" },
		"days":    func(v *contract4invitus.HextlersHostingInviteIssue) { v.Days = 0 },
		"address": func(v *contract4invitus.HextlersHostingInviteIssue) { v.Address += "\r\n" },
	} {
		t.Run(field, func(t *testing.T) {
			bad := input
			mutate(&bad)
			receipt, err := testIssueHostingInvite(ctx, db, bad)
			require.Error(t, err)
			require.Zero(t, receipt)
		})
	}
	storageError := errors.New("simulated storage error at " + input.Code + " for " + input.Address)
	for _, fault := range []*reservedInviteFaultDB{{DB: db, getErr: storageError}, {DB: db, insertErr: storageError}} {
		receipt, err := testIssueHostingInvite(ctx, fault, input)
		require.ErrorIs(t, err, storageError)
		require.NotContains(t, err.Error(), input.Code)
		require.NotContains(t, err.Error(), input.Address)
		require.Zero(t, receipt)
	}

	failedRead, err := port.Read(ctx, dbWithGetErr{DB: db}, input.Code)
	require.ErrorContains(t, err, "invitation storage failed")
	require.Zero(t, failedRead)

	legacy := spacelessInvite()
	legacy.Created.Client = remoteClientInfo()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, NewInviteEntryWithDbo(input.Code, &legacy).Record)
	}))
	assertConflict := func() {
		t.Helper()
		refused, err := port.Read(ctx, db, input.Code)
		require.True(t, record.IsNotFound(err), "%v", err)
		require.Zero(t, refused)
		refused, err = testIssueHostingInvite(ctx, db, input)
		require.ErrorIs(t, err, contract4invitus.ErrHextlersHostingInviteConflict)
		require.Zero(t, refused)
	}
	assertConflict()

	legacy.TargetType = dbo4invitus.TargetTypeHextlersHostDays
	legacy.Environment = "live"
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(NewInviteKey(input.Code), &legacyInviteDbo{InviteDbo: legacy}))
	}))
	assertConflict()
}

// specscore:verifies https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#ac:hextlers-generic-invisibility
func TestHextlersHostingInviteGenericPathsRefuseAllPrivateMarkers(t *testing.T) {
	ctx := testUserCtx("test-recipient")
	db := sneatcoretesting.NewMemoryDB()
	svc := NewService(db)
	input := hextlersInviteReq()
	_, err := testIssueHostingInvite(ctx, db, input)
	require.NoError(t, err)

	malformed := personalProbeInvite(revokeSpaceID)
	malformed.Address = input.Address
	malformed.Status = dbo4invitus.InviteStatusPending
	malformed.TargetType = dbo4invitus.TargetTypeHextlersHostDays
	malformed.TargetIDs = []string{"visible-target"}
	malformed.InlineQueryID = "private-query-target"
	environment := malformed
	environment.TargetType = "user"
	environment.Environment = "test"
	environment.InlineQueryID = "private-query-environment"
	privateRecords := []record.Record{
		record.NewRecordWithData(NewInviteKey("old-target-id"), &legacyInviteDbo{InviteDbo: malformed}),
		record.NewRecordWithData(NewInviteKey("old-environment-id"), &legacyInviteDbo{InviteDbo: environment}),
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, privateRecords)
	}))

	previousAccess, previousEmail, previousSMS := contactusAccess, SendInviteEmail, SendInviteSms
	t.Cleanup(func() { contactusAccess, SendInviteEmail, SendInviteSms = previousAccess, previousEmail, previousSMS })
	forbiddenDelivery := func(context.Context, InviteToSend) (string, error) {
		t.Error("generic delivery reached the port for a private invitation")
		return "", errors.New("unexpected delivery")
	}
	SendInviteEmail, SendInviteSms = forbiddenDelivery, forbiddenDelivery
	session := &sessionWithExistingSpace{exists: true}
	contactusAccess = &customContactusAccess{
		runReadonlySpaceContactsTxFunc: func(ctx context.Context, _ facade.UserContext, _ dto4spaceus.SpaceRequest, worker func(context.Context, dal.ReadTransaction, SpaceContactsSession) error) error {
			return db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
				return worker(ctx, tx, session)
			})
		},
		runSpaceContactsTxFunc: func(ctx facade.ContextWithUser, _ dto4spaceus.SpaceRequest, worker func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error) error {
			return db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return worker(facade.NewContextWithUser(txCtx, ctx.User()), tx, session)
			})
		},
	}

	for _, id := range []string{input.Code, "old-target-id", "old-environment-id"} {
		t.Run(id, func(t *testing.T) {
			data, raw, err := GetInviteByID(ctx, db, id)
			require.True(t, record.IsNotFound(err), "%v", err)
			require.Nil(t, data)
			require.Nil(t, raw)
			entry, err := GetPersonalInviteByID(ctx, db, id)
			require.True(t, record.IsNotFound(err), "%v", err)
			require.Zero(t, entry)
			preview, err := svc.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: id, Pin: "1234"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), input.Code)
			require.NotContains(t, err.Error(), input.Address)
			require.Zero(t, preview)

			personal, err := GetPersonal(ctx, GetPersonalInviteRequest{InviteID: id, SpaceRequest: spaceRequest()})
			require.ErrorIs(t, err, errPersonalInviteUnavailable)
			require.Zero(t, personal)
			for _, operation := range []InviteClaimOperation{InviteClaimOperationAccept, InviteClaimOperationDecline} {
				claim := ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: id, Pin: "1234"}, Operation: operation}
				entry, err = svc.ClaimInvite(ctx, claim)
				require.True(t, record.IsNotFound(err), "%v", err)
				require.Zero(t, entry)
				response, err := ClaimPersonalInvite(ctx, ClaimPersonalInviteRequest{SpaceRequest: spaceRequest(), ClaimInviteRequest: claim})
				require.ErrorIs(t, err, errPersonalInviteUnavailable)
				require.Zero(t, response.Invite)
			}
			entry, err = svc.SetInviteStatus(ctx, id, "", dbo4invitus.InviteStatusSent)
			require.True(t, record.IsNotFound(err), "%v", err)
			require.Zero(t, entry)

			stored := NewInviteEntry(id)
			require.NoError(t, db.Get(ctx, stored.Record))
			msgID, err := sendInviteEmail(ctx, stored)
			require.ErrorIs(t, err, errPersonalInviteUnavailable)
			require.Empty(t, msgID)
			msgID, err = sendInviteSms(ctx, stored)
			require.ErrorIs(t, err, errPersonalInviteUnavailable)
			require.Empty(t, msgID)
			require.ErrorIs(t, validateInviteIsClaimableAsPersonal(stored), errPersonalInviteUnavailable)
			require.ErrorIs(t, refuseClaim(*stored.Data, "test-recipient", input.CreatedAt, ClaimInviteRequest{InviteRequest: InviteRequest{InviteID: id}}), record.ErrRecordNotFound)
			require.ErrorIs(t, updateInviteStatus(ctx, nil, "test-recipient", input.CreatedAt, stored, dbo4invitus.InviteStatusSent), errPersonalInviteUnavailable)
			require.ErrorIs(t, revokeInvite(ctx, nil, stored), errPersonalInviteUnavailable)
			require.Equal(t, dbo4invitus.InviteStatusPending, stored.Data.Status)
			_, _, err = getPersonalInviteRecords(ctx, db, session, id)
			require.ErrorIs(t, err, errPersonalInviteUnavailable)
			_, err = getRevocableSpaceInvite(ctx, db, revokeSpaceID, id)
			require.ErrorIs(t, err, facade.ErrBadRequest)
		})
	}
	for _, query := range []string{"private-query-target", "private-query-environment"} {
		invite, err := GetInviteByInlineQueryID(ctx, db, query)
		require.True(t, record.IsNotFound(err), "%v", err)
		require.Zero(t, invite)
	}
	for _, target := range []string{dbo4invitus.TargetTypeHextlersHostDays, "user"} {
		invites, err := svc.ListInvitesByTargetID(ctx, target, "visible-target", 100)
		require.NoError(t, err)
		require.Empty(t, invites)
		pending, err := svc.GetPendingInviteForTarget(ctx, malformed.FromUserID, string(revokeSpaceID), target, "visible-target")
		require.NoError(t, err)
		require.Zero(t, pending)
	}
	spaceInvites, err := queryPendingSpaceInvites(ctx, db, revokeSpaceID, 100)
	require.NoError(t, err)
	require.Empty(t, spaceInvites)

	stored := NewInviteEntry(input.Code)
	require.NoError(t, db.Get(ctx, stored.Record))
	genericRequest := CreateMassInviteRequest{Invite: *stored.Data}
	_, err = svc.CreateMassInvite(ctx, genericRequest, nil)
	require.ErrorContains(t, err, "unsupported invitation")
	reservedCode, err := NewMassInviteID()
	require.NoError(t, err)
	_, err = svc.CreateMassInviteWithID(ctx, reservedCode, genericRequest, nil)
	require.ErrorContains(t, err, "unsupported invitation")
}
