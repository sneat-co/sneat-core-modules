package dto4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

func TestUpdateSpaceTitleRequestValidate(t *testing.T) {
	require.NoError(t, (UpdateSpaceTitleRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Title:        "United",
	}).Validate())
	require.Error(t, (UpdateSpaceTitleRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("")},
		Title:        "United",
	}).Validate())
	require.Error(t, (UpdateSpaceTitleRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
	}).Validate())
	require.Error(t, (UpdateSpaceTitleRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Title:        " United ",
	}).Validate())
}
