package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// CreateChildSpaceRequest creates a child Space under a Space the caller is a
// member of — e.g. a team ("Girls U14") under a club. The child's type and
// module markers come from the PARENT, not the request: a team is the same
// kind of thing as its club, just scoped to a squad.
type CreateChildSpaceRequest struct {
	// SpaceID is the parent Space the child is created under.
	SpaceID coretypes.SpaceID `json:"spaceID"`

	// Title is the child's name, e.g. "Girls U14".
	Title string `json:"title"`

	// RequestID makes one create attempt idempotent, minted when the form
	// opens — same contract as RegisterSpaceRequest.RequestID.
	RequestID string `json:"requestID,omitempty"`
}

var _ interface{ Validate() error } = (*CreateChildSpaceRequest)(nil)

// Validate validates request.
func (request *CreateChildSpaceRequest) Validate() error {
	if strings.TrimSpace(string(request.SpaceID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("spaceID")
	}
	// This DTO carries its own SpaceID instead of embedding SpaceRequest, so
	// it does not inherit that type's charset check -- but it reaches the same
	// panicking coretypes.NewSpaceKey. See validateSpaceIDField.
	if err := validateSpaceIDField(request.SpaceID); err != nil {
		return err
	}
	if strings.TrimSpace(request.Title) == "" {
		return validation.NewErrRequestIsMissingRequiredField("title")
	}
	if request.RequestID != strings.TrimSpace(request.RequestID) {
		return validation.NewErrBadRequestFieldValue("requestID", "must not have leading or trailing whitespace")
	}
	if len(request.RequestID) > 100 {
		return validation.NewErrBadRequestFieldValue("requestID", "must not exceed 100 characters")
	}
	return nil
}

// CreateChildSpaceResponse is the created (or idempotently replayed) child.
type CreateChildSpaceResponse struct {
	Space ChildSpaceBrief `json:"space"`
}
