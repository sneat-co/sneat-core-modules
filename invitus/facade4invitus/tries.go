package facade4invitus

import (
	"errors"
	"strings"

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

// withoutCode is err without the code of an invite in its text, because the text
// of an error reaches the log.
type withoutCode struct {
	err  error
	code string
}

func (e withoutCode) Error() string   { return strings.ReplaceAll(e.err.Error(), e.code, "***") }
func (e withoutCode) Unwrap() error   { return e.err }
func (e withoutCode) Original() error { return e.err } // see unknownInvite

// HideCode keeps the code of an invite out of the text of err. Whoever returns
// an error about an invite that a caller named uses it.
func HideCode(err error, code string) error {
	if err == nil || code == "" || !strings.Contains(err.Error(), code) {
		return err
	}
	return withoutCode{err, code}
}

// settle ends the lookup of code. Everything that begins a try defers it.
func settle(try *tries4invitus.Try, err *error, code string) {
	try.End(outcomeOf(*err))
	*err = HideCode(*err, code)
}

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
