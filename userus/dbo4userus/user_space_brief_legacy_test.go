package dbo4userus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// A brief written before the "private" -> "personal" rename must still
// validate: this exact shape (a 2025 founder-era record) bricked
// registration in production with "unknown space type".
func TestUserSpaceBrief_ValidatesLegacyPrivateType(t *testing.T) {
	brief := UserSpaceBrief{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceType("private"),
			Status: dbmodels.StatusActive,
		},
		UserContactID: "c1",
		Roles:         []string{"member"},
	}
	if err := brief.Validate(); err != nil {
		t.Errorf("legacy private brief must validate on load, got: %v", err)
	}

	brief.Type = "nonsense"
	if err := brief.Validate(); err == nil {
		t.Error("a genuinely unknown type must still be rejected")
	}
}
