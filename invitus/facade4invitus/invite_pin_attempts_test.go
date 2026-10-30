package facade4invitus

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/iotest"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	attemptsSpaceID = coretypes.SpaceID("space1")
	shortPin        = "1234"
	attemptsLongPin = "123456789012345678"
)

func personalInviteForAttempts(pin string, status dbo4invitus.InviteStatus) *dbo4invitus.InviteDbo {
	return &dbo4invitus.InviteDbo{
		Pin:       pin,
		SpaceID:   attemptsSpaceID,
		Status:    status,
		CreatedAt: time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		Roles:            []string{"contributor"},
		FromUserID:       "u-from",
		ToSpaceContactID: "space1:c-to",
		Space:            &dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "Project"},
		Address:          "to@example.com",
		Message:          "come along",
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Title: "From", UserID: "u-from", ContactID: "c-from", Channel: "email", Address: "from@example.com"}},
			To:      &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Title: "To", Channel: "email", Address: "to@example.com"}},
		},
	}
}

func storeInvite(t *testing.T, db dal.DB, id string, invite *dbo4invitus.InviteDbo) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, record.NewRecordWithData(NewInviteKey(id), invite))
	}))
}

func storedInvite(t *testing.T, db dal.DB, id string) *dbo4invitus.InviteDbo {
	t.Helper()
	invite, err := GetPersonalInviteByID(context.Background(), db, id)
	require.NoError(t, err)
	return invite.Data
}

// claimSession is what a claim reads before its PIN check. Everything after that
// check is left nil on purpose: a refused attempt must not get there.
type claimSession struct {
	SpaceContactsSession
	invite *dbo4invitus.InviteDbo // stands in for the store when set
}

func (s *claimSession) Space() dbo4spaceus.SpaceEntry {
	return dbo4spaceus.NewSpaceEntryWithDbo(attemptsSpaceID, &dbo4spaceus.SpaceDbo{})
}

func (s *claimSession) SpaceModuleRecordExists() bool { return true }

func (s *claimSession) GetRecords(ctx context.Context, getter dal.ReadSession, records ...record.Record) error {
	for _, rec := range records {
		if s.invite != nil {
			*rec.Data().(*dbo4invitus.InviteDbo) = *s.invite
			rec.SetError(nil)
			continue
		}
		if err := getter.Get(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

func (s *claimSession) LoadMemberContact(context.Context, dal.ReadSession, string) (MemberContact, error) {
	return noRecordMember{}, nil
}

type noRecordMember struct{ MemberContact }

func (noRecordMember) Record() record.Record { return nil }

// claimContactusAccess runs the claim worker in a real transaction on db, or on a
// given tx. Either way it commits only when the worker returns nil, as contactus does.
type claimContactusAccess struct {
	ContactusAccess
	db      dal.DB
	tx      dal.ReadwriteTransaction
	session SpaceContactsSession
}

func (a *claimContactusAccess) RunSpaceContactsTx(
	ctx facade.ContextWithUser, _ dto4spaceus.SpaceRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error,
) error {
	if a.tx != nil {
		return worker(ctx, a.tx, a.session)
	}
	return a.db.RunReadwriteTransaction(ctx, func(_ context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, tx, a.session)
	})
}

func registerClaimAccess(t *testing.T, access ContactusAccess) {
	t.Helper()
	previous := contactusAccess
	RegisterContactusAccess(access)
	t.Cleanup(func() { RegisterContactusAccess(previous) })
}

func TestSpendInvitePinAttempt(t *testing.T) {
	ctx := context.Background()
	entry := func(pin string, failures int) InviteEntry {
		invite := personalInviteForAttempts(pin, dbo4invitus.InviteStatusPending)
		invite.PinFailures = failures
		return NewInviteEntryWithDbo("i-1", invite)
	}
	t.Run("right PIN writes nothing", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		refusal, err := spendInvitePinAttempt(ctx, tx, entry(shortPin, invitePinAttemptLimit-1), shortPin)
		assert.NoError(t, err)
		assert.NoError(t, refusal)
	})
	t.Run("wrong PIN writes the count", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		invite := entry(shortPin, 1)
		refusal, err := spendInvitePinAttempt(ctx, tx, invite, "9999")
		assert.NoError(t, err)
		assert.ErrorIs(t, refusal, ErrInvitePinDoesNotMatch)
		assert.Equal(t, 2, invite.Data.PinFailures)
	})
	t.Run("the last wrong PIN still answers as wrong", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
		refusal, err := spendInvitePinAttempt(ctx, tx, entry(shortPin, invitePinAttemptLimit-1), "9999")
		assert.NoError(t, err)
		assert.ErrorIs(t, refusal, ErrInvitePinDoesNotMatch)
	})
	t.Run("a store failure fails closed", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("store down"))
		refusal, err := spendInvitePinAttempt(ctx, tx, entry(shortPin, 0), "9999")
		assert.ErrorContains(t, err, "store down")
		assert.NoError(t, refusal, "the transaction aborts, so nothing was decided")
	})
	t.Run("used up refuses the right PIN and writes nothing", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		refusal, err := spendInvitePinAttempt(ctx, tx, entry(shortPin, invitePinAttemptLimit), shortPin)
		assert.NoError(t, err)
		assert.ErrorIs(t, refusal, ErrInviteAttemptsExceeded)
	})
	t.Run("a long PIN never counts or locks", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		refusal, err := spendInvitePinAttempt(ctx, tx, entry(attemptsLongPin, invitePinAttemptLimit), "9999")
		assert.NoError(t, err)
		assert.ErrorIs(t, refusal, ErrInvitePinDoesNotMatch)
		refusal, err = spendInvitePinAttempt(ctx, tx, entry(attemptsLongPin, invitePinAttemptLimit), attemptsLongPin)
		assert.NoError(t, err)
		assert.NoError(t, refusal)
	})
}

func TestRefusalCodes(t *testing.T) {
	assert.ErrorIs(t, ErrInviteAttemptsExceeded, facade.ErrForbidden)
	assert.Contains(t, ErrInviteAttemptsExceeded.Error(), "invite_attempts_exceeded")
	assert.ErrorIs(t, ErrInviteUnavailable, facade.ErrForbidden)
	assert.Contains(t, ErrInviteUnavailable.Error(), "invite_unavailable")
}

func TestGetSpaceJoinInfoSpendsAttempts(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	storeInvite(t, db, "i-short", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	service := NewService(db)

	_, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: shortPin})
	require.NoError(t, err, "the right PIN works while attempts remain")
	for i := 1; i <= invitePinAttemptLimit; i++ {
		_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: "9999"})
		require.ErrorIs(t, err, facade.ErrForbidden)
		require.NotErrorIs(t, err, ErrInviteAttemptsExceeded)
		assert.Equal(t, i, storedInvite(t, db, "i-short").PinFailures, "the count survives the transaction")
	}
	for _, pin := range []string{"9999", shortPin} {
		_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: pin})
		assert.ErrorIs(t, err, ErrInviteAttemptsExceeded, pin)
	}
	assert.Equal(t, invitePinAttemptLimit, storedInvite(t, db, "i-short").PinFailures, "a used-up invite takes no more writes")
}

func TestGetSpaceJoinInfoRightPinDoesNotResetTheCount(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	storeInvite(t, db, "i-short", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	service := NewService(db)

	_, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: "9999"})
	require.Error(t, err)
	_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: shortPin})
	require.NoError(t, err)
	assert.Equal(t, 1, storedInvite(t, db, "i-short").PinFailures)
}

// failingTxDB reads, but opens no transaction. An answer that does not need one
// still comes back.
type failingTxDB struct{ dal.DB }

func (failingTxDB) RunReadwriteTransaction(context.Context, dal.RWTxWorker, ...dal.TransactionOption) error {
	return errors.New("store down")
}

// txDB runs its worker on a given transaction.
type txDB struct {
	dal.DB
	tx dal.ReadwriteTransaction
}

func (db txDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, _ ...dal.TransactionOption) error {
	return worker(ctx, db.tx)
}

// failingReadDB fails the first read an unknown store error would hit.
type failingReadDB struct{ dal.DB }

func (failingReadDB) Get(context.Context, record.Record) error { return errors.New("store down") }

func TestGetSpaceJoinInfoFailsClosedOnStoreFailure(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	storeInvite(t, db, "i-1", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))

	_, err := NewService(failingReadDB{db}).GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: shortPin})
	assert.ErrorContains(t, err, "store down")
	_, err = NewService(failingTxDB{db}).GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: shortPin})
	assert.ErrorContains(t, err, "store down")
	assert.NotErrorIs(t, err, facade.ErrForbidden)
}

// The burst bypass: if only a wrong guess writes, a right one never loses its
// transaction to the wrong guesses around it. So a right short PIN writes too.
func TestVerifyInvitePinRightShortPinWritesTheSameCount(t *testing.T) {
	ctx := context.Background()
	newTx := func(t *testing.T, failures int) *mock_dal.MockReadwriteTransaction {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
			*rec.Data().(*dbo4invitus.InviteDbo) = *personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)
			rec.Data().(*dbo4invitus.InviteDbo).PinFailures = failures
			rec.SetError(nil)
			return nil
		})
		return tx
	}
	stale := NewInviteEntryWithDbo("i-1", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))

	t.Run("right", func(t *testing.T) {
		tx := newTx(t, 2)
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, _ *record.Key, updates []update.Update, _ ...dal.Precondition) error {
			require.Len(t, updates, 1)
			assert.Equal(t, 2, updates[0].Value(), "the count stays as it was")
			return nil
		})
		invite, err := verifyInvitePin(ctx, txDB{tx: tx}, stale, shortPin)
		assert.NoError(t, err)
		assert.Equal(t, 2, invite.Data.PinFailures, "the answer comes from the transaction's read")
	})
	t.Run("right, but the write loses", func(t *testing.T) {
		tx := newTx(t, 0)
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("contention"))
		_, err := verifyInvitePin(ctx, txDB{tx: tx}, stale, shortPin)
		assert.ErrorContains(t, err, "contention", "no answer without the commit")
	})
	t.Run("the transaction cannot read", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("store down"))
		_, err := verifyInvitePin(ctx, txDB{tx: tx}, stale, shortPin)
		assert.ErrorContains(t, err, "store down")
	})
	t.Run("the limit reached since the first read", func(t *testing.T) {
		tx := newTx(t, invitePinAttemptLimit) // no Update expected
		_, err := verifyInvitePin(ctx, txDB{tx: tx}, stale, shortPin)
		assert.ErrorIs(t, err, ErrInviteAttemptsExceeded)
	})
}

// A long PIN and a used-up invite are answered with no transaction to contend on.
func TestCheckInvitePinWithoutATransaction(t *testing.T) {
	ctx := context.Background()
	memory := sneatcoretesting.NewMemoryDB()
	db := failingTxDB{memory}
	storeInvite(t, memory, "i-long", personalInviteForAttempts(attemptsLongPin, dbo4invitus.InviteStatusPending))
	usedUp := personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)
	usedUp.PinFailures = invitePinAttemptLimit
	storeInvite(t, memory, "i-used-up", usedUp)

	invite, err := CheckInvitePin(ctx, db, "i-long", attemptsLongPin)
	assert.NoError(t, err)
	assert.Equal(t, attemptsLongPin, invite.Data.Pin)
	_, err = CheckInvitePin(ctx, db, "i-long", "1")
	assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
	_, err = CheckInvitePin(ctx, db, "i-used-up", shortPin)
	assert.ErrorIs(t, err, ErrInviteAttemptsExceeded)
	_, err = CheckInvitePin(ctx, db, "no-such-invite", shortPin)
	assert.True(t, record.IsNotFound(err), "%v", err)
}

func TestCheckInvitePinSpendsTheSharedBudget(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	storeInvite(t, db, "i-short", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	_, err := CheckInvitePin(ctx, db, "i-short", "9999")
	assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
	assert.Equal(t, 1, storedInvite(t, db, "i-short").PinFailures)
	invite, err := CheckInvitePin(ctx, db, "i-short", shortPin)
	assert.NoError(t, err)
	assert.Equal(t, 1, invite.Data.PinFailures)
}

// A wrong long PIN must not open a claim's transaction, which spans the Space's
// records: that is what timed out the real invitee's accept under a guess flood.
func TestClaimsRefuseAWrongLongPinWithoutATransaction(t *testing.T) {
	memory := sneatcoretesting.NewMemoryDB()
	invite := personalInviteForAttempts(attemptsLongPin, dbo4invitus.InviteStatusPending)
	invite.To.ContactID = "c-to"
	storeInvite(t, memory, "i-long", invite)
	access := &claimContactusAccess{db: failingTxDB{memory}, session: &claimSession{}}
	registerClaimAccess(t, access)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), memory), "u-1")
	personal := func(spaceID coretypes.SpaceID, pin string) error {
		_, err := ClaimPersonalInvite(ctx, ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				InviteRequest: InviteRequest{InviteID: "i-long", Pin: pin},
				Operation:     InviteClaimOperationAccept,
			},
		})
		return err
	}

	assert.ErrorIs(t, personal(attemptsSpaceID, "9999"), ErrInvitePinDoesNotMatch)
	assert.ErrorContains(t, personal(attemptsSpaceID, attemptsLongPin), "store down", "the right PIN goes on to the transaction")
	assert.ErrorContains(t, personal("otherspace", "9999"), "store down", "a wrong space is the transaction's refusal, as before")

	service := NewService(failingTxDB{memory})
	generic := func(pin string) error {
		_, err := service.ClaimInvite(facade.NewContextWithUserID(context.Background(), "u-1"), ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-long", Pin: pin},
			Operation:     InviteClaimOperationDecline,
		})
		return err
	}
	assert.ErrorIs(t, generic("9999"), ErrInvitePinDoesNotMatch)
	assert.ErrorContains(t, generic(attemptsLongPin), "store down")
}

func TestGetSpaceJoinInfoRefusesFinishedInvites(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	for _, tt := range []struct {
		name    string
		status  dbo4invitus.InviteStatus
		expires time.Time
	}{
		{name: "revoked", status: dbo4invitus.InviteStatusRevoked},
		{name: "accepted", status: dbo4invitus.InviteStatusAccepted},
		{name: "declined", status: dbo4invitus.InviteStatusDeclined},
		{name: "expired status", status: dbo4invitus.InviteStatusExpired},
		{name: "expired time", status: dbo4invitus.InviteStatusPending, expires: past},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			ctx := context.Background()
			invite := personalInviteForAttempts(shortPin, tt.status)
			invite.Expires = tt.expires
			storeInvite(t, db, "i-1", invite)
			service := NewService(db)

			response, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: shortPin})
			assert.ErrorIs(t, err, ErrInviteUnavailable)
			assert.Equal(t, JoinInfoResponse{}, response, "no invitee details")

			_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-1", Pin: "9999"})
			assert.NotErrorIs(t, err, ErrInviteUnavailable, "without the PIN the state stays unknown")
			assert.ErrorIs(t, err, facade.ErrForbidden)
		})
	}
}

func TestGetSpaceJoinInfoLiveStatusesStillAnswer(t *testing.T) {
	future := time.Now().Add(time.Hour)
	// The memory store refuses to write the legacy statuses, so those are read
	// directly; they are what production still holds.
	for _, status := range dbo4invitus.PendingLikeInviteStatuses() {
		assert.True(t, isInviteLiveForJoinInfo(&dbo4invitus.InviteDbo{Status: status, Expires: future}, time.Now()), status)
	}
	for _, status := range []dbo4invitus.InviteStatus{
		dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSending, dbo4invitus.InviteStatusSent,
	} {
		db := sneatcoretesting.NewMemoryDB()
		invite := personalInviteForAttempts(shortPin, status)
		invite.Expires = future
		storeInvite(t, db, "i-1", invite)
		response, err := NewService(db).GetSpaceJoinInfo(context.Background(), JoinInfoRequest{InviteID: "i-1", Pin: shortPin})
		require.NoError(t, err, status)
		assert.Equal(t, "to@example.com", response.Invite.To.Address, status)
	}
}

// DataTug's join page sends a member who reopens their link to the project, which
// takes spaceID from join_info. It gets that and nothing about the invitee.
func TestGetSpaceJoinInfoAcceptedGatedInviteIsReducedNotRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	invite := personalInviteForAttempts(attemptsLongPin, dbo4invitus.InviteStatusAccepted)
	invite.Gate = testInviteGate
	storeInvite(t, db, "i-1", invite)

	response, err := NewService(db).GetSpaceJoinInfo(context.Background(), JoinInfoRequest{InviteID: "i-1", Pin: attemptsLongPin})
	require.NoError(t, err)
	assert.Equal(t, attemptsSpaceID, response.SpaceID)
	assert.Equal(t, "Project", response.Space.Title)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, response.Invite.Status)
	assert.Equal(t, "From", response.Invite.From.Title)
	assert.Empty(t, response.Invite.From.Address)
	assert.Empty(t, response.Invite.From.UserID)
	assert.Nil(t, response.Invite.To)
	assert.Nil(t, response.Member)
	assert.Empty(t, response.Invite.Message)

	t.Run("without a space brief", func(t *testing.T) {
		invite := personalInviteForAttempts(attemptsLongPin, dbo4invitus.InviteStatusAccepted)
		invite.Gate = testInviteGate
		invite.Space = nil
		assert.Equal(t, attemptsSpaceID, acceptedInviteJoinInfo(invite).SpaceID)
	})
	for _, tt := range []struct {
		name, pin, gate string
		status          dbo4invitus.InviteStatus
	}{
		{name: "a short PIN is refused", pin: shortPin, gate: testInviteGate, status: dbo4invitus.InviteStatusAccepted},
		{name: "an ungated invite is refused", pin: attemptsLongPin, status: dbo4invitus.InviteStatusAccepted},
		{name: "revoked gated is refused", pin: attemptsLongPin, gate: testInviteGate, status: dbo4invitus.InviteStatusRevoked},
	} {
		t.Run(tt.name, func(t *testing.T) {
			invite := personalInviteForAttempts(tt.pin, tt.status)
			invite.Gate = tt.gate
			assert.False(t, isReopenableAcceptedInvite(invite))
		})
	}
}

// A mass invite has no `to`: this was a nil dereference behind a right PIN, so a
// 500 against a 403 told a guesser the PIN was right.
func TestGetSpaceJoinInfoRefusesMassInviteWhateverThePin(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	invite := personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)
	invite.Type = dbo4invitus.InviteTypeMass
	invite.To = nil
	invite.ToSpaceContactID = ""
	invite.Address = ""
	storeInvite(t, db, "i-mass", invite)
	for _, pin := range []string{shortPin, "9999"} {
		_, err := NewService(db).GetSpaceJoinInfo(context.Background(), JoinInfoRequest{InviteID: "i-mass", Pin: pin})
		assert.ErrorIs(t, err, ErrInviteUnavailable, pin)
	}
	assert.Zero(t, storedInvite(t, db, "i-mass").PinFailures)
}

func TestClaimInviteSharesTheBudget(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	storeInvite(t, db, "i-short", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	service := NewService(db)
	userCtx := facade.NewContextWithUserID(ctx, "u-1")
	claim := func(pin string) error {
		_, err := service.ClaimInvite(userCtx, ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-short", Pin: pin},
			Operation:     InviteClaimOperationDecline,
		})
		return err
	}

	for i := 0; i < invitePinAttemptLimit-1; i++ {
		_, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: "9999"})
		require.Error(t, err)
	}
	require.ErrorIs(t, claim("9999"), ErrInvitePinDoesNotMatch)
	assert.Equal(t, invitePinAttemptLimit, storedInvite(t, db, "i-short").PinFailures)
	assert.ErrorIs(t, claim(shortPin), ErrInviteAttemptsExceeded)
	assert.Equal(t, dbo4invitus.InviteStatusPending, storedInvite(t, db, "i-short").Status, "the refused claim changed nothing")
}

func TestClaimPersonalInviteSharesTheBudget(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	invite := personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)
	invite.To.ContactID = "c-to"
	invite.ToSpaceContactID = "space1:c-to"
	storeInvite(t, db, "i-short", invite)
	service := NewService(db)

	registerClaimAccess(t, &claimContactusAccess{db: db, session: &claimSession{}})

	claim := func(spaceID coretypes.SpaceID, pin string, op InviteClaimOperation) error {
		_, err := ClaimPersonalInvite(facade.NewContextWithUserID(ctx, "u-attacker"), ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				InviteRequest: InviteRequest{InviteID: "i-short", Pin: pin},
				Operation:     op,
			},
		})
		return err
	}

	require.ErrorIs(t, claim("otherspace", "9999", InviteClaimOperationAccept), ErrInviteSpaceDoesNotMatch)
	assert.Zero(t, storedInvite(t, db, "i-short").PinFailures, "a wrong space spends no attempt")

	operations := []InviteClaimOperation{InviteClaimOperationAccept, InviteClaimOperationDecline}
	for i := 1; i < invitePinAttemptLimit; i++ {
		require.ErrorIs(t, claim(attemptsSpaceID, "9999", operations[i%2]), ErrInvitePinDoesNotMatch, strconv.Itoa(i))
		assert.Equal(t, i, storedInvite(t, db, "i-short").PinFailures, "the refusal must not roll the count back")
	}
	_, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: "9999"})
	require.ErrorIs(t, err, facade.ErrForbidden)
	for _, op := range operations {
		assert.ErrorIs(t, claim(attemptsSpaceID, shortPin, op), ErrInviteAttemptsExceeded, string(op))
	}
	_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-short", Pin: shortPin})
	assert.ErrorIs(t, err, ErrInviteAttemptsExceeded)
	assert.Equal(t, dbo4invitus.InviteStatusPending, storedInvite(t, db, "i-short").Status)
}

func TestClaimPersonalInviteFailsClosedWhenTheCountCannotBeWritten(t *testing.T) {
	invite := personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)
	invite.To.ContactID = "c-to"
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("store down"))
	registerClaimAccess(t, &claimContactusAccess{tx: tx, session: &claimSession{invite: invite}})

	_, err := ClaimPersonalInvite(facade.NewContextWithUserID(context.Background(), "u-1"), ClaimPersonalInviteRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: attemptsSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-1", Pin: "9999"},
			Operation:     InviteClaimOperationAccept,
		},
	})
	assert.ErrorContains(t, err, "store down")
	assert.NotErrorIs(t, err, ErrInvitePinDoesNotMatch)
}

// Past the PIN check the older refusals still apply, once the PIN has proved it.
func TestClaimPersonalInviteStillRefusesAnInviteClaimedByAnother(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	invite := personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusAccepted)
	invite.To.ContactID = "c-to"
	invite.To.UserID = "u-first"
	storeInvite(t, db, "i-1", invite)
	registerClaimAccess(t, &claimContactusAccess{db: db, session: &claimSession{}})

	_, err := ClaimPersonalInvite(facade.NewContextWithUserID(context.Background(), "u-second"), ClaimPersonalInviteRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: attemptsSpaceID},
		ClaimInviteRequest: ClaimInviteRequest{
			InviteRequest: InviteRequest{InviteID: "i-1", Pin: shortPin},
			Operation:     InviteClaimOperationAccept,
		},
	})
	assert.ErrorIs(t, err, ErrInviteClaimedByAnother)
}

// claimInviteTx keeps its own check, so it is safe whatever calls it.
func TestClaimInviteTxRefusesAWrongPin(t *testing.T) {
	invite := NewInviteEntryWithDbo("i-1", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
	err := claimInviteTx(context.Background(), tx, time.Now(), "u-1", invite, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-1", Pin: "9999"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
}

// join_info no longer calls this, but game adapters in other repositories do.
func TestCreateMassInviteMintsThePinWhateverTheCallerSent(t *testing.T) {
	newRequest := func(pin string) CreateMassInviteRequest {
		invite := personalInviteForAttempts(pin, dbo4invitus.InviteStatusPending)
		invite.Type = dbo4invitus.InviteTypeMass
		invite.To, invite.ToSpaceContactID, invite.Address, invite.SpaceID, invite.Space = nil, "", "", "", nil
		return CreateMassInviteRequest{Invite: *invite}
	}
	clientInfo := func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	}
	ctx := facade.NewContextWithUserID(context.Background(), "u-from")
	service := NewService(sneatcoretesting.NewMemoryDB())

	for _, sent := range []string{"", "1"} {
		request := newRequest(sent)
		require.NoError(t, request.Validate(), "a caller need not send a PIN")
		assert.Equal(t, sent, request.Invite.Pin, "validating does not touch the request")
		response, err := service.CreateMassInvite(ctx, request, clientInfo)
		require.NoError(t, err)
		assert.Regexp(t, longPinPattern, response.Invite.Data.Pin)
	}

	setInvitePinEntropy(t, iotest.ErrReader(errors.New("no entropy")))
	_, err := service.CreateMassInvite(ctx, newRequest(""), clientInfo)
	assert.ErrorContains(t, err, "no entropy")
}

func TestInviteSmsCarriesThePinOnlyInItsLink(t *testing.T) {
	text := InviteSmsText(context.Background(), InviteToSend{InviteID: "i-1", SpaceType: "group", Pin: attemptsLongPin})
	assert.Contains(t, text, "#pin="+attemptsLongPin)
	assert.NotContains(t, text, "(PIN:")
}

func TestGetInviteByIDReadsTheInvite(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	storeInvite(t, db, "i-1", personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending))
	invite, _, err := GetInviteByID(context.Background(), db, "i-1")
	require.NoError(t, err)
	assert.Equal(t, shortPin, invite.Pin)
}
