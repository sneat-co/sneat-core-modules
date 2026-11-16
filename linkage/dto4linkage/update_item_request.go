package dto4linkage

import (
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
)

type UpdateItemRequest struct {
	dto4spaceus.SpaceRequest
	dbo4linkage.ItemRef `json:"itemRef"`
	UpdateRelatedFieldRequest
}

func (v *UpdateItemRequest) Validate() error {
	// A missing or malformed spaceID must be a 400 here, not a panic in
	// NewSpaceKey (500) further down.
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if err := v.ItemRef.Validate(); err != nil {
		return err
	}
	if err := v.UpdateRelatedFieldRequest.Validate(); err != nil {
		return err
	}
	return nil
}
