package dbo4linkage

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

// TestShortSpaceModuleItemRefRejectsSpaceSuffixInID closes B'-GAP-2 at its
// source.
//
// ShortSpaceModuleItemRef carries SEPARATE ID and SpaceID fields, so its ID is
// unambiguously a BARE record id -- the space belongs in the sibling field.
// Nothing enforced that: validate.RecordID checks only emptiness and
// whitespace, so "victim@otherschool" passed as an ID.
//
// Downstream that value is used to build a record key, which panics on the
// separator -- a remote 500 on every route that accepts this DTO, from an
// unauthenticated-shaped payload. It is the same class as the nil-To claim
// panic: a malformed id reaching a key constructor.
//
// The rule is deliberately narrow: reject the separator only where a BARE id is
// expected. It is NOT applied to validate.RecordID, which is generic and used in
// places where "@" is legitimate -- the related-map convention keys items as
// "itemID@spaceID" precisely so a ref can name another space.
func TestShortSpaceModuleItemRefRejectsSpaceSuffixInID(t *testing.T) {
	for _, id := range []string{
		"victim@otherschool",
		"c1@",
		"@otherschool",
	} {
		t.Run(id, func(t *testing.T) {
			ref := ShortSpaceModuleItemRef{ID: id}
			err := ref.Validate()
			if err == nil {
				t.Fatalf("BUG (B'-GAP-2): a bare record id containing %q was accepted;"+
					" downstream this panics in the record-key constructor", SpaceItemIDSeparator)
			}
			if !strings.Contains(err.Error(), "itemID") {
				t.Fatalf("the refusal should name the field, got: %v", err)
			}
		})
	}
}

// TestShortSpaceModuleItemRefAcceptsBareIDs is the compatibility contract: the
// space goes in SpaceID, and every legitimate shape must keep validating.
func TestShortSpaceModuleItemRefAcceptsBareIDs(t *testing.T) {
	for _, ref := range []ShortSpaceModuleItemRef{
		{ID: "contact1"},
		{ID: "contact1", SpaceID: coretypes.SpaceID("space1")},
		{ID: "some-id_with.punctuation"},
	} {
		if err := ref.Validate(); err != nil {
			t.Fatalf("a legitimate bare ref %+v must validate: %v", ref, err)
		}
	}
}
