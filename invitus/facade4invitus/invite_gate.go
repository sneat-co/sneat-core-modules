package facade4invitus

import (
	"fmt"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// InviteGatedCode is the stable code that starts the message of
// ErrInviteGated, so HTTP clients can recognise the refusal.
const InviteGatedCode = "invite_gated"

// ErrInviteGated refuses a claim of a product-gated invite (see
// dbo4invitus.InviteDbo.Gate) by a caller that did not pass the matching
// AllowGate option. It wraps facade.ErrForbidden, so HTTP routes answer 403.
var ErrInviteGated = fmt.Errorf("%w: %s: this invite can only be accepted through the product that issued it",
	facade.ErrForbidden, InviteGatedCode)

// ClaimOption tunes ClaimPersonalInviteWithOptions.
type ClaimOption func(*claimOptions)

type claimOptions struct {
	allowedGates []string
}

// AllowGate lets an in-process caller claim invites gated by `gate` (see
// dbo4invitus.InviteDbo.Gate). Only the product that owns the gate passes it,
// after its own checks; Sneat's public routes never do. Ungated invites stay
// claimable with or without this option.
func AllowGate(gate string) ClaimOption {
	return func(o *claimOptions) {
		o.allowedGates = append(o.allowedGates, gate)
	}
}

func newClaimOptions(opts []ClaimOption) claimOptions {
	var o claimOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// validateInviteGate refuses a gated invite unless the caller allowed its
// gate. It writes nothing.
func validateInviteGate(invite *dbo4invitus.InviteDbo, o claimOptions) error {
	if invite.Gate == "" {
		return nil
	}
	for _, allowed := range o.allowedGates {
		if allowed == invite.Gate {
			return nil
		}
	}
	return ErrInviteGated
}

// isReusableForRequestedGate keeps a stored invite only when it carries the
// gate the create request asked for: reuse must never hand back an ungated
// invite for a gated request, nor a gated one for an ungated request.
func isReusableForRequestedGate(storedGate, requestedGate string) bool {
	return storedGate == requestedGate
}
