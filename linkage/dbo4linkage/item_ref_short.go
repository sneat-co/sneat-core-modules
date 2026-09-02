package dbo4linkage

import (
	"fmt"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/validate"
	"github.com/strongo/validation"
	"strings"
)

type ShortSpaceModuleItemRef struct {
	ID      string            `json:"id" firestore:"id"`
	SpaceID coretypes.SpaceID `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`
}

func (v *ShortSpaceModuleItemRef) Validate() error {
	// SpaceID can be empty for global collections like Happening
	if v.ID == "" {
		return validation.NewErrRecordIsMissingRequiredField("itemID")
	} else if err := validate.RecordID(v.ID); err != nil {
		return validation.NewErrBadRecordFieldValue("itemID", err.Error())
	}
	// ID is a BARE record id: this struct carries the space in its own SpaceID
	// field, so a "@{spaceID}" suffix here is never meaningful -- and it is not
	// harmless. validate.RecordID checks only emptiness and whitespace, so an id
	// like "victim@otherschool" used to pass and then panic downstream in the
	// record-key constructor: a remote 500 on every route accepting this DTO.
	//
	// The rule is deliberately narrow, and must stay here rather than move into
	// validate.RecordID: that validator is generic and is used in places where
	// "@" IS legitimate -- the related-map convention keys items as
	// "itemID@spaceID" precisely so a ref can name another space. Reject the
	// separator only where a bare id is expected.
	if strings.Contains(v.ID, SpaceItemIDSeparator) {
		return validation.NewErrBadRecordFieldValue("itemID",
			fmt.Sprintf("must be a bare record id without a %q space suffix"+
				" (put the space in the spaceID field): %q", SpaceItemIDSeparator, v.ID))
	}
	return nil
}
