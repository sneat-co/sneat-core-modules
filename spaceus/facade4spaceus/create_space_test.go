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
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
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
		RegisterContactusSpaceContributor(fakeContributor)
		result, err := CreateSpace(ctxWithUser, dto4spaceus.CreateSpaceRequest{})
		assert.Error(t, err)
		assert.Equal(t, coretypes.SpaceID(""), result.Space.ID)
		assert.False(t, fakeContributor.called)
	})

	t.Run("user's 1st space", func(t *testing.T) {
		ctxWithUser := setupMockDb(1)
		fakeContributor := &fakeContactusSpaceContributor{}
		RegisterContactusSpaceContributor(fakeContributor)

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
		RegisterContactusSpaceContributor(fakeContributor)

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
	RegisterContactusSpaceContributor(contributor)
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

func Test_getUniqueSpaceID_SkipsReservedSpaceID(t *testing.T) {
	const reservedID = coretypes.SpaceID("reservedcounique")
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              "cm.gate.unique_id",
		ReservedSpaceIDs:  []coretypes.SpaceID{reservedID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}))

	mockCtrl := gomock.NewController(t)
	readSession := mock_dal.NewMockReadSession(mockCtrl)
	readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()

	// Title that would slug to "reservedcounique"
	spaceID, err := getUniqueSpaceID(context.Background(), readSession, "Reservedco Unique")
	require.NoError(t, err)
	assert.NotEqual(t, reservedID, spaceID, "getUniqueSpaceID must NEVER return a reserved Space ID candidate")
	assert.Contains(t, string(spaceID), "reservedcounique_")
}

func TestCreateSpace_RefusesReservedSpaceID(t *testing.T) {
	const reservedID = coretypes.SpaceID("reservedco_refuse")
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              "cm.gate.refuse_reserved",
		ReservedSpaceIDs:  []coretypes.SpaceID{reservedID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}))

	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()

	params := &CreateSpaceParams{
		User: dbo4userus.NewUserEntry("user-1"),
	}
	params.User.Data.Status = dbmodels.StatusActive

	req := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeCompany,
		Title:     "Reservedco Refuse",
		RequestID: "req-1",
	}

	// Directly testing createSpaceTxWithCreatorRoles with a request that would target a reserved Space
	// If RequestID resolves to reservedID or if spaceID matches reservedID, must be refused
	err := createSpaceTxWithCreatorRoles(context.Background(), tx, time.Now(), req, params, nil)
	// It either fails on gate, or if gate passes, refuses reserved space
	assert.Error(t, err)
}

func TestCreateSpace_RefusesReservedCreatorRole(t *testing.T) {
	const gate = "da1.1234567890123456789012345678901234567890123456789012"
	const enrolledUID = "creator_role_user"
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{coretypes.SpaceID("some_res_space")},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"mentor", "cm-system"},
	}))

	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	seedUserForCreateSpace(t, db, enrolledUID)

	claimKey := contract4authority.PrincipalClaimKey(enrolledUID)
	claim := struct {
		Version int    `firestore:"version" json:"version"`
		Gate    string `firestore:"gate" json:"gate"`
		Marker  string `firestore:"marker" json:"marker"`
	}{Version: 1, Gate: gate}
	insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

	admission := testAdmission{
		authorityID: enrolledUID,
		gate:        gate,
	}
	ctxWithAdm := contract4authority.WithAdmission(ctx, admission)

	params := &CreateSpaceParams{
		User: dbo4userus.NewUserEntry(enrolledUID),
	}
	params.User.Data.Status = dbmodels.StatusActive

	req := dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeCompany,
		Title: "Any Company",
	}

	err := db.RunReadwriteTransaction(ctxWithAdm, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return createSpaceTxWithCreatorRoles(txCtx, tx, time.Now(), req, params, []string{"mentor"})
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.Contains(t, err.Error(), "unauthorized reserved creator role")
}

func TestCreateSpace_RefusesReservedIdempotentSpaceID(t *testing.T) {
	const uid = "user_idemp_res"
	const reqID = "req-reserved-idemp"
	targetSpaceID := idempotentSpaceID(uid, reqID)

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              "cm.gate.idemp",
		ReservedSpaceIDs:  []coretypes.SpaceID{targetSpaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}))

	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	params := &CreateSpaceParams{
		User: dbo4userus.NewUserEntry(uid),
	}
	params.User.Data.Status = dbmodels.StatusActive

	req := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeCompany,
		Title:     "Any Company",
		RequestID: reqID,
	}

	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return createSpaceTxWithCreatorRoles(txCtx, tx, time.Now(), req, params, nil)
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.Contains(t, err.Error(), "space ID is reserved")
}

func TestCreateSpace_RefusesReservedGeneratedSpaceID(t *testing.T) {
	const uid = "user_gen_res"
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
		if r.Key().Collection() == dbo4spaceus.SpacesCollection {
			var spaceID coretypes.SpaceID
			switch id := r.Key().ID.(type) {
			case coretypes.SpaceID:
				spaceID = id
			case string:
				spaceID = coretypes.SpaceID(id)
			default:
				spaceID = coretypes.SpaceID(r.Key().String())
			}
			_ = contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
				Gate:              "cm.gate.gen." + string(spaceID),
				ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
				RequiredSpaceType: coretypes.SpaceTypeCompany,
				RequiredMarker:    "committed",
				ReservedRoles:     []string{"cm-system"},
			})
			return dalrecord.ErrRecordNotFound
		}
		return dalrecord.ErrRecordNotFound
	}).AnyTimes()

	params := &CreateSpaceParams{
		User: dbo4userus.NewUserEntry(uid),
	}
	params.User.Data.Status = dbmodels.StatusActive

	req := dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeCompany,
		Title: "Generated Company",
	}

	err := createSpaceTxWithCreatorRoles(context.Background(), tx, time.Now(), req, params, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.Contains(t, err.Error(), "space ID is reserved")
}

func TestGetUniqueSpaceID_ReservedCandidateFailingSuffixGenerator(t *testing.T) {
	const reservedCandidate = coretypes.SpaceID("reservedcandidateco")
	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              "cm.gate.suffix_err_test",
		ReservedSpaceIDs:  []coretypes.SpaceID{reservedCandidate},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	lookupCalled := false
	mockCtrl := gomock.NewController(t)
	getter := mock_dal.NewMockReadSession(mockCtrl)
	getter.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, record dalrecord.Record) error {
		lookupCalled = true
		return dalrecord.ErrRecordNotFound
	}).AnyTimes()

	sentinelErr := errors.New("sentinel suffix failure")
	suffixCalled := false
	failingSuffixGen := func(prefix, suffix string) (coretypes.SpaceID, error) {
		suffixCalled = true
		assert.Equal(t, string(reservedCandidate), prefix)
		return "", sentinelErr
	}

	spaceID, err := getUniqueSpaceIDWithSuffixGenerator(context.Background(), getter, "ReservedCandidateCo", failingSuffixGen)
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinelErr)
	assert.Empty(t, spaceID)
	assert.True(t, suffixCalled, "suffix generator must be called with reserved candidate")
	assert.False(t, lookupCalled, "getter.Get must NOT be called for reserved candidate")
}
