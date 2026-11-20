package userus

import (
	"fmt"

	"github.com/sneat-co/sneat-core-modules/userus/api4userus"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/delays4userus"
	"github.com/sneat-co/sneat-go-core/extension"
)

// Extension returns the shared user module with no trusted registration app
// and deny-all operator access.
func Extension() extension.Config {
	return newExtension("", "")
}

// ExtensionWithOperatorUIDs is ExtensionWithOptions for an unbound app: it has
// no registration app ID to validate, so it cannot fail.
//
// Deprecated: operatorUIDsConfig is ignored; operator access is the shared
// admin rule sneatauth.IsPlatformAdmin. Use Extension.
func ExtensionWithOperatorUIDs(operatorUIDsConfig string) extension.Config {
	return newExtension("", operatorUIDsConfig)
}

// ExtensionWithOptions configures the trusted registration app for this
// host. operatorUIDsConfig is deprecated and ignored: operator access is the
// shared admin rule sneatauth.IsPlatformAdmin.
func ExtensionWithOptions(appID, operatorUIDsConfig string) (extension.Config, error) {
	if appID != "" {
		if _, ok := const4userus.LookupRegistrationApp(appID); !ok {
			return nil, fmt.Errorf("unknown trusted registration app %q", appID)
		}
	}
	return newExtension(appID, operatorUIDsConfig), nil
}

// newExtension builds the module for an appID that is empty or already
// validated against the registration catalog.
func newExtension(appID, operatorUIDsConfig string) extension.Config {
	return extension.NewExtension(const4userus.ExtensionID,
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			api4userus.RegisterHttpRoutesForValidatedApp(handle, appID, operatorUIDsConfig)
		}),
		extension.RegisterDelays(delays4userus.InitDelays4userus),
	)
}

// ExtensionForApp creates the shared user module with a server-selected app
// identity for one-time registration events. Each app host must bind its own
// stable ID; invalid or absent IDs cannot silently classify registrations.
func ExtensionForApp(appID string) (extension.Config, error) {
	if _, ok := const4userus.LookupRegistrationApp(appID); !ok {
		return nil, fmt.Errorf("unknown trusted registration app %q", appID)
	}
	return ExtensionWithOptions(appID, "")
}
