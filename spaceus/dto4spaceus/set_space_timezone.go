package dto4spaceus

import (
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// SetSpaceTimezoneRequest sets the IANA time zone of a Space.
type SetSpaceTimezoneRequest struct {
	SpaceRequest
	Timezone string `json:"timezone"`
	// OnlyIfUnset refuses to replace a time zone that somebody has already set.
	OnlyIfUnset bool `json:"onlyIfUnset,omitempty"`
}

// Validate validates the request, including that the time zone exists.
func (v SetSpaceTimezoneRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	_, err := v.Location()
	return err
}

// Location returns the requested time zone.
func (v SetSpaceTimezoneRequest) Location() (*time.Location, error) {
	if v.Timezone == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("timezone")
	}
	// The record accepts fewer names than the time zone database.
	if err := (&dbmodels.Timezone{Iana: v.Timezone}).Validate(); err != nil {
		return nil, validation.NewErrBadRequestFieldValue("timezone", err.Error())
	}
	loc, err := time.LoadLocation(v.Timezone)
	if err != nil {
		return nil, validation.NewErrBadRequestFieldValue("timezone", err.Error())
	}
	return loc, nil
}
