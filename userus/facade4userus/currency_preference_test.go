package facade4userus

import (
	"context"
	"errors"
	"testing"

	"github.com/crediterra/money"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestResolveCurrencyDefault(t *testing.T) {
	space := dto4userus.CurrencyDefaults{PrimaryCurrency: "BRL", CountryID: "IE"}
	user := dto4userus.CurrencyDefaults{PrimaryCurrency: "GBP", CountryID: "US"}
	require.Equal(t, CurrencySuggestion{Currency: "USD", Source: CurrencyExplicit}, ResolveCurrencyDefault("USD", space, user))
	require.Equal(t, CurrencySuggestion{Currency: "BRL", Source: CurrencySpacePrimary}, ResolveCurrencyDefault("", space, user))
	space.PrimaryCurrency = ""
	require.Equal(t, CurrencySuggestion{Currency: "GBP", Source: CurrencyUserPrimary}, ResolveCurrencyDefault("", space, user))
	user.PrimaryCurrency = ""
	require.Equal(t, CurrencySuggestion{Currency: "EUR", Source: CurrencySpaceCountry}, ResolveCurrencyDefault("", space, user))
	space.CountryID = "--"
	require.Equal(t, CurrencySuggestion{Currency: "USD", Source: CurrencyUserCountry}, ResolveCurrencyDefault("", space, user))
	user.CountryID = "ZZ"
	require.Equal(t, CurrencySuggestion{NeedsCountry: true}, ResolveCurrencyDefault("", space, user))
	require.Equal(t, CurrencySuggestion{Source: CurrencySpaceCountry}, ResolveCurrencyDefault("", dto4userus.CurrencyDefaults{CountryID: "AQ"}, user))
}

func TestPrimaryCurrencyConfirmationRejectsAccountSwitchAndABA(t *testing.T) {
	const userID = "actor"

	db := sneatcoretesting.NewMemoryDB()
	seedCurrencyUser(t, db, userID, dbmodels.StatusActive, "")
	counted := &currencyPreferenceDB{DB: db}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(t.Context(), counted), userID)
	initial, err := GetCurrencyPreference(ctx)
	require.NoError(t, err)
	require.Equal(t, "0", initial.Revision)
	require.Equal(t, money.CurrencyCode("EUR"), initial.PrimaryCurrency)
	require.Equal(t, 1, counted.reads)

	toBRL := dto4userus.SetPrimaryCurrencyRequest{UserID: userID, Currency: "BRL", ExpectedRevision: initial.Revision}
	otherAccount := facade.NewContextWithUserID(ctx, "someoneElse")
	require.ErrorIs(t, SetPrimaryCurrency(otherAccount, toBRL), facade.ErrUnauthorized)
	badRevision := toBRL
	badRevision.ExpectedRevision = ""
	require.Error(t, SetPrimaryCurrency(ctx, badRevision))
	require.NoError(t, SetPrimaryCurrency(ctx, toBRL))
	require.NoError(t, SetPrimaryCurrency(ctx, toBRL))
	changed, err := GetCurrencyPreference(ctx)
	require.NoError(t, err)
	require.Equal(t, "1", changed.Revision)
	require.Equal(t, money.CurrencyCode("BRL"), changed.PrimaryCurrency)
	require.Equal(t, "IE", changed.CountryID)

	toEUR := dto4userus.SetPrimaryCurrencyRequest{UserID: userID, Currency: "EUR", ExpectedRevision: changed.Revision}
	require.NoError(t, SetPrimaryCurrency(ctx, toEUR))
	require.ErrorIs(t, SetPrimaryCurrency(ctx, toBRL), facade.ErrConflict)
	final, err := GetCurrencyPreference(ctx)
	require.NoError(t, err)
	require.Equal(t, "2", final.Revision)
	require.Equal(t, money.CurrencyCode("EUR"), final.PrimaryCurrency)
}

func TestSavedEventCurrencyFallbackUsesOneKeyedOwnerRead(t *testing.T) {
	db := &currencyPreferenceDB{DB: sneatcoretesting.NewMemoryDB()}
	seedCurrencyUser(t, db.DB, "owner", dbmodels.StatusActive, "")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(t.Context(), db), "owner")
	space := dto4userus.CurrencyDefaults{PrimaryCurrency: "BRL", CountryID: "US"}
	choice, err := ResolveCurrencyDefaultForUser(ctx, "", space)
	require.NoError(t, err)
	require.Equal(t, CurrencySuggestion{Currency: "BRL", Source: CurrencySpacePrimary}, choice)
	require.Zero(t, db.reads)
	space.PrimaryCurrency = ""
	choice, err = ResolveCurrencyDefaultForUser(ctx, "", space)
	require.NoError(t, err)
	require.Equal(t, CurrencySuggestion{Currency: "EUR", Source: CurrencyUserPrimary}, choice)
	require.Equal(t, 1, db.reads)
	_, err = ResolveCurrencyDefaultForUser(nil, "", space)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	db.readError = errors.New("synthetic read failure")
	_, err = ResolveCurrencyDefaultForUser(ctx, "", space)
	require.ErrorIs(t, err, db.readError)
}

func TestCurrencyPreferenceRejectsUnavailableProfiles(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	base := facade.WithSneatDB(t.Context(), db)
	seedCurrencyUser(t, db, "archived", dbmodels.StatusArchived, "")
	seedCurrencyUser(t, db, "merged", dbmodels.StatusActive, "replacement")
	for _, test := range []struct {
		userID string
		err    error
	}{
		{userID: "archived", err: facade.ErrForbidden},
		{userID: "merged", err: facade.ErrForbidden},
		{userID: "missing", err: facade.ErrNotFound},
	} {
		t.Run(test.userID, func(t *testing.T) {
			ctx := facade.NewContextWithUserID(base, test.userID)
			_, err := GetCurrencyPreference(ctx)
			require.ErrorIs(t, err, test.err)
			require.ErrorIs(t, SetPrimaryCurrency(ctx, dto4userus.SetPrimaryCurrencyRequest{
				UserID: test.userID, Currency: "EUR", ExpectedRevision: "0",
			}), test.err)
		})
	}
}

func seedCurrencyUser(t *testing.T, db dal.DB, id string, status dbmodels.Status, mergedInto string) {
	t.Helper()
	user := dbo4userus.NewUserEntry(id)
	user.Data.PrimaryCurrency = "EUR"
	user.Data.CountryID = "IE"
	user.Data.Status = status
	user.Data.MergedIntoUserID = mergedInto
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return dal.WithoutValidation(tx).Set(ctx, user.Record)
	}))
}

type currencyPreferenceDB struct {
	dal.DB
	reads     int
	readError error
}

func (db *currencyPreferenceDB) Get(ctx context.Context, entry record.Record) error {
	db.reads++
	if db.readError != nil {
		return db.readError
	}
	return db.DB.Get(ctx, entry)
}
