package dto4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/stretchr/testify/require"
)

func TestClaimPublicSlugRequestValidate(t *testing.T) {
	require.NoError(t, (ClaimPublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		Slug:         "st-marys-village-hall",
	}).Validate())
	require.Error(t, (ClaimPublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Slug:         "st-marys-village-hall",
	}).Validate(), "namespace is required")
	require.Error(t, (ClaimPublicSlugRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
	}).Validate(), "slug is required")
	require.Error(t, (ClaimPublicSlugRequest{
		Namespace: slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		Slug:      "st-marys-village-hall",
	}).Validate(), "spaceID is required")
}
