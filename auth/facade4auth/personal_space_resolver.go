// Copyright 2026 Sneat.co
package facade4auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/strongoauth"
)

// VerifiedPersonalBootstrap contains auth-account and request-client facts
// supplied by a trusted host binding. The resolver verifies the account
// against the current authenticated principal before creating a missing user.
// Existing users do not need these facts and never receive profile updates.
type VerifiedPersonalBootstrap struct {
	AuthAccount  appuser.AccountKey
	RemoteClient dbmodels.RemoteClientInfo
}

const personalSpaceRequestID = "datatug-personal-account-v1"

var errPersonalBootstrapNeeded = errors.New("personal account requires verified user bootstrap")

func personalAccountUnavailable() error {
	return fmt.Errorf("%w: current personal account is unavailable", facade.ErrUnauthorized)
}

// ResolvePersonalSpace returns the authenticated user's one current personal
// space. A later paid mutation must verify ownership again in its own transaction.
func ResolvePersonalSpace(ctx facade.ContextWithUser, bootstrap *VerifiedPersonalBootstrap) (coretypes.SpaceID, error) {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" {
		return "", personalAccountUnavailable()
	}
	userID := ctx.User().GetUserID()
	if err := accountguard.CheckRequiredUID(userID); err != nil {
		return "", fmt.Errorf("%w: %w", facade.ErrUnauthorized, err)
	}
	spaceID, err := resolvePersonalSpaceTx(ctx, nil, nil)
	if errors.Is(err, errPersonalBootstrapNeeded) {
		userInfo, userToCreate, prepErr := preparePersonalBootstrap(ctx, userID, bootstrap)
		if prepErr != nil {
			return "", prepErr
		}
		spaceID, err = resolvePersonalSpaceTx(ctx, userInfo, &userToCreate)
	}
	if err != nil {
		return "", err
	}
	// The creation transaction only has an in-memory new space. Verify the
	// committed user and space together before returning an account ID.
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return "", err
	}
	if err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return facade4spaceus.VerifyPersonalSpaceOwner(ctx, tx, userID, spaceID)
	}); err != nil {
		return "", err
	}
	return spaceID, nil
}

func preparePersonalBootstrap(ctx context.Context, userID string, bootstrap *VerifiedPersonalBootstrap) (*sneatauth.AuthUserInfo, dto4auth.DataToCreateUser, error) {
	var dto dto4auth.DataToCreateUser
	if err := accountguard.CheckRequiredUID(userID); err != nil {
		return nil, dto, fmt.Errorf("%w: %w", facade.ErrUnauthorized, err)
	}
	if bootstrap == nil || bootstrap.AuthAccount.App != "" || strongoauth.ValidateAuthProviderID(bootstrap.AuthAccount.Provider) != nil {
		return nil, dto, personalAccountUnavailable()
	}
	info, err := sneatauth.GetUserInfo(ctx, userID)
	if err != nil {
		return nil, dto, fmt.Errorf("read verified auth principal: %w", err)
	}
	if info == nil || info.AuthProviderUserInfo == nil || info.UID != userID || info.Disabled {
		return nil, dto, personalAccountUnavailable()
	}
	if err = accountguard.CheckRequiredUID(info.UID); err != nil {
		return nil, dto, fmt.Errorf("%w: %w", facade.ErrUnauthorized, err)
	}
	matches := 0
	if personalBootstrapMatches(bootstrap.AuthAccount, info.AuthProviderUserInfo) {
		matches++
	}
	for _, provider := range info.ProviderUserInfo {
		if provider == nil {
			return nil, dto, personalAccountUnavailable()
		}
		if personalBootstrapMatches(bootstrap.AuthAccount, provider) {
			matches++
		}
	}
	if matches != 1 {
		return nil, dto, personalAccountUnavailable()
	}
	dto = dto4auth.DataToCreateUser{
		AuthAccount:     bootstrap.AuthAccount,
		Email:           info.Email,
		EmailIsVerified: info.EmailVerified,
		Names:           person.NameFields{FullName: info.DisplayName},
		RemoteClient:    bootstrap.RemoteClient,
	}
	if err = dto.Validate(); err != nil {
		return nil, dto4auth.DataToCreateUser{}, fmt.Errorf("invalid verified user bootstrap: %w", err)
	}
	return info, dto, nil
}

func personalBootstrapMatches(account appuser.AccountKey, info *sneatauth.AuthProviderUserInfo) bool {
	return account.Provider == info.ProviderID && account.ID != "" &&
		(account.ID == info.UID || account.ID == info.Email || account.ID == info.PhoneNumber)
}

func resolvePersonalSpaceTx(ctx facade.ContextWithUser, userInfo *sneatauth.AuthUserInfo, userToCreate *dto4auth.DataToCreateUser) (coretypes.SpaceID, error) {
	var spaceID coretypes.SpaceID
	err := dal4userus.RunUserWorker(ctx, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		if params != nil {
			if err := accountguard.CheckRequiredUID(params.User.ID); err != nil {
				return fmt.Errorf("%w: %w", facade.ErrUnauthorized, err)
			}
		}
		if !params.User.Record.Exists() {
			if userInfo == nil || userToCreate == nil {
				return errPersonalBootstrapNeeded
			}
			createParams := CreateUserWorkerParams{UserWorkerParams: params}
			if err := CreateUserRecordsTxWorker(ctx, tx, userInfo, *userToCreate, &createParams, true); err != nil {
				return err
			}
			for id := range params.User.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal) {
				spaceID = coretypes.SpaceID(id)
			}
			return dal.ApplyChanges(ctx, tx, &createParams.Changes)
		}
		if params.User.Data.MergedIntoUserID != "" {
			return personalAccountUnavailable()
		}
		personal := params.User.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
		if len(personal) > 1 {
			return personalAccountUnavailable()
		}
		if len(personal) == 1 {
			for id := range personal {
				spaceID = coretypes.SpaceID(id)
			}
			return facade4spaceus.VerifyPersonalSpaceOwner(ctx, tx, params.User.ID, spaceID)
		}
		createParams := facade4spaceus.CreateSpaceParams{User: params.User, Changes: new(record.Changes)}
		request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal, RequestID: personalSpaceRequestID}
		if err := facade4spaceus.CreateSpaceTxWorker(ctx, tx, time.Now(), request, &createParams); err != nil {
			return err
		}
		spaceID = createParams.Space.ID
		// CreateSpaceTxWorker validated both new records and staged the owner
		// brief/contact before ApplyChanges. The post-commit verifier below
		// re-reads the persisted user and space together.
		if err := dal.ApplyChanges(ctx, tx, createParams.Changes); err != nil {
			return err
		}
		params.UserUpdates = append(params.UserUpdates, createParams.UserUpdates...)
		return nil
	})
	if err != nil {
		return "", err
	}
	return spaceID, nil
}
