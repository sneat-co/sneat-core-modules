package api4userus

import (
	"fmt"
	"net/http"

	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-go-core/extension"
)

// RegisterHttpRoutes initiates users module
func RegisterHttpRoutes(handle extension.HTTPHandleFunc) {
	registerUserRoutes(handle, "")
	RegisterOperatorCustomerProfileRoute(handle, "")
}

// RegisterHttpRoutesForApp binds this shared API's registration event identity
// to a server-selected catalog app. It never reads an app ID from request
// metadata. Invalid configuration is rejected before routes are registered.
func RegisterHttpRoutesForApp(handle extension.HTTPHandleFunc, appID string) error {
	if _, ok := const4userus.LookupRegistrationApp(appID); !ok {
		return fmt.Errorf("unknown trusted registration app %q", appID)
	}
	registerUserRoutes(handle, appID)
	RegisterOperatorCustomerProfileRoute(handle, "")
	return nil
}

// RegisterHttpRoutesWithOptions binds the optional trusted app in one
// composition call. operatorUIDsConfig is deprecated and ignored: operator
// access is the shared admin rule (see RegisterOperatorCustomerProfileRoute).
func RegisterHttpRoutesWithOptions(handle extension.HTTPHandleFunc, appID, operatorUIDsConfig string) error {
	if appID != "" {
		if _, ok := const4userus.LookupRegistrationApp(appID); !ok {
			return fmt.Errorf("unknown trusted registration app %q", appID)
		}
	}
	RegisterHttpRoutesForValidatedApp(handle, appID, operatorUIDsConfig)
	return nil
}

// RegisterHttpRoutesForValidatedApp is RegisterHttpRoutesWithOptions for an
// appID the caller has already checked: it is empty or a registration catalog
// app (const4userus.LookupRegistrationApp), so it cannot fail.
func RegisterHttpRoutesForValidatedApp(handle extension.HTTPHandleFunc, appID, operatorUIDsConfig string) {
	registerUserRoutes(handle, appID)
	RegisterOperatorCustomerProfileRoute(handle, operatorUIDsConfig)
}

func registerUserRoutes(handle extension.HTTPHandleFunc, appID string) {
	if appID != "" {
		handle(http.MethodPost, "/v0/users/init_user_record", httpInitUserRecordForApp(appID))
	} else {
		handle(http.MethodPost, "/v0/users/init_user_record", httpInitUserRecord)
	}
	handle(http.MethodPost, "/v0/users/link_auth_account", httpLinkAuthAccount)
	handle(http.MethodPost, "/v0/users/unlink_auth_account", httpUnlinkAuthAccount) // duplicate of /api4debtus/auth/disconnect
	handle(http.MethodPost, "/v0/users/set_user_country", httpSetUserCountry)
	handle(http.MethodGet, "/v0/users/primary_currency", httpGetPrimaryCurrency)
	handle(http.MethodPost, "/v0/users/set_primary_currency", httpSetPrimaryCurrency)
	//handle(http.MethodPost, "/v0/users/create_user", httpPostCreateUser)
}
