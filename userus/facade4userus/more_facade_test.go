package facade4userus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/crediterra/money"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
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
	"go.uber.org/mock/gomock"
)

func setupTestUser(t *testing.T, userID string, mutate ...func(u *dbo4userus.UserDbo)) (dal.DB, facade.ContextWithUser) {
	userData := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderMale,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Test"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
	}
	for _, m := range mutate {
		m(userData)
	}

	user := dbo4userus.NewUserEntryWithDbo(userID, userData)
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		},
	))
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	return db, ctx
}

func TestSetLastCurrency(t *testing.T) {
	_, ctx := setupTestUser(t, "user-curr")

	err := SetLastCurrency(ctx, money.CurrencyCode("USD"))
	require.NoError(t, err)

	// Set same currency
	err = SetLastCurrency(ctx, money.CurrencyCode("USD"))
	require.NoError(t, err)

	// Invalid currency
	err = SetLastCurrency(ctx, money.CurrencyCode("INVALID"))
	require.Error(t, err)
}

func TestSetUserCountry_Validation(t *testing.T) {
	assert.Error(t, SetUserCountryRequest{}.Validate())
	assert.Error(t, SetUserCountryRequest{CountryID: "A"}.Validate())
	assert.Error(t, SetUserCountryRequest{CountryID: "USA"}.Validate())
	assert.NoError(t, SetUserCountryRequest{CountryID: "US"}.Validate())

	assert.True(t, IsUnknownCountryID(""))
	assert.True(t, IsUnknownCountryID(with.UnknownCountryID))
	assert.False(t, IsUnknownCountryID("US"))
}

type errContactusCountryUpdater struct {
	failCollect bool
	failApply   bool
}

func (e *errContactusCountryUpdater) CollectUserContactCountryUpdates(
	_ facade.ContextWithUser,
	_ dal.ReadwriteTransaction,
	_ coretypes.SpaceID,
	_ string,
	_ string,
) ([]ContactusCountryPendingUpdate, error) {
	if e.failCollect {
		return nil, errors.New("collect error")
	}
	return []ContactusCountryPendingUpdate{{
		Key:     dalrecord.NewKeyWithID("fakeSpaceContacts", "s1"),
		Updates: []update.Update{update.ByFieldName("countryID", "US")},
	}}, nil
}

func (e *errContactusCountryUpdater) ApplyUserContactCountryUpdates(
	_ facade.ContextWithUser,
	_ dal.ReadwriteTransaction,
	_ []ContactusCountryPendingUpdate,
) error {
	if e.failApply {
		return errors.New("apply error")
	}
	return nil
}

func TestSetUserCountry_EdgeCases(t *testing.T) {
	t.Run("nil updater", func(t *testing.T) {
		orig := contactusCountryUpdater
		contactusCountryUpdater = nil
		defer func() { contactusCountryUpdater = orig }()

		_, ctx := setupTestUser(t, "u-nil-updater")
		err := SetUserCountry(ctx, SetUserCountryRequest{CountryID: "US"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contactus country updater is not registered")
	})

	t.Run("collect error", func(t *testing.T) {
		orig := contactusCountryUpdater
		contactusCountryUpdater = &errContactusCountryUpdater{failCollect: true}
		defer func() { contactusCountryUpdater = orig }()

		_, ctx := setupTestUser(t, "u-collect-err", func(u *dbo4userus.UserDbo) {
			u.CountryID = "US"
			u.SpaceIDs = []string{"s1"}
			u.Spaces = map[string]*dbo4userus.UserSpaceBrief{
				"s1": {
					SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
					UserContactID: "c1",
					Roles:         []string{"member"},
				},
			}
		})
		err := SetUserCountry(ctx, SetUserCountryRequest{CountryID: "US"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to collect contactus updates")
	})

	t.Run("apply error", func(t *testing.T) {
		orig := contactusCountryUpdater
		contactusCountryUpdater = &errContactusCountryUpdater{failApply: true}
		defer func() { contactusCountryUpdater = orig }()

		_, ctx := setupTestUser(t, "u-apply-err", func(u *dbo4userus.UserDbo) {
			u.CountryID = "US"
			u.SpaceIDs = []string{"s1"}
			u.Spaces = map[string]*dbo4userus.UserSpaceBrief{
				"s1": {
					SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
					UserContactID: "c1",
					Roles:         []string{"member"},
				},
			}
		})
		err := SetUserCountry(ctx, SetUserCountryRequest{CountryID: "US"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to apply contactus updates")
	})

	t.Run("no pending updates", func(t *testing.T) {
		orig := contactusCountryUpdater
		contactusCountryUpdater = &fakeContactusCountryUpdater{}
		defer func() { contactusCountryUpdater = orig }()

		_, ctx := setupTestUser(t, "u-no-spaces", func(u *dbo4userus.UserDbo) {
			u.CountryID = "US"
			u.Spaces = nil
		})
		err := SetUserCountry(ctx, SetUserCountryRequest{CountryID: "US"})
		require.NoError(t, err)
	})
}

func TestSetUserPreferredLocale(t *testing.T) {
	_, ctx := setupTestUser(t, "user-locale", func(u *dbo4userus.UserDbo) {
		u.PreferredLocale = "en-US"
	})

	// Different locale
	err := SetUserPreferredLocale(ctx, "fr-FR")
	require.NoError(t, err)

	// Same locale
	err = SetUserPreferredLocale(ctx, "fr-FR")
	require.NoError(t, err)

	// Invalid locale
	err = SetUserPreferredLocale(ctx, "invalid-too-long-locale-string")
	require.Error(t, err)
}

func TestSetUserTimezone_Branches(t *testing.T) {
	t.Run("nil loc panic", func(t *testing.T) {
		_, ctx := setupTestUser(t, "u-tz-panic")
		defer func() {
			r := recover()
			require.NotNil(t, r)
		}()
		_, _ = SetUserTimezone(ctx, nil)
	})

	t.Run("update and unchanged", func(t *testing.T) {
		loc, err := time.LoadLocation("UTC")
		require.NoError(t, err)

		_, ctx := setupTestUser(t, "u-tz-ok")

		user, err := SetUserTimezone(ctx, loc)
		require.NoError(t, err)
		assert.Equal(t, "UTC", user.Data.Timezone.Iana)

		// Calling again with same location -> len(UserUpdates) == 0
		user2, err := SetUserTimezone(ctx, loc)
		require.NoError(t, err)
		assert.Equal(t, "UTC", user2.Data.Timezone.Iana)
	})
}

func TestUserOneSignal(t *testing.T) {
	_, err := SaveUserOneSignal(context.Background(), "u1", "os1")
	require.Error(t, err)
	assert.Equal(t, "not implemented", err.Error())

	key := NewUserOneSignalKey("os1")
	require.NotNil(t, key)
	assert.Equal(t, models4auth.UserOneSignalKind, key.Collection())
	assert.Equal(t, "os1", key.ID)
}

func TestSaveGaClient(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)

	// 1. Create new ga client
	ga1, err := SaveGaClient(ctx, "ga1", "UA1", "1.1.1.1")
	require.NoError(t, err)
	_ = ga1

	// 2. Same client -> no-op
	_, err = SaveGaClient(ctx, "ga1", "UA1", "1.1.1.1")
	require.NoError(t, err)

	// 3. Changed user agent -> updates
	_, err = SaveGaClient(ctx, "ga1", "UA2", "1.1.1.1")
	require.NoError(t, err)

	// Error when no db
	assert.Panics(t, func() {
		_, _ = SaveGaClient(context.Background(), "ga1", "UA1", "1.1.1.1")
	})

	// tx.Get error (not not-found)
	ctrl := gomock.NewController(t)
	mockDB := mock_dal.NewMockBackend(ctrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
		return worker(ctx, mockTx)
	})
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db get error"))
	ctxMock := facade.WithSneatDB(context.Background(), dal.NewDB(mockDB))
	_, err = SaveGaClient(ctxMock, "ga1", "UA1", "1.1.1.1")
	require.Error(t, err)

	// tx.Set error
	mockDB2 := mock_dal.NewMockBackend(ctrl)
	mockDB2.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
	mockTx2 := mock_dal.NewMockReadwriteTransaction(ctrl)
	mockDB2.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
		return worker(ctx, mockTx2)
	})
	mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	mockTx2.EXPECT().Set(gomock.Any(), gomock.Any()).Return(errors.New("db set error"))
	ctxMock2 := facade.WithSneatDB(context.Background(), dal.NewDB(mockDB2))
	_, err = SaveGaClient(ctxMock2, "ga1", "UA1", "1.1.1.1")
	require.Error(t, err)
}

func TestSaveUserBrowser(t *testing.T) {
	// Empty userAgent
	ub, err := SaveUserBrowser(context.Background(), "u1", "")
	require.NoError(t, err)
	assert.Nil(t, ub.Data)

	// Missing db in context
	assert.Panics(t, func() {
		_, _ = SaveUserBrowser(context.Background(), "u1", "SomeAgent")
	})

	// Provider error
	ctxErr := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("simulated db provider error")
	})
	_, err = SaveUserBrowser(ctxErr, "u1", "SomeAgent")
	require.Error(t, err)

	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)

	// Query error
	prevQuery := executeQueryAndReadAllToRecords
	defer func() { executeQueryAndReadAllToRecords = prevQuery }()

	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return nil, errors.New("simulated query error")
	}
	_, err = SaveUserBrowser(ctx, "u1", "Agent1")
	require.Error(t, err)

	// 0 records -> inserts
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return nil, nil
	}
	ub, err = SaveUserBrowser(ctx, "u1", "Agent1")
	require.NoError(t, err)
	assert.Equal(t, "Agent1", ub.Data.UserAgent)

	// 1 record: LastUpdated > 24h ago -> updates
	db2 := sneatcoretesting.NewMemoryDB()
	ctx2 := facade.WithSneatDB(context.Background(), db2)
	now := time.Now()
	data := &models4auth.UserBrowserData{
		UserID:      "u1",
		UserAgent:   "Agent1",
		LastUpdated: now.Add(-48 * time.Hour),
	}
	userBrowser := models4auth.NewUserBrowserWithIncompleteKey(data)
	require.NoError(t, db2.RunReadwriteTransaction(ctx2, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, userBrowser.Record)
	}))

	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return []dalrecord.Record{userBrowser.Record}, nil
	}
	_, err = SaveUserBrowser(ctx2, "u1", "Agent1")
	require.NoError(t, err)

	// 1 record: LastUpdated recent (< 24h ago) -> no-op
	data.LastUpdated = now.Add(-2 * time.Hour)
	_, err = SaveUserBrowser(ctx2, "u1", "Agent1")
	require.NoError(t, err)

	// 1 record: LastUpdated > 24h in query result, but inside tx LastUpdated is within 1 hour
	dataQuery := &models4auth.UserBrowserData{
		UserID:      "u1",
		UserAgent:   "Agent1",
		LastUpdated: now.Add(-48 * time.Hour),
	}
	recQuery := dalrecord.NewRecordWithData(userBrowser.Record.Key(), dataQuery)
	// Update in DB to recent:
	data.LastUpdated = now.Add(-10 * time.Minute)
	require.NoError(t, db2.RunReadwriteTransaction(ctx2, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, userBrowser.Record)
	}))
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return []dalrecord.Record{recQuery}, nil
	}
	_, err = SaveUserBrowser(ctx2, "u1", "Agent1")
	require.NoError(t, err)

	// 1 record: tx.Get fails
	dataFail := &models4auth.UserBrowserData{
		UserID:      "u1",
		UserAgent:   "Agent1",
		LastUpdated: now.Add(-48 * time.Hour),
	}
	badRec := dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(models4auth.UserBrowserKind, 999999), dataFail)
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return []dalrecord.Record{badRec}, nil
	}
	_, err = SaveUserBrowser(ctx2, "u1", "Agent1")
	require.Error(t, err)

	// >1 records: logs error
	executeQueryAndReadAllToRecords = func(ctx context.Context, q dal.Query, qe dal.QueryExecutor, options ...dal.ReaderOption) ([]dalrecord.Record, error) {
		return []dalrecord.Record{userBrowser.Record, userBrowser.Record}, nil
	}
	_, err = SaveUserBrowser(ctx2, "u1", "Agent1")
	require.NoError(t, err)
}
