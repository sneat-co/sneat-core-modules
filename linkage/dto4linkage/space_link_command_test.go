package dto4linkage

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestSpaceLinkCommandValidateRejectsMalformedSpaceIDs(t *testing.T) {
	valid := SpaceLinkCommand{
		SourceSpaceID: "family_1",
		TargetSpaceID: "circle_1",
		Action:        SpaceLinkActionAdd,
		Roles: SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleID("origin"),
			Target: dbo4linkage.RelationshipRoleID("circle"),
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid command: %v", err)
	}

	invalidIDs := []coretypes.SpaceID{
		"family space",
		" family",
		"family@space",
		"0123456789012345678901234567891",
		coretypes.SpaceID(coretypes.SpotSpaceIDPrefix),
	}
	for _, invalidID := range invalidIDs {
		t.Run("source_"+string(invalidID), func(t *testing.T) {
			command := valid
			command.SourceSpaceID = invalidID
			if err := command.Validate(); err == nil || !strings.Contains(err.Error(), "sourceSpaceID") {
				t.Fatalf("Validate() error = %v, want sourceSpaceID validation error", err)
			}
		})
		t.Run("target_"+string(invalidID), func(t *testing.T) {
			command := valid
			command.TargetSpaceID = invalidID
			if err := command.Validate(); err == nil || !strings.Contains(err.Error(), "targetSpaceID") {
				t.Fatalf("Validate() error = %v, want targetSpaceID validation error", err)
			}
		})
	}
}
