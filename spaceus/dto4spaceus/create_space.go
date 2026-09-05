package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

var _ facade.Request = (*CreateSpaceRequest)(nil)

// CreateSpaceRequest request
type CreateSpaceRequest struct {
	Type      coretypes.SpaceType     `json:"type"`
	GroupKind const4spaceus.GroupKind `json:"groupKind,omitempty"`
	Title     string                  `json:"title,omitempty"`
	RequestID string                  `json:"requestID,omitempty"`
}

// Validate validates request
func (request *CreateSpaceRequest) Validate() error {
	if strings.TrimSpace(string(request.Type)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("type")
	}
	if request.Type == coretypes.SpaceTypeSystem {
		return validation.NewErrBadRequestFieldValue("type", "system spaces are provisioned by the platform only")
	}
	if !coretypes.IsValidSpaceType(request.Type) {
		return validation.NewErrBadRequestFieldValue("type", "unsupported space type")
	}
	if request.GroupKind != "" {
		if request.Type != coretypes.SpaceTypeGroup {
			return validation.NewErrBadRequestFieldValue("groupKind", "is only valid for group spaces")
		}
		if !const4spaceus.IsKnownGroupKind(request.GroupKind) {
			return validation.NewErrBadRequestFieldValue("groupKind", "unsupported group kind")
		}
	}
	if request.Type != coretypes.SpaceTypeFamily &&
		request.Type != coretypes.SpaceTypePersonal &&
		strings.TrimSpace(request.Title) == "" {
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

// CreateSpaceResponse response
type CreateSpaceResponse = SpaceResponse
