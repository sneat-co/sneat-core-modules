package facade4auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/strongoauth"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// CreateUserRecords sets user title
func CreateUserRecords(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool) (params CreateUserWorkerParams, err error) {
	return createUserRecords(ctx, userToCreate, isCreateDefaultSpaces, "", false, nil)
}

// CreateUserRecordsForApp records a first-registration event for the trusted
// catalog app in the same transaction as user initialization. appID must come
// from a known catalog selection or trusted host configuration.
func CreateUserRecordsForApp(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (params CreateUserWorkerParams, err error) {
	if _, ok := LookupRegistrationApp(appID); !ok {
		return params, fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
	}
	return createUserRecords(ctx, userToCreate, isCreateDefaultSpaces, appID, false, nil)
}

// CreateUserRecordsFromClient is for userToCreate built from an untrusted client request body.
// The email, its verified flag and the auth account are claims: each is kept only if the verified
// token backs it (see trustedClientClaims), otherwise it is dropped and derived from the token.
// A non-empty appID is handled as in CreateUserRecordsForApp.
func CreateUserRecordsFromClient(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (params CreateUserWorkerParams, err error) {
	return CreateUserRecordsFromClientWithReferrals(ctx, userToCreate, isCreateDefaultSpaces, appID, nil)
}

// CreateUserRecordsFromClientWithReferrals is CreateUserRecordsFromClient plus
// the public referral codes the client presented. The codes are validated and
// reach the registration referral hook, if one is installed, only on the first
// registration in the bound app.
func CreateUserRecordsFromClientWithReferrals(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, referralCodes dto4userus.ReferralCodes) (params CreateUserWorkerParams, err error) {
	if appID != "" {
		if _, ok := LookupRegistrationApp(appID); !ok {
			return params, fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
		}
	}
	if err = referralCodes.Validate(); err != nil {
		return params, fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
	}
	return createUserRecords(ctx, userToCreate, isCreateDefaultSpaces, appID, true, referralCodes)
}

func createUserRecords(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, fromClient bool, referralCodes dto4userus.ReferralCodes) (params CreateUserWorkerParams, err error) {
	if err = validateUserToCreate(userToCreate); err != nil {
		err = fmt.Errorf("%w: %v", facade.ErrBadRequest, err)
		return
	}
	userID := ctx.User().GetUserID()
	var userInfo *sneatauth.AuthUserInfo
	if userInfo, err = sneatauth.GetUserInfo(ctx, userID); err != nil {
		err = fmt.Errorf("failed to get user info: %w", err)
		return
	}
	if fromClient {
		userToCreate = trustedClientClaims(userInfo, userToCreate)
	}

	err = dal4userus.RunUserWorker(ctx, false,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
			params = CreateUserWorkerParams{
				UserWorkerParams: userWorkerParams,
				ReferralCodes:    referralCodes,
			}
			if err = CreateUserRecordsTxWorkerForApp(ctx, tx, userInfo, userToCreate, &params, isCreateDefaultSpaces, appID); err != nil {
				return
			}
			if err = dal.ApplyChanges(ctx, tx, &params.Changes); err != nil {
				err = fmt.Errorf("failed to apply changes returned by CreateUserRecordsTxWorker(): %w", err)
			}
			return
		})
	if err != nil {
		return params, fmt.Errorf("failed to init user record and to create default user spaces: %w", err)
	}
	return
}

func CreateUserRecordsTxWorker(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	userInfo *sneatauth.AuthUserInfo, userToCreate dto4auth.DataToCreateUser, // TODO: Does this 2 duplicate each other?
	params *CreateUserWorkerParams,
	isCreateDefaultSpaces bool,
) (err error) {
	return CreateUserRecordsTxWorkerForApp(ctx, tx, userInfo, userToCreate, params, isCreateDefaultSpaces, "")
}

// CreateUserRecordsTxWorkerForApp is the transaction-worker variant used by
// hosts that create users inside a larger transaction (for example SSO/bot
// bootstrap). It adds a first-app-registration marker and outbox event to that
// same transaction.
//
// Every facade entry point passes through here, so this is where the app's
// sign-up policy is enforced: for an app marked NoDefaultSpaces (AskStage) no
// default Spaces are created even when isCreateDefaultSpaces is true.
func CreateUserRecordsTxWorkerForApp(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	userInfo *sneatauth.AuthUserInfo, userToCreate dto4auth.DataToCreateUser,
	params *CreateUserWorkerParams,
	isCreateDefaultSpaces bool,
	appID string,
) (err error) {
	if params == nil {
		panic("params is nil")
	}
	if userInfo == nil {
		panic("userInfo is nil")
	}
	// Hosts call this worker directly, without validateUserToCreate, so the gender is checked here as well:
	// an unknown value is a bad request, never stored and never echoed.
	if err = validateGenderToCreate(userToCreate.Gender); err != nil {
		return fmt.Errorf("%w: %w", facade.ErrBadRequest, err)
	}

	// The app is input: it is validated before the state, so an unknown app is an error even for a
	// refused account. The facade entry points check it too; this guards hosts that call the worker.
	if appID != "" {
		if _, ok := LookupRegistrationApp(appID); !ok {
			return fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
		}
	}

	isNewUser := !params.User.Record.Exists()

	// Init with default Spaces ensures them (owner ruling "A"): any user who lacks a family or a personal
	// Space gets the missing ones, e.g. an AskStage host who created a team Space and later opens another
	// app. createDefaultUserSpacesTx creates only the missing types and links them in the same write, so
	// repeated init creates nothing more. An app marked NoDefaultSpaces (AskStage) never ensures them.
	isCreateDefaultSpaces = isCreateDefaultSpaces && const4userus.CreatesDefaultSpacesOnSignUp(appID)

	// Both checks below only read and run before anything is staged, on every init of an existing account,
	// whatever the app and the Space policy (issues #390, #399):
	//   - A merge tombstone or a user who is not active is refused: the init writes nothing at all, neither
	//     the init data (names, timezone, title) nor a Space nor the registration marker and outbox row. The
	//     refusal is not an error: the caller gets success without Spaces, as before.
	//   - A personal brief ResolvePersonalSpace refuses only stops default Spaces from being created; the
	//     rest of the init proceeds as for any active account (personalSpaceAnomaly).
	if !isNewUser {
		if existingUserInitRefused(ctx, params.User) {
			return nil
		}
		var anomalous bool
		if anomalous, err = personalSpaceAnomaly(ctx, tx, params.User); err != nil {
			return err
		}
		isCreateDefaultSpaces = isCreateDefaultSpaces && !anomalous && !hasAllDefaultSpaces(params.User.Data)
	}

	// Referral codes are read here, before anything below stages or writes:
	// Firestore refuses a read after a write in one transaction.
	var writeReferral RegistrationReferralWriter
	if writeReferral, err = prepareRegistrationReferral(ctx, tx, params.User.ID, appID, params.ReferralCodes); err != nil {
		return fmt.Errorf("failed to prepare referral credit: %w", err)
	}

	if err = createOrUpdateUserRecord(userInfo, userToCreate, params); err != nil {
		return
	}
	if isCreateDefaultSpaces {
		if err = createDefaultUserSpacesTx(ctx, tx, params); err != nil {
			return fmt.Errorf("failed to create default user spaces: %w", err)
		}
	}
	// A new user without a trusted app still gets one app-less event, so
	// operators hear about every registration, e.g. bot sign-ups.
	if appID != "" || isNewUser {
		userID := params.User.ID
		if userID == "" {
			return fmt.Errorf("registration event has no verified user ID")
		}
		var created bool
		if created, _, err = recordRegistrationTx(ctx, tx, userID, appID, isNewUser, time.Now()); err != nil {
			return fmt.Errorf("failed to record app registration: %w", err)
		}
		if created && writeReferral != nil {
			if err = writeReferral(ctx, tx); err != nil {
				return fmt.Errorf("failed to credit referral: %w", err)
			}
		}
	}

	return
}

func createOrUpdateUserRecord(userInfo *sneatauth.AuthUserInfo, userToCreate dto4auth.DataToCreateUser, params *CreateUserWorkerParams) (err error) {
	if params == nil {
		panic("params is nil")
	}
	if !params.User.Record.Exists() {
		if err = createUserRecord(userToCreate, params.User, userInfo); err != nil {
			err = fmt.Errorf("failed to populate new user record data: %w", err)
			return
		}
		if !params.User.Record.HasChanged() {
			params.User.Record.MarkAsChanged()
			params.QueueForInsert(params.User.Record)
		}
	} else if err = updateUserRecordWithInitData(userToCreate, params.UserWorkerParams); err != nil {
		err = fmt.Errorf("failed to update user record data: %w", err)
		// It might be too earlier to add updates to RecordsToUpdate?
		//params.RecordsToUpdate = append(params.RecordsToUpdate, record.Updates{Record: params.User.Record, Updates: params.UserUpdates})
		return
	}
	return
}

// trustedClientClaims keeps what a client claimed about the user's email and auth account only when the
// verified token backs it, so a request body cannot attach someone else's email or account to the user
// (user.accounts is what contacts are matched to users by).
//   - Email is kept when it equals the token's email or the email of a linked provider, else it is dropped
//     and createUserRecord falls back to the token's email.
//   - EmailIsVerified is never taken from the client: it is true only for the token's own email that the
//     token marks as verified.
//   - AuthAccount is kept when a linked provider has the same provider ID and the same email, and is then
//     built from that provider's email; else it is reduced to its provider, which only hints which linked
//     provider to derive the account from.
//
// Clients that send their own Firebase user's email and provider (all of ours) are unaffected.
func trustedClientClaims(userInfo *sneatauth.AuthUserInfo, claimed dto4auth.DataToCreateUser) dto4auth.DataToCreateUser {
	// Exact equality after the normalisation account keys use. Not strings.EqualFold: Unicode folding
	// equates addresses that are distinct keys (U+017F "long s" folds to "s").
	sameEmail := func(a, b string) bool {
		return normalizeAccountID(a) != "" && normalizeAccountID(a) == normalizeAccountID(b)
	}
	var tokenEmail string
	var tokenEmailVerified bool
	if userInfo.AuthProviderUserInfo != nil {
		tokenEmail, tokenEmailVerified = userInfo.Email, userInfo.EmailVerified
	}

	trusted := claimed
	trusted.Email, trusted.EmailIsVerified = "", false
	switch {
	case sameEmail(claimed.Email, tokenEmail):
		trusted.Email, trusted.EmailIsVerified = tokenEmail, tokenEmailVerified
	default:
		for _, ui := range userInfo.ProviderUserInfo {
			if ui != nil && sameEmail(claimed.Email, ui.Email) {
				trusted.Email = ui.Email
				break
			}
		}
	}

	trusted.AuthAccount = appuser.AccountKey{Provider: claimed.AuthAccount.Provider}
	if claimed.AuthAccount.App == "" && claimed.AuthAccount.ID != "" {
		for _, ui := range userInfo.ProviderUserInfo {
			if ui != nil && ui.ProviderID == claimed.AuthAccount.Provider && sameEmail(claimed.AuthAccount.ID, ui.Email) {
				// The key is built from the token's email, never from the claimed string.
				trusted.AuthAccount = appuser.AccountKey{Provider: ui.ProviderID, ID: normalizeAccountID(ui.Email)}
				break
			}
		}
	}
	return trusted
}

// normalizeAccountID is how account IDs are normalised: trimmed and lowercased, as the init_user_record
// handler does for the email it builds an account key from.
func normalizeAccountID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// validateUserToCreate is dto4auth.DataToCreateUser.Validate() except that the auth account is checked only
// when the caller supplied one: createUserRecord derives a missing account from the verified token.
func validateUserToCreate(v dto4auth.DataToCreateUser) error {
	if v.AuthAccount.ID != "" {
		if err := v.AuthAccount.Validate(); err != nil {
			return validation.NewErrBadRequestFieldValue("authAccount", "mismatch with account provider")
		}
	}
	if err := v.RemoteClient.Validate(); err != nil {
		return fmt.Errorf("invalid remote client: %w", err)
	}
	return validateGenderToCreate(v.Gender)
}

// validateGenderToCreate accepts an empty gender or one of dbmodels.Genders. The refused value is not
// echoed: it is untrusted client text.
func validateGenderToCreate(gender dbmodels.Gender) error {
	if !dbmodels.IsKnownGenderOrEmpty(gender) {
		return validation.NewErrBadRequestFieldValue("gender", "unknown gender")
	}
	return nil
}

// authAccountFromToken derives the user's auth account from the provider records of the verified token.
// It prefers the linked provider named by hintProvider, else the first linked provider the app knows.
// The account ID is the provider's email, else its phone number, else its raw ID (GitHub with a private email).
// It returns an empty key when the token holds no usable provider record.
func authAccountFromToken(userInfo *sneatauth.AuthUserInfo, hintProvider string) appuser.AccountKey {
	var fallback appuser.AccountKey
	for _, ui := range userInfo.ProviderUserInfo {
		if ui == nil || strongoauth.ValidateAuthProviderID(ui.ProviderID) != nil {
			continue
		}
		id := ui.Email
		if id == "" {
			id = ui.PhoneNumber
		}
		if id == "" {
			id = ui.UID
		}
		id = normalizeAccountID(id)
		if id == "" || id == "0" || strings.Contains(id, appuser.AccountKeySeparator) {
			continue
		}
		key := appuser.AccountKey{Provider: ui.ProviderID, ID: id}
		if hintProvider != "" && ui.ProviderID == hintProvider {
			return key
		}
		if fallback.IsEmpty() {
			fallback = key
		}
	}
	return fallback
}

func createUserRecord(userToCreate dto4auth.DataToCreateUser, user dbo4userus.UserEntry, userInfo *sneatauth.AuthUserInfo) error {
	if userInfo == nil {
		panic("userInfo is nil")
	}
	user.Data.Status = "active"
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.AgeGroup = "unknown"
	user.Data.Gender = dbmodels.GenderUnknown
	if userToCreate.Gender != "" {
		user.Data.Gender = userToCreate.Gender
	}
	user.Data.CountryID = with.UnknownCountryID

	if !userToCreate.Names.IsEmpty() {
		user.Data.Names = &userToCreate.Names
	}

	if user.Data.Names != nil && user.Data.Names.FullName != "" && (user.Data.Names.FirstName == "" || user.Data.Names.LastName == "") {
		firstName, lastName := person.DeductNamesFromFullName(user.Data.Names.FullName)
		if user.Data.Names.FirstName == "" || firstName != "" {
			user.Data.Names.FirstName = firstName
		}
		if user.Data.Names.LastName == "" || lastName != "" {
			user.Data.Names.LastName = lastName
		}
	}

	user.Data.CreatedAt = time.Now()
	user.Data.CreatedBy = userToCreate.RemoteClient.HostOrApp
	if i := strings.Index(user.Data.CreatedBy, ":"); i > 0 {
		user.Data.CreatedBy = user.Data.CreatedBy[:i]
	}
	user.Data.Created.Client = userToCreate.RemoteClient
	if userToCreate.Email != "" {
		user.Data.Email = userToCreate.Email
		user.Data.EmailVerified = userToCreate.EmailIsVerified
	} else {
		user.Data.Email = userInfo.Email
		user.Data.EmailVerified = userInfo.EmailVerified
	}

	// The auth account is optional in the request (phone sign-in and providers that hide the email
	// have nothing to send), so it is derived from the verified token's provider records when absent.
	// A provider alone, with no ID, is only a hint of which linked provider to use.
	if userToCreate.AuthAccount.ID == "" {
		userToCreate.AuthAccount = authAccountFromToken(userInfo, userToCreate.AuthAccount.Provider)
	}

	if !userToCreate.AuthAccount.IsEmpty() {
		_ = user.Data.AddAccount(userToCreate.AuthAccount)
	}

	if user.Data.Email != "" {
		emailAddress := strings.ToLower(user.Data.Email)
		emailProps := with.CommunicationChannelProps{
			Type:          "primary",
			Verified:      user.Data.EmailVerified,
			AuthProvider:  userToCreate.AuthAccount.Provider,
			CreatedFields: user.Data.CreatedFields,
		}
		if emailAddress != user.Data.Email {
			emailProps.Original = user.Data.Email
			user.Data.Email = emailAddress
		}
		if user.Data.Emails == nil {
			user.Data.Emails = make(map[string]*with.CommunicationChannelProps, 1)
		}
		user.Data.Emails[emailAddress] = &emailProps
	}
	if userToCreate.IanaTimezone != "" {
		user.Data.Timezone = &dbmodels.Timezone{
			Iana: userToCreate.IanaTimezone,
		}
	}
	if user.Data.Title == "" && user.Data.Names.IsEmpty() {
		user.Data.Title = placeholderUserTitle(user, userInfo)
	}
	//_ = dbo4linkage.UpdateRelatedIDs( &user.Data.WithRelated, &user.Data.WithRelatedIDs)
	if err := user.Data.Validate(); err != nil {
		return dbo4userus.InvalidRecordError("user record prepared for insert is not valid", user.ID, err)
	}
	return nil
}

// unnamedUserTitle is the title of a user record created with nothing to name it by. It is deliberately
// not derived from any identifier: the user's contact brief, title included, is copied into the member
// card of their default spaces, which other members see and which is not refreshed when names arrive later.
const unnamedUserTitle = "Unnamed user"

// placeholderUserTitle is the title of a user record created with no names: a record must have a name or a title.
// It is the display name the token's providers hold, else the email, else unnamedUserTitle.
// Never a phone number, a provider's raw ID or the user ID: those would be shown to space members.
func placeholderUserTitle(user dbo4userus.UserEntry, userInfo *sneatauth.AuthUserInfo) string {
	var candidates []string
	if userInfo.AuthProviderUserInfo != nil {
		candidates = append(candidates, userInfo.DisplayName)
	}
	for _, ui := range userInfo.ProviderUserInfo {
		if ui != nil {
			candidates = append(candidates, ui.DisplayName)
		}
	}
	candidates = append(candidates, user.Data.Email)
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c != "" {
			return c
		}
	}
	return unnamedUserTitle
}

// updateUserRecordWithInitData is replaceable so tests can force the existing-user update path to fail.
var updateUserRecordWithInitData = defaultUpdateUserRecordWithInitData

func defaultUpdateUserRecordWithInitData(userToCreate dto4auth.DataToCreateUser, params *dal4userus.UserWorkerParams) error {
	if name := userToCreate.Names; !name.IsEmpty() {
		if name.FullName == "" {
			name.FullName = name.GetFullName()
		}
		if !name.IsEmpty() {
			params.UserUpdates = append(params.UserUpdates, update.ByFieldName("names", name))
			params.User.Record.MarkAsChanged()
		}
		params.User.Data.Names = &name
	}

	// A later init never overwrites a gender the user already has: only an "unknown" one is set. A stored
	// empty gender cannot get here: UserDbo.Validate requires a gender, so RunUserWorker refuses that record
	// at load.
	if g := userToCreate.Gender; dbmodels.IsKnownGender(g) && g != dbmodels.GenderUnknown &&
		params.User.Data.Gender == dbmodels.GenderUnknown {
		params.User.Data.Gender = g
		params.UserUpdates = append(params.UserUpdates, update.ByFieldName("gender", g))
		params.User.Record.MarkAsChanged()
	}

	if userToCreate.IanaTimezone != "" && (params.User.Data.Timezone == nil || params.User.Data.Timezone.Iana == "") {
		if params.User.Data.Timezone == nil {
			params.User.Data.Timezone = &dbmodels.Timezone{}
		}
		params.User.Data.Timezone.Iana = userToCreate.IanaTimezone
		params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"timezone", "iana"}, userToCreate.IanaTimezone))
		params.User.Record.MarkAsChanged()
	}
	// An email or unnamedUserTitle title is a placeholder (see placeholderUserTitle); real names replace it.
	if (params.User.Data.Title == params.User.Data.Email || params.User.Data.Title == unnamedUserTitle) && params.User.Data.Title != "" && params.User.Data.Names != nil && !params.User.Data.Names.IsEmpty() {
		params.User.Data.Title = ""
		params.UserUpdates = append(params.UserUpdates, update.ByFieldName("title", update.DeleteField))
		params.User.Record.MarkAsChanged()
	}
	return nil
}
