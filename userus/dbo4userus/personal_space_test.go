package dbo4userus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestUserDbo_GetPersonalSpaceID(t *testing.T) {
	u := &UserDbo{
		Spaces: map[string]*UserSpaceBrief{
			"famID":  {SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily}},
			"persID": {SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypePersonal}},
		},
	}
	if got := u.GetPersonalSpaceID(); got != "persID" {
		t.Errorf("GetPersonalSpaceID() = %q, want %q", got, "persID")
	}
	// The family getter still resolves distinctly (personal != family).
	if got := u.GetFamilySpaceID(); got != "famID" {
		t.Errorf("GetFamilySpaceID() = %q, want %q", got, "famID")
	}

	// No personal space → empty.
	noPersonal := &UserDbo{Spaces: map[string]*UserSpaceBrief{
		"grpID": {SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup}},
	}}
	if got := noPersonal.GetPersonalSpaceID(); got != "" {
		t.Errorf("no personal space should return empty, got %q", got)
	}
}
