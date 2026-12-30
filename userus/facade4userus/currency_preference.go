package facade4userus

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/crediterra/money"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-core-modules/userus/internal/currencytender"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"golang.org/x/text/language"
)

type CurrencySource string

const (
	CurrencyExplicit     CurrencySource = "explicit"
	CurrencySpacePrimary CurrencySource = "space_primary"
	CurrencyUserPrimary  CurrencySource = "user_primary"
	CurrencySpaceCountry CurrencySource = "space_country"
	CurrencyUserCountry  CurrencySource = "user_country"
)

// CurrencySuggestion preserves the winning choice even when a particular feature cannot use it.
type CurrencySuggestion struct {
	Currency     money.CurrencyCode
	Source       CurrencySource
	NeedsCountry bool
}

// ResolveCurrencyDefault applies the shared preference order without I/O.
// The caller decides which currencies its particular feature supports.
func ResolveCurrencyDefault(explicit money.CurrencyCode, space, user dto4userus.CurrencyDefaults) CurrencySuggestion {
	if explicit != "" {
		return CurrencySuggestion{Currency: explicit, Source: CurrencyExplicit}
	}
	if space.PrimaryCurrency != "" {
		return CurrencySuggestion{Currency: space.PrimaryCurrency, Source: CurrencySpacePrimary}
	}
	if user.PrimaryCurrency != "" {
		return CurrencySuggestion{Currency: user.PrimaryCurrency, Source: CurrencyUserPrimary}
	}
	spaceCode, spaceCountryKnown := CurrencyForCountry(space.CountryID)
	if spaceCode != "" {
		return CurrencySuggestion{Currency: spaceCode, Source: CurrencySpaceCountry}
	}
	userCode, userCountryKnown := CurrencyForCountry(user.CountryID)
	if userCode != "" {
		return CurrencySuggestion{Currency: userCode, Source: CurrencyUserCountry}
	}
	if spaceCountryKnown {
		return CurrencySuggestion{Source: CurrencySpaceCountry}
	}
	if userCountryKnown {
		return CurrencySuggestion{Source: CurrencyUserCountry}
	}
	return CurrencySuggestion{NeedsCountry: true}
}

// ResolveCurrencyDefaultForUser reads the owner only when the explicit choice
// and Space primary currency are empty. The caller must check Space access and
// feature eligibility before asking for a suggestion.
func ResolveCurrencyDefaultForUser(ctx facade.ContextWithUser, explicit money.CurrencyCode, space dto4userus.CurrencyDefaults) (CurrencySuggestion, error) {
	if explicit != "" || space.PrimaryCurrency != "" {
		return ResolveCurrencyDefault(explicit, space, dto4userus.CurrencyDefaults{}), nil
	}
	preference, err := GetCurrencyPreference(ctx)
	if err != nil {
		return CurrencySuggestion{}, err
	}
	return ResolveCurrencyDefault("", space, preference.CurrencyDefaults), nil
}

// CurrencyForCountry uses the embedded CLDR tender dates. A known country need not have a suggestion.
func CurrencyForCountry(countryID string) (code money.CurrencyCode, known bool) {
	if len(countryID) != 2 || IsUnknownCountryID(countryID) {
		return "", false
	}
	region, err := language.ParseRegion(countryID)
	if err != nil || !region.IsCountry() {
		return "", false
	}
	return currencytender.ForRegion(region.String(), time.Now()), true
}

// GetCurrencyPreference reads the authenticated user's active profile by key.
func GetCurrencyPreference(ctx facade.ContextWithUser) (dto4userus.CurrencyPreference, error) {
	userID := currencyPreferenceActor(ctx)
	if userID == "" {
		return dto4userus.CurrencyPreference{}, facade.ErrUnauthorized
	}
	user, err := loadCurrencyUser(ctx, nil, userID)
	if err != nil {
		return dto4userus.CurrencyPreference{}, err
	}
	return currencyPreference(user), nil
}

// SetPrimaryCurrency applies an explicit, revision-bound self preference change.
func SetPrimaryCurrency(ctx facade.ContextWithUser, request dto4userus.SetPrimaryCurrencyRequest) error {
	userID := currencyPreferenceActor(ctx)
	if userID == "" || userID != request.UserID {
		return facade.ErrUnauthorized
	}
	if err := request.Validate(); err != nil {
		return err
	}
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user, err := loadCurrencyUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.Data.PrimaryCurrency == request.Currency {
			return nil
		}
		if user.Data.Version < 0 || user.Data.Version == math.MaxInt || strconv.Itoa(user.Data.Version) != request.ExpectedRevision {
			return facade.ErrConflict
		}
		updates, err := user.Data.SetPrimaryCurrency(request.Currency)
		if err == nil {
			now := time.Now()
			user.Data.IncreaseVersion(now, userID)
			updates = append(updates, user.Data.GetUpdates()...)
			err = dal4userus.TxUpdateUser(ctx, tx, now, user.Key, updates)
		}
		return err
	})
}

func currencyPreferenceActor(ctx facade.ContextWithUser) string {
	if ctx == nil || ctx.User() == nil {
		return ""
	}
	return ctx.User().GetUserID()
}

func loadCurrencyUser(ctx context.Context, reader dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
	user, err := dal4userus.GetUserByID(ctx, reader, userID)
	if record.IsNotFound(err) || err == nil && !user.Record.Exists() {
		return user, facade.ErrNotFound
	}
	if err != nil {
		return user, err
	}
	if user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" {
		return user, facade.ErrForbidden
	}
	return user, nil
}

func currencyPreference(user dbo4userus.UserEntry) dto4userus.CurrencyPreference {
	defaults := dto4userus.CurrencyDefaults{
		PrimaryCurrency: user.Data.PrimaryCurrency,
		CountryID:       user.Data.CountryID,
	}
	return dto4userus.CurrencyPreference{
		CurrencyDefaults:  defaults,
		UserID:            user.ID,
		Revision:          strconv.Itoa(user.Data.Version),
		SuggestedCurrency: ResolveCurrencyDefault("", dto4userus.CurrencyDefaults{}, defaults).Currency,
	}
}
