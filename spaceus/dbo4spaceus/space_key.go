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

//const SpaceBriefsCollection = "briefs"

// NewSpaceKey create new doc ref
func NewSpaceKey(spaceID coretypes.SpaceID) *record.Key {
	const maxLen = 30
	if spaceID == "" {
		panic("spaceID is empty string")
	}
	if l := len(spaceID); l > maxLen {
		panic(fmt.Sprintf("space ContactID is %v characters long exceded what is %d more then maxLen %d", l, maxLen-l, maxLen))
	}
	if !core.IsAlphanumericOrUnderscore(string(spaceID)) {
		// Reserved entity-scoped space IDs carry a '~' separator by design:
		// coretypes.SpotSpaceID builds "spot~{spotID}" (SpaceTypeSpot venue
		// spaces). Accept the documented prefix with an alphanumeric suffix;
		// everything else stays rejected.
		suffix, ok := strings.CutPrefix(string(spaceID), coretypes.SpotSpaceIDPrefix)
		if !ok || suffix == "" || !core.IsAlphanumericOrUnderscore(suffix) {
			panic(fmt.Sprintf("space ContactID has non alphanumeric characters or letters in upper case: [%s]", spaceID))
		}
	}
	return record.NewKeyWithID(SpacesCollection, string(spaceID))
}
