package facade4auth

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
)

// RegistrationReferralWriter stages the referral credit in the registration
// transaction. It runs only after the registration marker was created.
type RegistrationReferralWriter = func(ctx context.Context, tx dal.ReadwriteTransaction) error

// RegistrationReferralHook prepares the credit of the presented referral
// codes for (userID, appID). It runs at the top of the registration worker,
// BEFORE anything is staged or written, because Firestore refuses a read after
// a write in one transaction: it may read (the invites, say) but must not
// write. It returns the writer to run if the registration turns out to be the
// first one for the app, or nil for nothing to write. Invalid codes are never
// an error; an error means an infrastructure failure and fails the init.
//
// The auth module never imports the referral owner: a host (sneat-go wiring)
// installs the hook. A nil hook, the default, is the off switch.
type RegistrationReferralHook = func(ctx context.Context, tx dal.ReadSession, userID, appID string, codes dto4userus.ReferralCodes) (RegistrationReferralWriter, error)

var registrationReferralHook RegistrationReferralHook

// SetRegistrationReferralHook installs the referral hook; nil disables it.
func SetRegistrationReferralHook(hook RegistrationReferralHook) {
	registrationReferralHook = hook
}

// prepareRegistrationReferral calls the hook when one is installed, the app is
// bound and codes were presented.
func prepareRegistrationReferral(ctx context.Context, tx dal.ReadSession, userID, appID string, codes dto4userus.ReferralCodes) (RegistrationReferralWriter, error) {
	hook := registrationReferralHook
	if hook == nil || appID == "" || len(codes) == 0 {
		return nil, nil
	}
	return hook(ctx, tx, userID, appID, codes)
}
