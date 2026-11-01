package facade4invitus

import (
	"context"
	"fmt"
	"github.com/dal-go/dalgo/dal"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// InviteGatedCode is the stable code that starts the message of
// ErrInviteGated, so HTTP clients can recognise the refusal.
const InviteGatedCode = "invite_gated"

// ErrInviteGated refuses a product-gated invite (see
// dbo4spaceus.SpaceDbo.InviteGate) to a caller that did not pass the
// matching AllowGate option, and a mass invite into a gated Space. It wraps
// facade.ErrForbidden, so HTTP routes answer 403.
var ErrInviteGated = fmt.Errorf("%w: %s: this invite can only be accepted through the product that issued it",
	facade.ErrForbidden, InviteGatedCode)

// ClaimOption tunes ClaimPersonalInviteWithOptions.
type ClaimOption func(*claimOptions)

type claimOptions struct {
	allowedGates      []string
	currentAuthority  func(context.Context, dal.ReadSession, ClaimAuthorityFacts) error
	authorityRequired bool
}

// ClaimAuthorityFacts retain the stored gate and target alongside the claimant.
// They are created by the facade after its existing PIN and gate checks.
type ClaimAuthorityFacts struct {
	ClaimantID, SpaceGate, InviteGate, TargetUserID string
}

// RequireCurrentClaimAuthority adds a product's native authority/revision check
// on this claim's own transaction. It cannot replace PIN, gate, current inviter
// role, claimable-target, entitlement or membership checks.
func RequireCurrentClaimAuthority(check func(context.Context, dal.ReadSession, ClaimAuthorityFacts) error) ClaimOption {
	return func(o *claimOptions) { o.currentAuthority = check; o.authorityRequired = true }
}

// AllowGate lets an in-process caller claim invites gated by `gate`. Only the
// product that owns the gate passes it, after its own checks; Sneat's public
// routes never do. Ungated invites stay claimable with or without it.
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

// spaceInviteGate is the Space's invite gate; a Space without data is ungated.
func spaceInviteGate(space dbo4spaceus.SpaceEntry) string {
	if space.Data == nil {
		return ""
	}
	return space.Data.InviteGate
}

// effectiveInviteGate is the gate a claim enforces: the one stamped on the
// invite, else the Space's current one. The fallback also covers invites
// minted before their Space was gated.
func effectiveInviteGate(inviteGate, spaceGate string) string {
	if inviteGate != "" {
		return inviteGate
	}
	return spaceGate
}

// validateInviteGate refuses a gated claim unless the caller allowed the
// gate. It writes nothing.
func validateInviteGate(gate string, o claimOptions) error {
	if gate == "" {
		return nil
	}
	for _, allowed := range o.allowedGates {
		if allowed == gate {
			return nil
		}
	}
	return ErrInviteGated
}
