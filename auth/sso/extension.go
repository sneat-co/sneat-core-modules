// Copyright 2026 Sneat.app

package sso

import (
	"github.com/sneat-co/sneat-core-modules/auth/sso/api4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-go-core/extension"
)

func Extension(service *facade4sso.Service, authenticator facade4sso.Authenticator) extension.Config {
	return extension.NewExtension(
		const4sso.ExtensionID,
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			if err := api4sso.RegisterHTTPRoutes(handle, service, authenticator); err != nil {
				panic(err)
			}
		}),
	)
}
