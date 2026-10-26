package dto4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/stretchr/testify/require"
)

func TestRenamePublicSlugRequestValidate(t *testing.T) {
	require.NoError(t, (RenamePublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "st-marys-hall",
	}).Validate())
	require.Error(t, (RenamePublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: ""},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "st-marys-hall",
	}).Validate(), "spaceID is required")
	require.Error(t, (RenamePublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		NewSlug:      "st-marys-hall",
	}).Validate(), "namespace is required")
	require.Error(t, (RenamePublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
	}).Validate(), "newSlug is required")
}
