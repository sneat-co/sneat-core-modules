package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// OpenInvite is the first look of a product, in process, at the invite of a code
// and a PIN that a person opened or typed. It limits wrong tries: put the person
// into ctx with facade.NewContextWithUserID or tries4invitus.WithCaller.
//
// belongs says whether an invite is one of the product's own. Any other gets the
// not-found answer of a missing one. A wrong PIN is ErrInvitePinDoesNotMatch and
// says that the code exists, so a product answers it like a missing code. While
// the person has to wait, the error is a *tries4invitus.LimitedError. The status,
// the expiry and the limit are for the product to check.
func OpenInvite(ctx context.Context, getter dal.ReadSession, id, pin string, belongs func(dbo4invitus.InviteDbo) bool) (InviteEntry, error) {
	return openInvite(ctx, getter, GetPersonalInviteByID, id, pin, belongs)
}

func openInvite(ctx context.Context, getter dal.ReadSession, read readInvite, id, pin string, belongs func(dbo4invitus.InviteDbo) bool) (invite InviteEntry, err error) {
	try, err := inviteTries.Begin(ctx, id, pin)
	if err != nil {
		return invite, err
	}
	defer settle(try, &err, id)
	if invite, err = read(ctx, getter, id); err != nil {
		return invite, err
	}
	if !belongs(*invite.Data) {
		return noInvite(id)
	}
	if !invitePinMatches(invite.Data.Pin, pin) {
		return InviteEntry{}, ErrInvitePinDoesNotMatch
	}
	return invite, nil
}
