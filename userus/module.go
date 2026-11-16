package userus

import (
	"fmt"

	"github.com/sneat-co/sneat-core-modules/userus/api4userus"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/delays4userus"
	"github.com/sneat-co/sneat-go-core/extension"
)

func Extension() extension.Config {
	config, err := ExtensionWithOptions("", "")
	if err != nil {
		panic(err)
	}
	return config
}

// ExtensionWithOptions configures trusted registration and operator access
// identities for this host. Missing operatorUIDsConfig remains deny-all.
func ExtensionWithOptions(appID, operatorUIDsConfig string) (extension.Config, error) {
	if appID != "" {
		if _, ok := const4userus.LookupRegistrationApp(appID); !ok {
			return nil, fmt.Errorf("unknown trusted registration app %q", appID)
		}
	}
	return extension.NewExtension(const4userus.ExtensionID,
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			if err := api4userus.RegisterHttpRoutesWithOptions(handle, appID, operatorUIDsConfig); err != nil {
				panic(err)
			}
		}),
		extension.RegisterDelays(delays4userus.InitDelays4userus),
	), nil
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
