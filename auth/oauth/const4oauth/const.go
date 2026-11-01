// Copyright 2026 Sneat.app

// Package const4oauth contains shared OAuth authorization-server constants.
package const4oauth

const (
	ExtensionID = "oauth"

	DeviceAuthorizationsCollection = "deviceAuthorizations"
	DeviceUserCodesCollection      = "deviceUserCodes"
	AuthorizationCodesCollection   = "oauthAuthorizationCodes"

	DeviceGrantType    = "urn:ietf:params:oauth:grant-type:device_code"
	AuthorizationGrant = "authorization_code"
	FirebaseTokenType  = "urn:ietf:params:oauth:token-type:firebase-custom-token"

	ClientIDSneatCLI   = "sneat-cli"
	ClientIDDataTugCLI = "datatug-cli"
	ClientIDSneatWeb   = "sneat-web"
	ClientIDDataTugWeb = "datatug-web"

	ClientIDDataTugAuthorityCLI = "datatug-authority-cli-v1"
	ClientIDDataTugAuthorityWeb = "datatug-authority-web-v1"
)

// IsAuthorityClientIdentifier reserves both client IDs and their exact
// audiences for the bound authority composition, across every realm.
func IsAuthorityClientIdentifier(value string) bool {
	return value == ClientIDDataTugAuthorityCLI || value == ClientIDDataTugAuthorityWeb
}
