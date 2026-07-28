package dbo4spaceus

import (
	"fmt"
	"strings"

	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/dal-go/record"
	core "github.com/sneat-co/sneat-go-core"
)

// SpacesCollection table name
const SpacesCollection = "spaces"
const SpacesFiled = "spaces"
const maxSpaceIDLength = 30

//const SpaceBriefsCollection = "briefs"

// ValidateSpaceID applies the canonical constraints used by Space keys without
// panicking. Request DTOs must call this before passing untrusted IDs to
// NewSpaceKey.
func ValidateSpaceID(spaceID coretypes.SpaceID) error {
	if spaceID == "" {
		return fmt.Errorf("spaceID is empty")
	}
	if length := len(spaceID); length > maxSpaceIDLength {
		return fmt.Errorf("spaceID is %d characters long, maximum is %d", length, maxSpaceIDLength)
	}
	if core.IsAlphanumericOrUnderscore(string(spaceID)) {
		return nil
	}
	// Reserved entity-scoped space IDs carry a '~' separator by design:
	// coretypes.SpotSpaceID builds "spot~{spotID}" (SpaceTypeSpot venue
	// spaces). Accept the documented prefix with an alphanumeric suffix;
	// everything else stays rejected.
	suffix, ok := strings.CutPrefix(string(spaceID), coretypes.SpotSpaceIDPrefix)
	if !ok || suffix == "" || !core.IsAlphanumericOrUnderscore(suffix) {
		return fmt.Errorf("spaceID contains unsupported characters or uppercase letters: %q", spaceID)
	}
	return nil
}

// NewSpaceKey create new doc ref
func NewSpaceKey(spaceID coretypes.SpaceID) *record.Key {
	if err := ValidateSpaceID(spaceID); err != nil {
		panic(err.Error())
	}
	return record.NewKeyWithID(SpacesCollection, string(spaceID))
}
