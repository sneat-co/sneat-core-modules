package sneat_core_modules

import (
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// resolvePersonalSpace is the seam over facade4auth.ResolvePersonalSpace.
var resolvePersonalSpace = facade4auth.ResolvePersonalSpace

// personalGiftSpace resolves the accepter's one verified Personal Space for an
// invite gift (founder ruling R-A, 2026-12-05: at launch money moves only
// through the Personal Space). The accepter is an existing user, so no
// bootstrap is passed: a missing user record fails closed.
func personalGiftSpace(ctx facade.ContextWithUser) (coretypes.SpaceID, error) {
	return resolvePersonalSpace(ctx, nil)
}

// registerInviteGiftSpaceResolver installs personalGiftSpace for invite
// claims. Invitus cannot import facade4auth itself (spaceus tests import
// invitus), so the composition root wires it.
func registerInviteGiftSpaceResolver() {
	facade4invitus.SetInviteGiftSpaceResolver(personalGiftSpace)
}
