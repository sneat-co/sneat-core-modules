package facade4auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

func newValidUserDbo() *dbo4userus.UserDbo {
	now := time.Now()
	userDto := &dbo4userus.UserDbo{
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: "user"},
		},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				Names:    &person.NameFields{FirstName: "First", LastName: "Last"},
				AgeGroup: "unknown",
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	userDto.CountryID = with.UnknownCountryID
	return userDto
}

func TestUserDalsSimple(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// UserEmailGaeDal
	emailDal := NewUserEmailGaeDal()
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	entry, err := emailDal.GetUserEmailByID(ctx, tx, "test@example.com")
	assert.NoError(t, err)
	assert.NotNil(t, entry)

	tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	err = emailDal.SaveUserEmail(ctx, tx, entry)
	assert.NoError(t, err)

	// UserFacebookDalGae
	fbDal := NewUserFacebookDalGae()
	assert.Panics(t, func() { NewUserFacebookKey(ctx, "", "scope1") })
	assert.Panics(t, func() { NewUserFacebookKey(ctx, "app1", "") })
	fbKey := NewUserFacebookKey(ctx, "app1", "scope1")
	assert.NotNil(t, fbKey)

	assert.Error(t, fbDal.SaveFbUser(ctx, tx, models4auth.UserFacebook{}))
	assert.Error(t, fbDal.DeleteFbUser(ctx, "app1", "scope1"))
	_, err = fbDal.GetFbUserByFbID(ctx, "app1", "scope1")
	assert.Error(t, err)

	// UserGoogleDalGae
	gDal := NewUserGoogleDalGae()
	gKey := NewUserGoogleKey("g1")
	assert.NotNil(t, gKey)
	_, err = gDal.GetUserGoogleByID(ctx, "g1")
	assert.Error(t, err)
	assert.Error(t, gDal.DeleteUserGoogle(ctx, "g1"))

	// UserGooglePlusDalGae
	gpDal := NewUserGooglePlusDalGae()
	_, err = gpDal.GetUserGooglePlusByID(ctx, "gp1")
	assert.Error(t, err)

	// UserVkDalGae
	vkDal := NewUserVkDalGae()
	vkKey := NewUserVkKey(12345)
	assert.NotNil(t, vkKey)
	_, err = vkDal.GetUserVkByID(ctx, 12345)
	assert.Error(t, err)
	assert.Error(t, vkDal.SaveUserVk(ctx, models4auth.UserVk{}))

	// UserDalGae
	uDal := NewUserDalGae()
	assert.Panics(t, func() { _ = uDal.DelaySetUserPreferredLocale(ctx, time.Second, "u1", "en") })
	assert.Panics(t, func() { _, _ = uDal.GetUserByVkUserID(ctx, 12345) })

	// UserDalGae with memDB
	memDB := sneatcoretesting.NewMemoryDB()
	seededUser := dbo4userus.NewUserEntryWithDbo("u123", newValidUserDbo())
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), facade.NewUserContext("user1"))
	_ = memDB.RunReadwriteTransaction(ctxWithDB, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, seededUser.Record)
	})

	// GetUserByStrID
	fetchedUser, err := uDal.GetUserByStrID(ctxWithDB, "u123")
	assert.NoError(t, err)
	assert.Equal(t, "u123", fetchedUser.ID)

	// CreateAnonymousUser with mock DB
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
			rec.Key().ID = "anon_u1"
			return nil
		}).Times(1)
		return f(ctx, txMock)
	}).Times(1)
	ctxWithMockDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackend)), facade.NewUserContext("user1"))
	anonUser, err := uDal.CreateAnonymousUser(ctxWithMockDB)
	assert.NoError(t, err)
	assert.True(t, anonUser.Data.IsAnonymous)
	assert.Equal(t, "anon_u1", anonUser.ID)

	// CreateUser error on tx.Insert
	mockBackendErr := mock_dal.NewMockBackend(mockCtrl)
	mockBackendErr.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackendErr.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("insert fail")).Times(1)
		return f(ctx, txMock)
	}).Times(1)
	ctxWithMockDBErr := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackendErr)), facade.NewUserContext("user1"))
	_, err = uDal.CreateUser(ctxWithMockDBErr, newValidUserDbo())
	assert.Error(t, err)

	// GenerateRandomUserID:
	// 1. tx.Get returns ErrRecordNotFound -> success
	txMockGen := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockGen.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).Times(1)
	uid, err := GenerateRandomUserID(ctx, txMockGen)
	assert.NoError(t, err)
	assert.NotEmpty(t, uid)

	// 2. tx.Get returns unexpected error -> fails
	txMockGen2 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockGen2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("get fail")).Times(1)
	_, err = GenerateRandomUserID(ctx, txMockGen2)
	assert.Error(t, err)

	// 3. tx.Get returns nil 5 times -> too many attempts
	txMockGen3 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockGen3.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(5)
	_, err = GenerateRandomUserID(ctx, txMockGen3)
	assert.Error(t, err)
}

func TestLoginPinDalGae(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	pinDal := NewLoginPinDalGae()

	// GetLoginPinByID
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	pin, err := pinDal.GetLoginPinByID(ctx, tx, 10)
	assert.NoError(t, err)
	assert.Equal(t, 10, pin.ID)

	// SaveLoginPin
	tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	err = pinDal.SaveLoginPin(ctx, tx, pin)
	assert.NoError(t, err)

	// CreateLoginPin:
	// channel is empty
	_, err = pinDal.CreateLoginPin(ctx, tx, "", "ga", "u1")
	assert.Error(t, err)

	// unknown channel
	_, err = pinDal.CreateLoginPin(ctx, tx, "unknown", "ga", "u1")
	assert.Error(t, err)

	// createdUserID unknown (user not found)
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).Times(1)
	_, err = pinDal.CreateLoginPin(ctx, tx, "telegram", "ga", "unknownUser")
	assert.Error(t, err)

	// tx.Insert fails
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("insert fail")).Times(1)
	_, err = pinDal.CreateLoginPin(ctx, tx, "telegram", "ga", "u1")
	assert.Error(t, err)

	// happy path without createdUserID
	tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
		rec.Key().ID = 100
		return nil
	}).Times(1)
	pinCreated, err := pinDal.CreateLoginPin(ctx, tx, "viber", "ga", "")
	assert.NoError(t, err)
	assert.Equal(t, 100, pinCreated.ID)
}

func TestPasswordResetDalGae(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	resetDal := NewPasswordResetDalGae()

	// GetPasswordResetByID:
	// tx == nil and no DB in ctx -> GetSneatDB error panics or fails
	assert.Panics(t, func() {
		_, _ = resetDal.GetPasswordResetByID(ctx, nil, 1)
	})

	// tx == nil with DB in ctx
	memDB := sneatcoretesting.NewMemoryDB()
	ctxWithDB := facade.WithSneatDB(ctx, memDB)
	_, err := resetDal.GetPasswordResetByID(ctxWithDB, nil, 1)
	assert.Error(t, err) // record not found

	// tx == nil and GetSneatDB fails
	ctxNoDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	})
	_, err = resetDal.GetPasswordResetByID(ctxNoDB, nil, 1)
	assert.Error(t, err)

	// tx != nil
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	resetItem, err := resetDal.GetPasswordResetByID(ctx, tx, 1)
	assert.NoError(t, err)
	assert.Equal(t, 1, resetItem.ID)

	// CreatePasswordResetByID: tx.Insert fails
	tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("insert fail")).Times(1)
	_, err = resetDal.CreatePasswordResetByID(ctx, tx, &models4auth.PasswordResetData{})
	assert.Error(t, err)

	// CreatePasswordResetByID: success
	tx.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
		rec.Key().ID = 200
		return nil
	}).Times(1)
	createdReset, err := resetDal.CreatePasswordResetByID(ctx, tx, &models4auth.PasswordResetData{})
	assert.NoError(t, err)
	assert.Equal(t, 200, createdReset.ID)

	// SavePasswordResetByID
	tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	assert.NoError(t, resetDal.SavePasswordResetByID(ctx, tx, createdReset))
}

func TestLoginCodeDalGae(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	codeDal := NewLoginCodeDalGae()

	// NewLoginCode:
	// 1. No DB in ctx -> panic in GetSneatDB
	assert.Panics(t, func() {
		_, _ = codeDal.NewLoginCode(ctx, "user1")
	})
	// 1b. GetSneatDB returns error
	ctxNoDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	})
	_, err := codeDal.NewLoginCode(ctxNoDB, "user1")
	assert.Error(t, err)

	// 2. DB with Get error (non-NotFound)
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db get fail")).Times(1)
	ctxWithMockDB := facade.WithSneatDB(ctx, dal.NewDB(mockBackend))
	_, err = codeDal.NewLoginCode(ctxWithMockDB, "user1")
	assert.Error(t, err)

	// 3. DB Get NotFound -> tx runs
	// a. tx.Get unexpected error
	mockBackend2 := mock_dal.NewMockBackend(mockCtrl)
	mockBackend2.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes()
	mockBackend2.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("tx get fail")).Times(1)
		return f(ctx, txMock)
	}).AnyTimes()
	ctxWithMockDB2 := facade.WithSneatDB(ctx, dal.NewDB(mockBackend2))
	_, err = codeDal.NewLoginCode(ctxWithMockDB2, "user1")
	assert.Error(t, err)

	// b. tx.Get returns nil (existing code created recently -> warning, not created)
	mockBackend3 := mock_dal.NewMockBackend(mockCtrl)
	mockBackend3.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend3.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes()
	mockBackend3.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			data := rec.Data().(*models4auth.LoginCodeData)
			data.Created = time.Now()
			return nil
		}).Times(1)
		return f(ctx, txMock)
	}).AnyTimes()
	ctxWithMockDB3 := facade.WithSneatDB(ctx, dal.NewDB(mockBackend3))
	_, err = codeDal.NewLoginCode(ctxWithMockDB3, "user1")
	assert.Error(t, err)

	// c. tx.Get returns nil with old Created (> 1 hour) but tx.Set fails
	mockBackend4 := mock_dal.NewMockBackend(mockCtrl)
	mockBackend4.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend4.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes()
	mockBackend4.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			data := rec.Data().(*models4auth.LoginCodeData)
			data.Created = time.Now().Add(-2 * time.Hour)
			return nil
		}).Times(1)
		txMock.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("tx set fail")).Times(1)
		return f(ctx, txMock)
	}).AnyTimes()
	ctxWithMockDB4 := facade.WithSneatDB(ctx, dal.NewDB(mockBackend4))
	_, err = codeDal.NewLoginCode(ctxWithMockDB4, "user1")
	assert.Error(t, err)

	// d. Happy path with memDB
	memDB := sneatcoretesting.NewMemoryDB()
	ctxWithMemDB := facade.WithSneatDB(ctx, memDB)
	code, err := codeDal.NewLoginCode(ctxWithMemDB, "user1")
	assert.NoError(t, err)
	assert.True(t, code > 0)

	// ClaimLoginCode:
	// 1. NotFound error
	_, err = codeDal.ClaimLoginCode(ctxWithMemDB, 9999999)
	assert.Error(t, err)

	// 2. Expired code
	expCode := 11111
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		rec := models4auth.NewLoginCode(expCode, &models4auth.LoginCodeData{
			UserID:  "user1",
			Created: time.Now().Add(-2 * time.Hour),
		})
		return tx.Set(c, rec.Record)
	})
	_, err = codeDal.ClaimLoginCode(ctxWithMemDB, expCode)
	assert.ErrorIs(t, err, models4auth.ErrLoginCodeExpired)

	// 3. Already claimed code
	claimedCode := 22222
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		rec := models4auth.NewLoginCode(claimedCode, &models4auth.LoginCodeData{
			UserID:  "user1",
			Created: time.Now(),
			Claimed: time.Now(),
		})
		return tx.Set(c, rec.Record)
	})
	_, err = codeDal.ClaimLoginCode(ctxWithMemDB, claimedCode)
	assert.ErrorIs(t, err, models4auth.ErrLoginCodeAlreadyClaimed)

	// 4. tx.Set fails
	failCode := 33333
	mockBackend5 := mock_dal.NewMockBackend(mockCtrl)
	mockBackend5.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend5.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
			data := rec.Data().(*models4auth.LoginCodeData)
			data.Created = time.Now()
			data.UserID = "user1"
			return nil
		}).Times(1)
		txMock.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("set fail")).Times(1)
		return f(ctx, txMock)
	}).Times(1)
	ctxWithMockDB5 := facade.WithSneatDB(ctx, dal.NewDB(mockBackend5))
	_, err = codeDal.ClaimLoginCode(ctxWithMockDB5, failCode)
	assert.Error(t, err)

	// 4b. tx.Get fails with non-record.ErrRecordNotFound
	mockBackendGetErr := mock_dal.NewMockBackend(mockCtrl)
	mockBackendGetErr.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackendGetErr.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("tx get non-not-found error")).Times(1)
		return f(ctx, txMock)
	}).Times(1)
	ctxWithMockDBGetErr := facade.WithSneatDB(ctx, dal.NewDB(mockBackendGetErr))
	_, err = codeDal.ClaimLoginCode(ctxWithMockDBGetErr, 44444)
	assert.Error(t, err)

	// 5. Successful claim
	claimedUID, err := codeDal.ClaimLoginCode(ctxWithMemDB, code)
	assert.NoError(t, err)
	assert.Equal(t, "user1", claimedUID)
}

func TestCreateUserRecords_Branches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("user1")
	memDB := sneatcoretesting.NewMemoryDB()
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	// 1. userToCreate.Validate() fails
	invalidUserToCreate := dto4auth.DataToCreateUser{} // invalid (missing fields)
	_, err := CreateUserRecords(ctxWithDB, invalidUserToCreate, false)
	assert.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrBadRequest)

	// 2. sneatauth.GetUserInfo fails
	origGetUserInfo := sneatauth.GetUserInfo
	defer func() { sneatauth.GetUserInfo = origGetUserInfo }()
	sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return nil, errors.New("auth user info fail")
	}
	validUserToCreate := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "test@example.com"},
		Names:       person.NameFields{FirstName: "First", LastName: "Last"},
		RemoteClient: dbmodels.RemoteClientInfo{
			HostOrApp:  "app:8080",
			RemoteAddr: "127.0.0.1",
		},
	}
	_, err = CreateUserRecords(ctxWithDB, validUserToCreate, false)
	assert.Error(t, err)

	// 3. CreateUserRecordsTxWorker panics if params is nil or userInfo is nil
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	dummyUserInfo := &sneatauth.AuthUserInfo{
		AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID:   "user1",
			Email: "test@example.com",
		},
		EmailVerified: true,
	}
	assert.Panics(t, func() {
		_ = CreateUserRecordsTxWorker(ctx, txMock, dummyUserInfo, validUserToCreate, nil, false)
	})
	assert.Panics(t, func() {
		_ = CreateUserRecordsTxWorker(ctx, txMock, nil, validUserToCreate, &CreateUserWorkerParams{}, false)
	})

	// 4. createOrUpdateUserRecord panics if params is nil
	assert.Panics(t, func() {
		_ = createOrUpdateUserRecord(dummyUserInfo, validUserToCreate, nil)
	})

	// 5. createUserRecord panics if userInfo is nil
	assert.Panics(t, func() {
		_ = createUserRecord(validUserToCreate, dbo4userus.NewUserEntry("u1"), nil)
	})

	// 6. createUserRecord branches:
	// a. FullName provided, deduce first/last names; HostOrApp has ':'; Email empty uses userInfo;
	//    AuthAccount is empty uses single ProviderUserInfo with Email;
	//    uppercase email sets Original; Title becomes Email.
	userEntry1 := dbo4userus.NewUserEntry("u1")
	uInfo1 := &sneatauth.AuthUserInfo{
		AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			Email:      "UPPER@EXAMPLE.COM",
			ProviderID: "firebase",
		},
		EmailVerified: true,
		ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{
			{
				ProviderID: "google.com",
				Email:      "provider@example.com",
			},
		},
	}
	uToCreate1 := dto4auth.DataToCreateUser{
		Names: person.NameFields{
			FullName: "Jane Doe",
		},
		RemoteClient: dbmodels.RemoteClientInfo{
			HostOrApp:  "myapp:3000",
			RemoteAddr: "127.0.0.1",
		},
	}
	err = createUserRecord(uToCreate1, userEntry1, uInfo1)
	assert.NoError(t, err)
	assert.Equal(t, "Jane", userEntry1.Data.Names.FirstName)
	assert.Equal(t, "Doe", userEntry1.Data.Names.LastName)
	assert.Equal(t, "myapp", userEntry1.Data.CreatedBy)
	assert.Equal(t, "upper@example.com", userEntry1.Data.Email)
	assert.NotEmpty(t, userEntry1.Data.Accounts)
	assert.Contains(t, userEntry1.Data.Accounts, "google.com::provider@example.com")

	// b. Single ProviderUserInfo with PhoneNumber (no Email)
	userEntry2 := dbo4userus.NewUserEntry("u2")
	uInfo2 := &sneatauth.AuthUserInfo{
		AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			Email: "phone@example.com",
		},
		ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{
			{
				ProviderID:  "phone",
				PhoneNumber: "+123456789",
			},
		},
	}
	uToCreate2 := dto4auth.DataToCreateUser{
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"},
	}
	err = createUserRecord(uToCreate2, userEntry2, uInfo2)
	assert.NoError(t, err)
	assert.NotEmpty(t, userEntry2.Data.Accounts)
	assert.Contains(t, userEntry2.Data.Accounts, "phone::+123456789")
	assert.Equal(t, "phone@example.com", userEntry2.Data.Title) // Names is empty, title becomes email

	// c. no names and no email: the record gets the neutral placeholder title
	userEntry3 := dbo4userus.NewUserEntry("u3")
	uToCreate3 := dto4auth.DataToCreateUser{
		AuthAccount:  appuser.AccountKey{Provider: "password", ID: "u3@example.com"},
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"},
	}
	uInfo3 := &sneatauth.AuthUserInfo{
		AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{},
	}
	err = createUserRecord(uToCreate3, userEntry3, uInfo3)
	assert.NoError(t, err)
	assert.Equal(t, "Unnamed user", userEntry3.Data.Title)

	// 7. updateUserRecordWithInitData branches:
	// a. name with FullName == "" -> gets filled
	// b. Timezone is nil -> initialized and set
	// c. Title == Email and Names not empty -> Title reset
	userParams := &dal4userus.UserWorkerParams{
		User: dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
			Title: "u1@example.com",
			Email: "u1@example.com",
		}),
	}
	uToUpdate := dto4auth.DataToCreateUser{
		Names: person.NameFields{
			FirstName: "Bob",
			LastName:  "Smith",
		},
		IanaTimezone: "America/New_York",
	}
	err = updateUserRecordWithInitData(uToUpdate, userParams)
	assert.NoError(t, err)
	assert.Equal(t, "Bob Smith", userParams.User.Data.Names.FullName)
	assert.Equal(t, "America/New_York", userParams.User.Data.Timezone.Iana)
	assert.Equal(t, "", userParams.User.Data.Title)
	assert.True(t, len(userParams.UserUpdates) > 0)

	// 8. createOrUpdateUserRecord when user record already exists
	userWorkerP := &CreateUserWorkerParams{
		UserWorkerParams: &dal4userus.UserWorkerParams{
			User: dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
				Title: "u1@example.com",
				Email: "u1@example.com",
			}),
		},
	}
	userWorkerP.User.Record.SetError(nil) // Exists() == true
	err = createOrUpdateUserRecord(dummyUserInfo, uToUpdate, userWorkerP)
	assert.NoError(t, err)

	// 8b. createOrUpdateUserRecord when user record already exists and updateUserRecordWithInitData fails
	origUpdate := updateUserRecordWithInitData
	defer func() { updateUserRecordWithInitData = origUpdate }()
	updateUserRecordWithInitData = func(userToCreate dto4auth.DataToCreateUser, params *dal4userus.UserWorkerParams) error {
		return errors.New("update user record fail")
	}
	err = createOrUpdateUserRecord(dummyUserInfo, uToUpdate, userWorkerP)
	assert.Error(t, err)
	updateUserRecordWithInitData = origUpdate

	// 9. createDefaultUserSpacesTx fails if CreateSpaceTxWorker fails
	failSpacesParams := &CreateUserWorkerParams{
		UserWorkerParams: &dal4userus.UserWorkerParams{
			User: dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{}),
		},
	}
	failSpacesParams.User.Record.SetError(nil)
	// createSpaceTxWorker fails if spaceRequest is invalid (e.g. invalid type or tx fails)
	origCreateSpaceTxWorker := createSpaceTxWorker
	defer func() { createSpaceTxWorker = origCreateSpaceTxWorker }()
	createSpaceTxWorker = func(ctx context.Context, tx dal.ReadwriteTransaction, started time.Time, spaceRequest dto4spaceus.CreateSpaceRequest, params *facade4spaceus.CreateSpaceParams) error {
		return errors.New("createspace fail")
	}
	err = createDefaultUserSpacesTx(ctx, txMock, failSpacesParams)
	assert.Error(t, err)

	// 10. CreateUserRecordsTxWorker: createDefaultUserSpacesTx fails
	err = CreateUserRecordsTxWorker(ctx, txMock, dummyUserInfo, uToUpdate, failSpacesParams, true)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create default user spaces")

	// 11. CreateUserRecords: dal.ApplyChanges fails
	sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return dummyUserInfo, nil
	}
	createSpaceTxWorker = func(ctx context.Context, tx dal.ReadwriteTransaction, started time.Time, spaceRequest dto4spaceus.CreateSpaceRequest, params *facade4spaceus.CreateSpaceParams) error {
		return nil
	}
	mockBackendApply := mock_dal.NewMockBackend(mockCtrl)
	mockBackendApply.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackendApply.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock2 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes()
		txMock2.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("apply changes insert fail")).AnyTimes()
		txMock2.EXPECT().InsertMulti(gomock.Any(), gomock.Any()).Return(errors.New("apply changes insert fail")).AnyTimes()
		return f(ctx, txMock2)
	}).Times(1)
	ctxApplyFail := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackendApply)), userCtx)
	validToCreate := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "test@example.com"},
		Names:       person.NameFields{FirstName: "First", LastName: "Last"},
		RemoteClient: dbmodels.RemoteClientInfo{
			HostOrApp:  "app",
			RemoteAddr: "127.0.0.1",
		},
	}
	_, err = CreateUserRecords(ctxApplyFail, validToCreate, false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "apply changes insert fail")

	// 12. CreateUserRecords: worker returns error when the prepared user record is invalid
	sneatauth.GetUserInfo = func(ctx context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{
			AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
				UID: uid,
			},
		}, nil
	}
	mockBackendWorkerErr := mock_dal.NewMockBackend(mockCtrl)
	mockBackendWorkerErr.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackendWorkerErr.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
		txMock3 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock3.EXPECT().Get(gomock.Any(), gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes()
		return f(ctx, txMock3)
	}).Times(1)
	ctxWorkerErr := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackendWorkerErr)), userCtx)
	invalidTitleCreate := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "test@example.com"},
		Email:       "not-an-email",
		RemoteClient: dbmodels.RemoteClientInfo{
			HostOrApp:  "app",
			RemoteAddr: "127.0.0.1",
		},
	}
	_, err = CreateUserRecords(ctxWorkerErr, invalidTitleCreate, false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to init user record")
}
