package facade4invitus

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

type protectedRole struct {
	space coretypes.SpaceID
	role  string
}

var protectedSpaceRoles sync.Map
var serverRoleName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// RegisterServerAssignedSpaceRole reserves a product role in exactly one Space.
// Hosts register it before serving requests, including when its consumer is disabled.
// Registration is idempotent and can only tighten the public grant policy.
func RegisterServerAssignedSpaceRole(spaceID coretypes.SpaceID, role string) error {
	if coretypes.ValidateSpaceID(spaceID) != nil || !serverRoleName.MatchString(role) || slices.Contains(const4contactus.SpaceMemberWellKnownRoles, role) {
		return fmt.Errorf("invalid server-assigned Space role")
	}
	protectedSpaceRoles.Store(protectedRole{spaceID, role}, struct{}{})
	return nil
}

func IsServerAssignedSpaceRole(spaceID coretypes.SpaceID, role string) bool {
	_, protected := protectedSpaceRoles.Load(protectedRole{spaceID, role})
	return protected
}

// CheckClientAssignedSpaceRoles guards contact edits and invite inheritance. Even
// a Space owner assigns reserved roles through the trusted product operation.
func CheckClientAssignedSpaceRoles(spaceID coretypes.SpaceID, roles ...string) error {
	for _, role := range roles {
		if IsServerAssignedSpaceRole(spaceID, role) {
			return fmt.Errorf("%w: Space role requires trusted assignment", facade.ErrForbidden)
		}
	}
	return nil
}

// CheckPreservedServerRoles permits an ordinary update to copy its role
// projection only when the write preserves each reserved role.
func CheckPreservedServerRoles(spaceID coretypes.SpaceID, before, after []string) error {
	counts := func(roles []string) map[string]int {
		reserved := map[string]int{}
		for _, role := range roles {
			if IsServerAssignedSpaceRole(spaceID, role) {
				reserved[role]++
			}
		}
		return reserved
	}
	if !maps.Equal(counts(before), counts(after)) {
		return fmt.Errorf("%w: reserved Space role projection changed", facade.ErrForbidden)
	}
	return nil
}
