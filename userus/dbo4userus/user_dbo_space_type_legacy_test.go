package dbo4userus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// A user record can carry a space brief written before the "private" ->
// "personal" rename (see coretypes.CanonicalSpaceType). GetFirstSpaceBriefBySpaceType,
// GetPersonalSpaceID and GetSpaceBriefsByType are read paths over that stored
// data, so they must find a legacy "private" brief when asked for
// coretypes.SpaceTypePersonal - otherwise a returning user looks like they
// have no personal space, and callers such as
// facade4spaceus.CreateSpaceTxWorker create a duplicate one instead of
// reusing the existing record.
func TestUserDbo_GetFirstSpaceBriefBySpaceType_LegacyPrivateType(t *testing.T) {
	legacyBrief := &UserSpaceBrief{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceType("private"),
			Status: dbmodels.StatusActive,
		},
		UserContactID: "c1",
		Roles:         []string{"member"},
	}
	user := &UserDbo{
		Spaces: map[string]*UserSpaceBrief{
			"legacy-personal-space": legacyBrief,
		},
	}

	spaceID, brief := user.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypePersonal)
	if spaceID != "legacy-personal-space" {
		t.Fatalf("expected to find the legacy 'private' brief when looking up SpaceTypePersonal, got spaceID=%q", spaceID)
	}
	if brief != legacyBrief {
		t.Fatal("expected the returned brief to be the legacy brief")
	}

	if got := user.GetPersonalSpaceID(); got != "legacy-personal-space" {
		t.Fatalf("GetPersonalSpaceID() = %q, want the legacy personal space id", got)
	}

	// Must not also be found under SpaceTypeFamily.
	if familyID, _ := user.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypeFamily); familyID != "" {
		t.Fatalf("legacy 'private' brief must not be found as a family space, got %q", familyID)
	}
}

func TestUserDbo_GetSpaceBriefsByType_LegacyPrivateType(t *testing.T) {
	legacyBrief := &UserSpaceBrief{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceType("private"),
			Status: dbmodels.StatusActive,
		},
		UserContactID: "c1",
		Roles:         []string{"member"},
	}
	user := &UserDbo{
		Spaces: map[string]*UserSpaceBrief{
			"legacy-personal-space": legacyBrief,
		},
	}

	spaces := user.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
	if len(spaces) != 1 {
		t.Fatalf("expected 1 space of type personal, got %d", len(spaces))
	}
	if _, ok := spaces["legacy-personal-space"]; !ok {
		t.Fatal("expected the legacy space to be returned under its stored id")
	}
}
