package dbo4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func TestSpace_Validate(t *testing.T) {
	t.Run("must_fail", func(t *testing.T) {
		v := SpaceDbo{}
		if err := v.Validate(); err == nil {
			t.Fatal("Expected to get validation error for empty space record")
		}
	})

	// Regression test for a production 500: a space record stored before the
	// "private" -> "personal" rename (see coretypes.CanonicalSpaceType) must
	// still validate on load, with no title, exactly like a modern "personal"
	// space does. Before this fix the type-validity check canonicalized but
	// the title-required check compared the raw legacy value, so a titleless
	// legacy record failed with "space with type private is required to have
	// a title".
	t.Run("legacy_private_type_without_title_is_valid", func(t *testing.T) {
		v := SpaceBrief{
			Type:   "private",
			Title:  "",
			Status: dbmodels.StatusActive,
		}
		if err := v.Validate(); err != nil {
			t.Fatalf("expected legacy 'private' space brief without a title to validate, got: %v", err)
		}
	})

	t.Run("current_personal_type_without_title_is_valid", func(t *testing.T) {
		v := SpaceBrief{
			Type:   coretypes.SpaceTypePersonal,
			Title:  "",
			Status: dbmodels.StatusActive,
		}
		if err := v.Validate(); err != nil {
			t.Fatalf("expected 'personal' space brief without a title to validate, got: %v", err)
		}
	})

	t.Run("company_type_without_title_is_invalid", func(t *testing.T) {
		v := SpaceBrief{
			Type:   coretypes.SpaceTypeCompany,
			Title:  "",
			Status: dbmodels.StatusActive,
		}
		if err := v.Validate(); err == nil {
			t.Fatal("expected a titleless 'company' space brief to fail validation")
		}
	})

	for _, kind := range []const4spaceus.GroupKind{
		const4spaceus.GroupKindGeneral,
		const4spaceus.GroupKindFriends,
		const4spaceus.GroupKindEvent,
		const4spaceus.GroupKindHousemates,
	} {
		t.Run("valid_group_kind_"+string(kind), func(t *testing.T) {
			v := SpaceBrief{Type: coretypes.SpaceTypeGroup, GroupKind: kind, Title: "A group", Status: dbmodels.StatusActive}
			if err := v.Validate(); err != nil {
				t.Fatalf("expected group kind %q to validate, got: %v", kind, err)
			}
		})
	}

	t.Run("legacy_group_without_kind_is_valid", func(t *testing.T) {
		v := SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "A group", Status: dbmodels.StatusActive}
		if err := v.Validate(); err != nil {
			t.Fatalf("expected legacy group without a kind to validate, got: %v", err)
		}
	})

	t.Run("unknown_group_kind_is_invalid", func(t *testing.T) {
		v := SpaceBrief{Type: coretypes.SpaceTypeGroup, GroupKind: "house", Title: "A group", Status: dbmodels.StatusActive}
		if err := v.Validate(); err == nil {
			t.Fatal("expected unknown group kind to fail validation")
		}
	})

	t.Run("group_kind_on_non_group_is_invalid", func(t *testing.T) {
		v := SpaceBrief{Type: coretypes.SpaceTypeFamily, GroupKind: const4spaceus.GroupKindHousemates, Status: dbmodels.StatusActive}
		if err := v.Validate(); err == nil {
			t.Fatal("expected group kind on family space to fail validation")
		}
	})
}
