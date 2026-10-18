package facade4auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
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
	return createUserRecords(ctx, userToCreate, isCreateDefaultSpaces, "")
}

// CreateUserRecordsForApp records a first-registration event for the trusted
// catalog app in the same transaction as user initialization. appID must come
// from a known catalog selection or trusted host configuration.
func CreateUserRecordsForApp(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (params CreateUserWorkerParams, err error) {
	if _, ok := LookupRegistrationApp(appID); !ok {
		return params, fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
	}
	return createUserRecords(ctx, userToCreate, isCreateDefaultSpaces, appID)
}

func createUserRecords(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (params CreateUserWorkerParams, err error) {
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

	err = dal4userus.RunUserWorker(ctx, false,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
			params = CreateUserWorkerParams{
				UserWorkerParams: userWorkerParams,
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

	// TODO: Should we do it after spaces creation so we update user with spaces brief?
	// Caution required as can be tricky - check createDefaultUserSpacesTx does not expect user record to exist.
	if err = createOrUpdateUserRecord(userInfo, userToCreate, params); err != nil {
		return
	}

	if isCreateDefaultSpaces && (!params.User.Record.Exists() || len(params.User.Data.Spaces) == 0) {
		if err = createDefaultUserSpacesTx(ctx, tx, params); err != nil {
			return fmt.Errorf("failed to create default user spaces: %w", err)
		}
	}
	if appID != "" {
		userID := params.User.ID
		if userID == "" {
			return fmt.Errorf("registration event has no verified user ID")
		}
		if _, _, err = RecordUserAppRegistrationTx(ctx, tx, userID, appID, time.Now()); err != nil {
			return fmt.Errorf("failed to record app registration: %w", err)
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
		id = strings.ToLower(strings.TrimSpace(id))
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
	user.Data.Gender = "unknown"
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
		user.Data.Title = placeholderUserTitle(user, userInfo, userToCreate.AuthAccount)
	}
	//_ = dbo4linkage.UpdateRelatedIDs( &user.Data.WithRelated, &user.Data.WithRelatedIDs)
	if err := user.Data.Validate(); err != nil {
		return fmt.Errorf("user record prepared for insert is not valid: %w", err)
	}
	return nil
}

// placeholderUserTitle is the title of a user record created with no names: a record must have a name or a title.
// It is the email, else the best identifier the verified token holds (a phone sign-in has no email),
// and as a last resort the user ID.
func placeholderUserTitle(user dbo4userus.UserEntry, userInfo *sneatauth.AuthUserInfo, account appuser.AccountKey) string {
	candidates := []string{user.Data.Email}
	for _, ui := range userInfo.ProviderUserInfo {
		if ui != nil {
			candidates = append(candidates, ui.DisplayName, ui.PhoneNumber)
		}
	}
	candidates = append(candidates, account.ID)
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c != "" {
			return c
		}
	}
	return user.ID
}

func updateUserRecordWithInitData(userToCreate dto4auth.DataToCreateUser, params *dal4userus.UserWorkerParams) error {
	hadNames := params.User.Data.Names != nil && !params.User.Data.Names.IsEmpty()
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

	if userToCreate.IanaTimezone != "" && (params.User.Data.Timezone == nil || params.User.Data.Timezone.Iana == "") {
		if params.User.Data.Timezone == nil {
			params.User.Data.Timezone = &dbmodels.Timezone{}
		}
		params.User.Data.Timezone.Iana = userToCreate.IanaTimezone
		params.UserUpdates = append(params.UserUpdates, update.ByFieldName("timezone.iana", userToCreate.IanaTimezone))
		params.User.Record.MarkAsChanged()
	}
	// The title is a placeholder (see placeholderUserTitle) while the user has no names; real names replace it.
	if (params.User.Data.Title == params.User.Data.Email || !hadNames) && params.User.Data.Title != "" && params.User.Data.Names != nil && !params.User.Data.Names.IsEmpty() {
		params.User.Data.Title = ""
		params.UserUpdates = append(params.UserUpdates, update.ByFieldName("title", update.DeleteField))
		params.User.Record.MarkAsChanged()
	}
	return nil
}
