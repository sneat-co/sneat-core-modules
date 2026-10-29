package sneat_core_modules

import (
	"os"

	"github.com/sneat-co/sneat-core-modules/auth"
	"github.com/sneat-co/sneat-core-modules/generic"
	"github.com/sneat-co/sneat-core-modules/invitus"
	"github.com/sneat-co/sneat-core-modules/linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus"
	"github.com/sneat-co/sneat-core-modules/userus"
	"github.com/sneat-co/sneat-go-core/extension"
)

const OperatorUIDsConfigEnv = "SNEAT_OPERATOR_UIDS"

// CoreExtensions returns the core module extensions.
//
// NOTE: contactus is intentionally NOT included here. It has been extracted into its own
// module (github.com/sneat-co/contactus/backend); consumers must register
// contactusext.Extension() themselves at the application composition root. Including it here
// would force core-modules to import the contactus module and re-create a module cycle.
func CoreExtensions() []extension.Config {
	configs, err := CoreExtensionsWithOptions(CoreExtensionsOptions{
		OperatorUIDs: os.Getenv(OperatorUIDsConfigEnv),
	})
	if err != nil {
		// An invalid composition must stop startup without exposing configuration
		// values such as operator UIDs in panic output.
		panic("sneat-core-modules: core extension configuration unavailable")
	}
	return configs
}

// CoreExtensionsOptions contains deployment configuration for shared modules.
// Empty operator configuration leaves the private customer profile deny-all.
type CoreExtensionsOptions struct {
	OperatorUIDs string
}

// CoreExtensionsWithOptions returns the core extensions with host-supplied
// operator identities. Each core route set, including userus, is composed once.
func CoreExtensionsWithOptions(options CoreExtensionsOptions) ([]extension.Config, error) {
	users, err := userus.ExtensionWithOptions("", options.OperatorUIDs)
	if err != nil {
		return nil, err
	}
	RegisterCoreSpaceDataCleanup()
	return []extension.Config{
		auth.Extension(),
		generic.Extension(),
		invitus.Extension(),
		linkage.Extension(),
		spaceus.Extension(),
		users,
	}, nil
}
