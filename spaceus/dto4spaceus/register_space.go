package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// RegisterSpaceRequest registers a Space for one extension — a school on
// school-portal.app, a venue on gametable.space, a centre on noticeboard.cc, a
// club on sneat.club.
//
// Note what is NOT here: the Space type. It comes from the extension's
// registration profile, so a client cannot name a type the extension does not
// own — which is how gametable.space came to be posting `type: "gametable"` to
// create_space and getting a 400. See sneat-specs decision 0006.
type RegisterSpaceRequest struct {
	// ExtensionID names the extension being registered for. Its registration
	// profile supplies the Space type and slug namespace.
	ExtensionID coretypes.ExtID `json:"extensionID"`

	// Title is the name of the school / venue / centre / club.
	Title string `json:"title"`

	// RequestID makes one registration attempt idempotent. The client mints it
	// when the operator opens the form and resends the same value on every
	// retry, so a resubmit resolves to the same Space instead of registering a
	// second one. An empty RequestID means "not idempotent" and each call
	// registers a new Space.
	RequestID string `json:"requestID,omitempty"`

	// CountryID is the ISO country of the registering organisation. Optional;
	// when empty the Space keeps the country CreateSpace copied from the
	// registering user.
	CountryID string `json:"countryID,omitempty"`

	// Slug is the public URL slug to claim, in the namespace the extension's
	// profile declares. Optional — and ignored, rather than an error, when the
	// extension declares no namespace, because a product without public URLs
	// has nothing to claim.
	Slug string `json:"slug,omitempty"`
}

var _ interface{ Validate() error } = (*RegisterSpaceRequest)(nil)

// Validate validates request.
func (request *RegisterSpaceRequest) Validate() error {
	if strings.TrimSpace(string(request.ExtensionID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("extensionID")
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

// RegisterSpaceResponse is what a registered Space looks like to the client
// that just registered it.
type RegisterSpaceResponse struct {
	SpaceID coretypes.SpaceID `json:"spaceID"`
	// Modules is the Space's module markers after registration — it contains
	// the registered extension id, and any others if the Space was already
	// registered for another product.
	Modules []string `json:"modules"`
	// PublicSlug is the slug claimed for this Space, empty when none was.
	PublicSlug string `json:"publicSlug,omitempty"`
}

// ListManageableSpacesRequest asks which of the caller's Spaces already run a
// given extension.
//
// It carries only the extension id on purpose. The role filter and the
// definition of an ordinary Space are server-owned: a browser that could choose
// its own role filter could enumerate Spaces it may not manage.
type ListManageableSpacesRequest struct {
	ExtensionID coretypes.ExtID `json:"extensionID"`
}

// Validate validates request.
func (request *ListManageableSpacesRequest) Validate() error {
	if strings.TrimSpace(string(request.ExtensionID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("extensionID")
	}
	return nil
}

// ListManageableSpacesResponse lists the Spaces the caller may manage for an
// extension. Empty rather than null when there are none, so a client can
// render "you have no venues yet" without a null check.
type ListManageableSpacesResponse struct {
	Spaces []contract4spaceus.ManagedSpace `json:"spaces"`
}
