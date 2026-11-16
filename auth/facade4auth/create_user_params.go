package facade4auth

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
)

type CreateUserWorkerParams struct {
	*dal4userus.UserWorkerParams
	record.Changes

	// ReferralCodes are the public referral codes presented with this init.
	// They reach the registration referral hook only on a first registration
	// in a bound app; see SetRegistrationReferralHook.
	ReferralCodes dto4userus.ReferralCodes
}
