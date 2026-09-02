package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// NewSpaceRequest creates new space request
func NewSpaceRequest(spaceID coretypes.SpaceID) SpaceRequest {
	if spaceID == "" {
		panic("spaceID is required")
	}
	return SpaceRequest{SpaceID: spaceID}
}

// SpaceRequest request
type SpaceRequest struct {
	SpaceID coretypes.SpaceID `json:"spaceID"`
}

// Validate validates request
func (v SpaceRequest) Validate() error {
	if strings.TrimSpace(string(v.SpaceID)) == "" {
		return validation.NewErrRecordIsMissingRequiredField("spaceID")
	}
	return validateSpaceIDField(v.SpaceID)
}

// validateSpaceIDField rejects exactly what coretypes.NewSpaceKey PANICS on,
// as a validation error.
//
// Every consumer of a request DTO's SpaceID eventually hands it to
// coretypes.NewSpaceKey, which panics rather than returning an error:
//
//	func NewSpaceKey(spaceID SpaceID) *record.Key {
//	    if err := ValidateSpaceID(spaceID); err != nil {
//	        panic(err.Error())
//	    }
//
// So an ordinary-looking body value such as "my-space" used to crash the route
// with a 500 instead of answering 400, and every extension decoding a body that
// embeds SpaceRequest inherited that. coretypes.ValidateSpaceID is the
// non-panicking form of the very same rule -- its own doc comment says
// "Request DTOs must call this before passing untrusted IDs to NewSpaceKey" --
// so this stays in lockstep with the key builder by construction rather than
// by re-implementing its charset here.
func validateSpaceIDField(spaceID coretypes.SpaceID) error {
	if err := coretypes.ValidateSpaceID(spaceID); err != nil {
		return validation.NewErrBadRequestFieldValue("spaceID", err.Error())
	}
	return nil
}
