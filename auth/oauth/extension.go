// Copyright 2026 Sneat.app

// Package oauth composes the shared OAuth authorization extension.
package oauth

import (
	"github.com/sneat-co/sneat-core-modules/auth/oauth/api4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/extension"
)

func Extension(service *facade4oauth.Service, web api4oauth.FirebaseWebConfig) extension.Config {
	return extension.NewExtension(
		const4oauth.ExtensionID,
		extension.RegisterKnownHosts(web.ServedHosts()...),
		extension.RegisterRoutes(func(handle extension.HTTPHandleFunc) {
			if err := api4oauth.RegisterHTTPRoutes(handle, service, web); err != nil {
				panic(err)
			}
		}),
	)
}
