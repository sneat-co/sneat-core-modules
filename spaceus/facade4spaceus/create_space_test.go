package facade4spaceus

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
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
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
	"github.com/strongo/validation"
	"go.uber.org/mock/gomock"
)

func TestCreateSpace(t *testing.T) { // TODO: Implement unit tests
	ctx := context.Background()
	user := facade.NewUserContext("TestUser")

	setupMockDb := func(insertMultiTimes int) facade.ContextWithUser {
		mockCtrl := gomock.NewController(t)
		db := mock_dal.NewMockBackend(mockCtrl)
		db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
		tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		assertContextWithDeadLine := gomock.Cond(func(x context.Context) bool {
			_, ok := x.Deadline()
			return ok
		})
		tx.EXPECT().Get(assertContextWithDeadLine, gomock.Any()).DoAndReturn(func(ctx context.Context, record dalrecord.Record) error {
			switch record.Key().Collection() {
			case dbo4userus.UsersCollection:
				record.SetError(nil)
				userDto := record.Data().(*dbo4userus.UserDbo)
				userDto.CountryID = "--"
				userDto.Status = "active"
				userDto.Gender = dbmodels.GenderMale
				userDto.AgeGroup = dbmodels.AgeGroupAdult
				userDto.Type = briefs4contactus.ContactTypePerson
				userDto.Names = &person.NameFields{
					FirstName: "1st",
					LastName:  "Lastnameoff",
				}
				userDto.Created = dbmodels.CreatedInfo{
					Client: dbmodels.RemoteClientInfo{
						HostOrApp:  "sneat.app",
						RemoteAddr: "127.0.0.1",
					},
				}
				return nil
			default:
				err := dalrecord.ErrRecordNotFound
				record.SetError(err)
				return err
			}
		}).AnyTimes()
		tx.EXPECT().Insert(assertContextWithDeadLine, gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
			return nil
		}).AnyTimes()
		if insertMultiTimes > 0 {
			tx.EXPECT().InsertMulti(assertContextWithDeadLine, gomock.Any()).DoAndReturn(func(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
				return nil
			}).Times(insertMultiTimes)
		}
		tx.EXPECT().Update(assertContextWithDeadLine, gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
			return nil
		}).AnyTimes()
		db.EXPECT().RunReadwriteTransaction(assertContextWithDeadLine, gomock.Any()).DoAndReturn(func(ctx context.Context, worker func(ctx context.Context, tx dal.ReadwriteTransaction) error, o ...dal.TransactionOption) error {
			return worker(ctx, tx)
		}).AnyTimes()

		return facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(db)), user)
	}

	t.Run("error on bad request", func(t *testing.T) {
		ctxWithUser := setupMockDb(0)
		fakeContributor := &fakeContactusSpaceContributor{}
		registerContributorForTest(t, fakeContributor)
		result, err := CreateSpace(ctxWithUser, dto4spaceus.CreateSpaceRequest{})
		assert.Error(t, err)
		assert.Equal(t, coretypes.SpaceID(""), result.Space.ID)
		assert.False(t, fakeContributor.called)
	})

	t.Run("user's 1st space", func(t *testing.T) {
		ctxWithUser := setupMockDb(1)
		fakeContributor := &fakeContactusSpaceContributor{}
		registerContributorForTest(t, fakeContributor)

		result, err := CreateSpace(ctxWithUser, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily})
		assert.Nil(t, err)

		assert.NotEqual(t, coretypes.SpaceID(""), result.Space.ID)
		assert.Nil(t, result.Space.Data.Validate())
		assert.Equal(t, 1, len(result.Space.Data.UserIDs))
		assert.Equal(t, 1, result.Space.Data.Version)
		assert.True(t, fakeContributor.called)
		assert.Equal(t, result.Space.ID, fakeContributor.gotSpaceID)
	})

	t.Run("group space", func(t *testing.T) {
		ctxWithUser := setupMockDb(1)
		fakeContributor := &fakeContactusSpaceContributor{}
		registerContributorForTest(t, fakeContributor)

		result, err := CreateSpace(ctxWithUser, dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeGroup,
			GroupKind: const4spaceus.GroupKindHousemates,
			Title:     "Friday regulars",
		})
		require.NoError(t, err)
		require.True(t, result.Created)
		require.Equal(t, coretypes.SpaceType(coretypes.SpaceTypeGroup), result.Space.Data.Type)
		require.Equal(t, const4spaceus.GroupKindHousemates, result.Space.Data.GroupKind)
		require.Empty(t, result.Space.Data.Modules, "group kind is metadata and must not enable modules")
		userBrief := result.User.Data.GetUserSpaceInfoByID(result.Space.ID)
		require.NotNil(t, userBrief)
		require.Equal(t, const4spaceus.GroupKindHousemates, userBrief.GroupKind)
		require.ElementsMatch(t, []string{"member", "creator", "owner", "contributor"}, userBrief.Roles)
		require.True(t, fakeContributor.called)
	})

}

func TestCreateSpaceRejectsInvalidRequestBeforePersistence(t *testing.T) {
	tests := []struct {
		name      string
		request   dto4spaceus.CreateSpaceRequest
		wantField string
	}{
		{name: "empty_type", request: dto4spaceus.CreateSpaceRequest{}, wantField: "type"},
		{name: "system", request: dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeSystem, Title: "Games"}, wantField: "type"},
		{name: "group_without_title", request: dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup}, wantField: "title"},
		{name: "unknown", request: dto4spaceus.CreateSpaceRequest{Type: "unknown", Title: "Friday regulars"}, wantField: "type"},
		{name: "friends", request: dto4spaceus.CreateSpaceRequest{Type: "friends", Title: "Friday regulars"}, wantField: "type"},
		{name: "private", request: dto4spaceus.CreateSpaceRequest{Type: "private", Title: "Friday regulars"}, wantField: "type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Deliberately omit a datastore from the context. A validation failure must
			// return before CreateSpace attempts to start its persistence transaction.
			ctx := facade.NewContextWithUserID(context.Background(), "creator-1")

			_, err := CreateSpace(ctx, tt.request)
			require.Error(t, err)
			require.True(t, validation.IsBadRequestError(err), "err = %v", err)
			validation.MustBeFieldError(t, err, tt.wantField)
		})
	}
}

// fakeContactusSpaceContributor is a test double for ContactusSpaceContributor so that
// spaceus tests stay decoupled from the contactus module.
type fakeContactusSpaceContributor struct {
	called     bool
	callCount  int
	gotSpaceID coretypes.SpaceID
}

func (f *fakeContactusSpaceContributor) BuildSpaceCreationRecords(
	spaceID coretypes.SpaceID,
	_ string,
	_ briefs4contactus.ContactBrief,
	_ time.Time,
	_ string,
) ([]dalrecord.Record, error) {
	f.called = true
	f.callCount++
	f.gotSpaceID = spaceID
	rec := dalrecord.NewRecordWithData(dalrecord.NewKeyWithID("contactus", "contactus"), &struct{}{})
	rec.MarkAsChanged()
	rec.SetError(nil)
	return []dalrecord.Record{rec}, nil
}

func TestCreateSpaceIsIdempotentByCallerRequestID(t *testing.T) {
	const userID = "creator-1"
	db := sneatcoretesting.NewMemoryDB()
	userData := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderUnknown,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Creator"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	userData.CountryID = with.UnknownCountryID
	user := dbo4userus.NewUserEntryWithDbo(userID, userData)
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		},
	))

	contributor := &fakeContactusSpaceContributor{}
	registerContributorForTest(t, contributor)
	ctx := facade.NewContextWithUserID(
		facade.WithSneatDB(context.Background(), db),
		userID,
	)
	request := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeGroup,
		GroupKind: const4spaceus.GroupKindHousemates,
		Title:     "United",
		RequestID: "telegram:chat-1:wizard-2",
	}

	first, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.True(t, first.Created)
	second, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.False(t, second.Created)

	require.Equal(t, first.Space.ID, second.Space.ID)
	require.Equal(t, idempotentSpaceID(userID, request.RequestID), first.Space.ID)
	require.Equal(t, 1, contributor.callCount)
	require.Equal(t, []string{userID}, second.Space.Data.UserIDs)
	userBrief := second.User.Data.GetUserSpaceInfoByID(second.Space.ID)
	require.NotNil(t, userBrief)
	require.Equal(t, const4spaceus.GroupKindHousemates, second.Space.Data.GroupKind)
	require.Equal(t, const4spaceus.GroupKindHousemates, userBrief.GroupKind)
}

func TestCreateSpaceRejectsRequestIDReuseWithDifferentPayload(t *testing.T) {
	userData := &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{},
	}
	user := dbo4userus.NewUserEntryWithDbo("creator-1", userData)
	request := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeGroup,
		Title:     "Different",
		RequestID: "same-request",
	}
	spaceID := idempotentSpaceID(user.ID, request.RequestID)
	user.Data.SetSpaceBrief(spaceID, &dbo4userus.UserSpaceBrief{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "Original",
			Status: dbmodels.StatusActive,
		},
		UserContactID: "creator-contact",
		Roles:         []string{"owner"},
	})
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{user.ID}))
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Title = "Original"
	space.Data.CreatedBy = user.ID

	err := validateIdempotentSpaceReplay(request, user, space)
	require.Error(t, err)
	require.ErrorIs(t, err, facade.ErrBadRequest)
}

func TestValidateIdempotentSpaceReplay_RequestIDReusedCode(t *testing.T) {
	userData := &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{},
	}
	user := dbo4userus.NewUserEntryWithDbo("creator-1", userData)
	request := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeGroup,
		Title:     "Renamed Title",
		RequestID: "req-reused-1",
	}
	spaceID := idempotentSpaceID(user.ID, request.RequestID)
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{user.ID}))
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Title = "Original Title"
	space.Data.CreatedBy = user.ID

	err := validateIdempotentSpaceReplay(request, user, space)
	require.Error(t, err)
	assert.True(t, errors.Is(err, facade.ErrBadRequest))
	assert.True(t, strings.HasPrefix(err.Error(), "request_id_reused: "), "got %q", err.Error())
	assert.Contains(t, err.Error(), `requestID "req-reused-1" was already used for a different space creation request`)
	assert.True(t, errors.Is(err, ErrCreateSpaceRequestIDReused))
}

func TestCreateSpaceRefusal(t *testing.T) {
	err := NewCreateSpaceRequestIDReusedError("req-1")
	assert.Equal(t, CreateSpaceCodeRequestIDReused, ErrCreateSpaceRequestIDReused.Error())
	assert.True(t, errors.Is(err, ErrCreateSpaceRequestIDReused))
	assert.True(t, errors.Is(err, NewCreateSpaceRequestIDReusedError("req-other")))
	assert.False(t, errors.Is(err, &CreateSpaceRefusal{Code: "other_code"}))
	assert.False(t, errors.Is(err, (*CreateSpaceRefusal)(nil)))
	assert.False(t, errors.Is(err, errors.New("other")))
}

func TestCreateSpaceRejectsRequestIDReuseWithDifferentGroupKind(t *testing.T) {
	userData := &dbo4userus.UserDbo{Spaces: map[string]*dbo4userus.UserSpaceBrief{}}
	user := dbo4userus.NewUserEntryWithDbo("creator-1", userData)
	request := dto4spaceus.CreateSpaceRequest{
		Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindHousemates,
		Title: "Our home", RequestID: "same-request",
	}
	spaceID := idempotentSpaceID(user.ID, request.RequestID)
	user.Data.SetSpaceBrief(spaceID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, GroupKind: const4spaceus.GroupKindFriends, Title: request.Title, Status: dbmodels.StatusActive},
		UserContactID: "creator-contact", Roles: []string{"owner"},
	})
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{user.ID}))
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.GroupKind = const4spaceus.GroupKindFriends
	space.Data.Title = request.Title
	space.Data.CreatedBy = user.ID

	err := validateIdempotentSpaceReplay(request, user, space)
	require.ErrorIs(t, err, facade.ErrBadRequest)
}

func TestCreateSpaceAcceptsLegacyReplayWithoutGroupKind(t *testing.T) {
	userData := &dbo4userus.UserDbo{Spaces: map[string]*dbo4userus.UserSpaceBrief{}}
	user := dbo4userus.NewUserEntryWithDbo("creator-1", userData)
	request := dto4spaceus.CreateSpaceRequest{
		Type: coretypes.SpaceTypeGroup, Title: "Legacy group", RequestID: "same-request",
	}
	spaceID := idempotentSpaceID(user.ID, request.RequestID)
	user.Data.SetSpaceBrief(spaceID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    dbo4spaceus.SpaceBrief{Type: request.Type, Title: request.Title, Status: dbmodels.StatusActive},
		UserContactID: "creator-contact", Roles: []string{"owner"},
	})
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{user.ID}))
	space.Data.Type = request.Type
	space.Data.Title = request.Title
	space.Data.CreatedBy = user.ID

	require.NoError(t, validateIdempotentSpaceReplay(request, user, space))
}

func Test_getUniqueSpaceID(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	spaceID, err := getUniqueSpaceID(ctx, readSession, "TestCompany LTD")
	assert.NoError(t, err)
	assert.Equal(t, coretypes.SpaceID("testcompanyltd"), spaceID)
}

func Test_getUniqueSpaceIDAlwaysReturnsValidCandidate(t *testing.T) {
	tests := []struct {
		name  string
		title string
		want  coretypes.SpaceID
	}{
		{name: "short title remains stable", title: "TestCompany LTD", want: "testcompanyltd"},
		{name: "long ascii title is bounded", title: "DataTug Business TEST 20261010 0706"},
		{name: "unicode title normalizing empty uses fallback", title: "💳💳💳"},
		{name: "reserved role title uses fallback", title: "member"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			readSession := mock_dal.NewMockReadSession(mockCtrl)
			readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)

			spaceID, err := getUniqueSpaceID(context.Background(), readSession, tt.title)
			require.NoError(t, err)
			require.NoError(t, dbo4spaceus.ValidateSpaceID(spaceID))
			if tt.want != "" {
				require.Equal(t, tt.want, spaceID)
			}
		})
	}
}

func Test_getUniqueSpaceIDValidatesCollisionSuffixCandidate(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)

	spaceID, err := getUniqueSpaceID(context.Background(), readSession, "DataTug Business TEST 20261010 0706")
	require.NoError(t, err)
	require.NoError(t, dbo4spaceus.ValidateSpaceID(spaceID))
	require.LessOrEqual(t, len(spaceID), 30)
	require.Contains(t, string(spaceID), "_")
}

func Test_getUniqueSpaceIDPreservesGrowingCollisionSuffix(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	var queriedIDs []string
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record dalrecord.Record) error {
		spaceID, ok := record.Key().ID.(coretypes.SpaceID)
		require.True(t, ok)
		queriedIDs = append(queriedIDs, string(spaceID))
		if len(queriedIDs) < 4 {
			return nil
		}
		return dalrecord.ErrRecordNotFound
	}).Times(4)

	spaceID, err := getUniqueSpaceID(context.Background(), readSession, "DataTug Business TEST 20261010 0706")
	require.NoError(t, err)
	require.Len(t, queriedIDs, 4)
	require.Equal(t, queriedIDs[3], string(spaceID))
	for _, candidate := range queriedIDs {
		require.NoError(t, coretypes.ValidateSpaceID(coretypes.SpaceID(candidate)))
		require.LessOrEqual(t, len(candidate), 30)
	}
	firstSuffix := queriedIDs[1][strings.LastIndex(queriedIDs[1], "_")+1:]
	secondSuffix := queriedIDs[2][strings.LastIndex(queriedIDs[2], "_")+1:]
	require.Len(t, firstSuffix, 1)
	require.Len(t, secondSuffix, 2)
	require.True(t, strings.HasPrefix(secondSuffix, firstSuffix), "suffix %q must preserve prior suffix %q", secondSuffix, firstSuffix)
}

func Test_getUniqueSpaceIDStopsAfterNineCandidates(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(9)

	_, err := getUniqueSpaceID(context.Background(), readSession, "TestCompany")
	require.ErrorContains(t, err, "too many attempts")
}

// Firestore unmarshals a found document into the record's data and fails on a nil target ("nil or not a
// pointer"), so the collision probe must pass a data target; else a taken slug fails Space creation.
func Test_getUniqueSpaceIDProbesWithDataTarget(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	calls := 0
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record dalrecord.Record) error {
		calls++
		if record.Data() == nil {
			return errors.New("firestore: nil or not a pointer")
		}
		if calls == 1 {
			return nil // the title slug is taken
		}
		return dalrecord.ErrRecordNotFound
	}).Times(2)

	spaceID, err := getUniqueSpaceID(context.Background(), readSession, "Existing group")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(spaceID), "existinggroup_"), "got %q", spaceID)
}

// registerContributorForTest registers c and restores the previous global on cleanup,
// so tests do not leak or depend on registry state under -shuffle.
func registerContributorForTest(t *testing.T, c ContactusSpaceContributor) {
	t.Helper()
	previous := contactusSpaceContributor
	RegisterContactusSpaceContributor(c)
	t.Cleanup(func() { RegisterContactusSpaceContributor(previous) })
}
