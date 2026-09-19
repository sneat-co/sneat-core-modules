// Copyright 2026 Sneat.app

// Package const4oauth contains shared OAuth authorization-server constants.
package const4oauth

const (
	ExtensionID = "oauth"

	DeviceAuthorizationsCollection = "oauthDeviceAuthorizations"
	DeviceUserCodesCollection      = "oauthDeviceUserCodes"
	AuthorizationCodesCollection   = "oauthAuthorizationCodes"

	DeviceGrantType    = "urn:ietf:params:oauth:grant-type:device_code"
	AuthorizationGrant = "authorization_code"
	FirebaseTokenType  = "urn:ietf:params:oauth:token-type:firebase-custom-token"

	ClientIDSneatCLI   = "sneat-cli"
	ClientIDDataTugCLI = "datatug-cli"
	ClientIDSneatWeb   = "sneat-web"
	ClientIDDataTugWeb = "datatug-web"
)
