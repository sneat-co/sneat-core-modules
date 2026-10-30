package facade4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
)

// Stable codes that start the message of the refusals below, so clients can
// recognise them.
const (
	InviteAttemptsExceededCode = "invite_attempts_exceeded"
	InviteUnavailableCode      = "invite_unavailable"
)

var (
	// ErrInviteAttemptsExceeded refuses every PIN, the right one too, once a
	// short-PIN invite has used up its attempts, so it says nothing about the
	// PIN. It wraps facade.ErrForbidden, so HTTP routes answer 403.
	ErrInviteAttemptsExceeded = fmt.Errorf("%w: %s: too many wrong PINs for this invite, ask for a new invite",
		facade.ErrForbidden, InviteAttemptsExceededCode)

	// ErrInviteUnavailable refuses an invite that join_info must not describe.
	// It is the same for every reason, so it does not say which one applied.
	ErrInviteUnavailable = fmt.Errorf("%w: %s: this invite is no longer available",
		facade.ErrForbidden, InviteUnavailableCode)
)

// invitePinAttemptLimit is how many wrong PINs a legacy short-PIN invite takes over
// its whole life, summed over join_info, accept and decline and over every caller.
// New invites all have long PINs (see NewInvitePin).
//
// The budget has to be per invite: join_info has no signed-in user, an attacker
// can open more accounts, and a client address can be forged or rotated. It has
// no time window because invites do not expire in practice, so any window would
// add up to the whole PIN space in the end. With 4 digits an attacker's chance
// is 5 in 10,000 per invite.
//
// The cost is that anyone holding the ID of such an invite can use it up with 5
// wrong guesses. The damage is bounded: it takes the invite, not the invitee's
// access, since asking for an invite again replaces it with a long-PIN one under a
// new ID (see CreateOrReuseInviteToContact).
//
// A right PIN never resets the count: the real invitee opening their link would
// hand the attacker another 5 guesses.
const invitePinAttemptLimit = 5

// isLongInvitePin reports whether a PIN is long enough that guessing it is
// hopeless without any limit: 10^18 values. Such an invite is exempt from the
// attempt limit, so nobody can lock its real invitee out, and wrong guesses write
// nothing, so they cannot be used to run up writes on the invite either. Reads of
// such an invite stay out of transactions (see CheckInvitePin), so guesses cannot
// hold up the real invitee's claim either.
func isLongInvitePin(pin string) bool {
	return len(pin) >= longInvitePinDigits
}

// inviteAttemptsUsedUp reports whether the invite refuses every further PIN.
func inviteAttemptsUsedUp(invite *dbo4invitus.InviteDbo) bool {
	return !isLongInvitePin(invite.Pin) && invite.PinFailures >= invitePinAttemptLimit
}

// spendInvitePinAttempt decides one PIN attempt inside the caller's transaction
// and returns either nil (right PIN), ErrInvitePinDoesNotMatch or
// ErrInviteAttemptsExceeded as refusal.
//
// A refusal must reach the caller of the transaction, not abort it: the
// transaction has to commit for a wrong guess to count. So the caller keeps the
// refusal, returns nil from its worker, and returns the refusal after the commit.
// err is a store failure and aborts the transaction, so the attempt fails closed.
func spendInvitePinAttempt(ctx context.Context, tx dal.ReadwriteTransaction, invite InviteEntry, pin string) (refusal, err error) {
	if inviteAttemptsUsedUp(invite.Data) {
		return ErrInviteAttemptsExceeded, nil
	}
	if invitePinMatches(invite.Data.Pin, pin) {
		return nil, nil
	}
	if isLongInvitePin(invite.Data.Pin) {
		return ErrInvitePinDoesNotMatch, nil
	}
	invite.Data.PinFailures++
	if err = tx.Update(ctx, invite.Key, []update.Update{update.ByFieldName("pinFailures", invite.Data.PinFailures)}); err != nil {
		return nil, fmt.Errorf("failed to count a wrong invite PIN: %w", err)
	}
	if invite.Data.PinFailures == invitePinAttemptLimit {
		logus.Warningf(ctx, "invite %s used up its %d PIN attempts", invite.ID, invitePinAttemptLimit)
	}
	return ErrInvitePinDoesNotMatch, nil
}

// isWrongLongInvitePin reports a wrong PIN that can be refused without a
// transaction: a long PIN's check depends on nothing that a transaction protects.
func isWrongLongInvitePin(invite InviteEntry, pin string) bool {
	return isLongInvitePin(invite.Data.Pin) && !invitePinMatches(invite.Data.Pin, pin)
}

// CheckInvitePin is the PIN check for a caller that reads an invite without
// claiming it. Use it, never a compare of its own, wherever an answer depends on
// the PIN, so that every such route draws on the invite's one attempt budget. It
// returns the stored invite, or ErrInvitePinDoesNotMatch or
// ErrInviteAttemptsExceeded, or a not-found or store error. A caller that claims
// goes through ClaimPersonalInvite or ClaimInvite, which check the PIN themselves.
func CheckInvitePin(ctx context.Context, db dal.DB, inviteID, pin string) (invite InviteEntry, err error) {
	if invite, err = GetPersonalInviteByID(ctx, db, inviteID); err != nil {
		return invite, err
	}
	return verifyInvitePin(ctx, db, invite, pin)
}

// verifyInvitePin checks a PIN against an invite read outside a transaction. Only a
// short PIN with attempts left needs one, and then the right PIN has to write too.
//
// Without that write, a wrong guess can lose its transaction to the other guesses
// of a burst, at no cost to the attacker, while the right one only reads and always
// gets through: parallel bursts walked the PIN space past the budget. With it, a
// right guess is one commit among the others, so it comes in the first few commits
// no more often than chance, and the writes are bounded by the commits that count.
// spendInvitePinAttempt cannot do this write itself: a claim goes on to read after it.
func verifyInvitePin(ctx context.Context, db dal.DB, invite InviteEntry, pin string) (InviteEntry, error) {
	if inviteAttemptsUsedUp(invite.Data) {
		return invite, ErrInviteAttemptsExceeded
	}
	if isLongInvitePin(invite.Data.Pin) {
		if isWrongLongInvitePin(invite, pin) {
			return invite, ErrInvitePinDoesNotMatch
		}
		return invite, nil
	}
	inviteID := invite.ID
	var refusal error
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if invite, err = GetPersonalInviteByID(ctx, tx, inviteID); err != nil {
			return err
		}
		if refusal, err = spendInvitePinAttempt(ctx, tx, invite, pin); err != nil || refusal != nil {
			return err
		}
		return tx.Update(ctx, invite.Key, []update.Update{update.ByFieldName("pinFailures", invite.Data.PinFailures)})
	})
	if err != nil {
		return invite, fmt.Errorf("failed to check the PIN of invite %s: %w", inviteID, err)
	}
	return invite, refusal
}
