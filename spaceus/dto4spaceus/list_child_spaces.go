package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// ListChildSpacesRequest asks for the child Spaces of a Space the caller
// belongs to — e.g. a club's teams ("Girls U14"), stored as Spaces whose
// ParentSpaceID is the club.
type ListChildSpacesRequest struct {
	SpaceID coretypes.SpaceID `json:"spaceID"`
}

var _ interface{ Validate() error } = (*ListChildSpacesRequest)(nil)

// Validate validates request.
func (request *ListChildSpacesRequest) Validate() error {
	if strings.TrimSpace(string(request.SpaceID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("spaceID")
	}
	// This DTO carries its own SpaceID instead of embedding SpaceRequest, so
	// it does not inherit that type's charset check -- but it reaches the same
	// panicking coretypes.NewSpaceKey. See validateSpaceIDField.
	return validateSpaceIDField(request.SpaceID)
}

// ChildSpaceBrief is what a child Space looks like in a parent's listing.
type ChildSpaceBrief struct {
	ID    coretypes.SpaceID   `json:"id"`
	Title string              `json:"title"`
	Type  coretypes.SpaceType `json:"type"`
}

// ListChildSpacesResponse lists the child Spaces of the requested Space.
type ListChildSpacesResponse struct {
	Spaces []ChildSpaceBrief `json:"spaces"`
}
