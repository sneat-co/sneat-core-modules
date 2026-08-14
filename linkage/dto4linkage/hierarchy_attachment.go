package dto4linkage

import (
	"fmt"
	"strings"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// HierarchyAttachmentCommand attaches Child to Parent using the standard
// Linkage parent/child roles. Both refs are deliberately same-space refs: an
// ItemID with an @space suffix is rejected instead of becoming a second source
// of hierarchy scope.
type HierarchyAttachmentCommand struct {
	SpaceID               coretypes.SpaceID   `json:"spaceID"`
	Parent                dbo4linkage.ItemRef `json:"parent"`
	Child                 dbo4linkage.ItemRef `json:"child"`
	ExpectedParentVersion int                 `json:"expectedParentVersion"`
	ExpectedChildVersion  int                 `json:"expectedChildVersion"`
	RequestID             string              `json:"requestID"`
}

func (v HierarchyAttachmentCommand) Validate() error {
	if err := dbo4spaceus.ValidateSpaceID(v.SpaceID); err != nil {
		return validation.NewErrBadRequestFieldValue("spaceID", err.Error())
	}
	for name, ref := range map[string]dbo4linkage.ItemRef{"parent": v.Parent, "child": v.Child} {
		if err := ref.Validate(); err != nil {
			return validation.NewErrBadRequestFieldValue(name, err.Error())
		}
		if strings.Contains(ref.ItemID, dbo4linkage.SpaceItemIDSeparator) {
			return validation.NewErrBadRequestFieldValue(name+".itemID", "hierarchy endpoints must be same-space item refs")
		}
	}
	if v.Parent == v.Child {
		return validation.NewErrBadRequestFieldValue("child", "must differ from parent")
	}
	if v.ExpectedParentVersion < 0 || v.ExpectedChildVersion < 0 {
		return validation.NewErrBadRequestFieldValue("expectedVersion", "must not be negative")
	}
	if strings.TrimSpace(v.RequestID) == "" {
		return validation.NewErrRequestIsMissingRequiredField("requestID")
	}
	if strings.TrimSpace(v.RequestID) != v.RequestID || len(v.RequestID) > 200 {
		return validation.NewErrBadRequestFieldValue("requestID", fmt.Sprintf("must be trimmed and at most %d bytes", 200))
	}
	return nil
}
