package api4notificator

import (
	"github.com/sneat-co/sneat-go-core/apicore"
)

// verifyAuthenticatedRequestAndDecodeBody is a seam over apicore's helper (matching
// the trackus/api4trackus convention) so handlers stay testable: a test swaps it to
// inject an authenticated user context and a decoded body without a real HTTP auth
// token.
var verifyAuthenticatedRequestAndDecodeBody = apicore.VerifyAuthenticatedRequestAndDecodeBody

// verifyAuthenticatedRequest is the body-less counterpart used by GET handlers (which
// carry no request body to decode): it only verifies auth and builds the user context.
// Same testability contract — a test swaps it to inject an authenticated caller.
var verifyAuthenticatedRequest = apicore.VerifyRequestAndCreateUserContext
