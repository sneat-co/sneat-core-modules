package facade4invitus

import (
	"errors"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
)

// inviteTries limits wrong tries in everything here that looks up an invite
// for a person. It is a seam for tests.
var inviteTries = tries4invitus.Shared

// unknownInvite marks the answer for an invite that does not exist for the
// caller. The answer itself does not change.
type unknownInvite struct{ err error }

func (e unknownInvite) Error() string { return e.err.Error() }
func (e unknownInvite) Unwrap() error { return e.err }

// Original keeps the error type in the response of the API, see httpserver.
func (e unknownInvite) Original() error { return e.err }

func outcomeOf(err error) tries4invitus.Outcome {
	var unknown unknownInvite
	switch {
	case errors.As(err, &unknown), record.IsNotFound(err), errors.Is(err, ErrInviteSpaceDoesNotMatch):
		return tries4invitus.NoSuchCode
	case errors.Is(err, ErrInvitePinDoesNotMatch), errors.Is(err, errJoinInfoPin):
		return tries4invitus.WrongPIN
	}
	return tries4invitus.Right
}
