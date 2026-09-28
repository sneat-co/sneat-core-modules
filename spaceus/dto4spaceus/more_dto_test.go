package dto4spaceus

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

func TestCreateChildSpaceRequest_Validate(t *testing.T) {
	valid := CreateChildSpaceRequest{
		SpaceID:   coretypes.SpaceID("space1"),
		Title:     "Girls U14",
		RequestID: "req-1",
	}
	require.NoError(t, valid.Validate())

	// Empty SpaceID
	{
		r := valid
		r.SpaceID = ""
		require.Error(t, r.Validate())
	}

	// Invalid SpaceID
	{
		r := valid
		r.SpaceID = "bad space id"
		require.Error(t, r.Validate())
	}

	// Empty Title
	{
		r := valid
		r.Title = "   "
		require.Error(t, r.Validate())
	}

	// RequestID has spaces
	{
		r := valid
		r.RequestID = " req-1 "
		require.Error(t, r.Validate())
	}

	// RequestID too long
	{
		r := valid
		r.RequestID = strings.Repeat("x", 101)
		require.Error(t, r.Validate())
	}
}

func TestGetSpaceRequest_Validate(t *testing.T) {
	valid := GetSpaceRequest{ID: "space1"}
	require.NoError(t, valid.Validate())

	// Empty ID
	{
		r := GetSpaceRequest{ID: "  "}
		require.Error(t, r.Validate())
	}

	// Leading/trailing spaces
	{
		r := GetSpaceRequest{ID: " space1 "}
		require.Error(t, r.Validate())
	}
}

func TestListChildSpacesRequest_Validate(t *testing.T) {
	valid := ListChildSpacesRequest{SpaceID: coretypes.SpaceID("space1")}
	require.NoError(t, valid.Validate())

	// Empty SpaceID
	{
		r := ListChildSpacesRequest{SpaceID: ""}
		require.Error(t, r.Validate())
	}

	// Invalid SpaceID
	{
		r := ListChildSpacesRequest{SpaceID: "invalid space"}
		require.Error(t, r.Validate())
	}
}

func TestRegisterSpaceRequest_Validate(t *testing.T) {
	valid := RegisterSpaceRequest{
		ExtensionID: coretypes.ExtID("ext1"),
		Title:       "My Venue",
		RequestID:   "req-1",
	}
	require.NoError(t, valid.Validate())

	// Empty ExtensionID
	{
		r := valid
		r.ExtensionID = ""
		require.Error(t, r.Validate())
	}

	// Empty Title
	{
		r := valid
		r.Title = "  "
		require.Error(t, r.Validate())
	}

	// RequestID with whitespace
	{
		r := valid
		r.RequestID = " req-1 "
		require.Error(t, r.Validate())
	}

	// RequestID too long
	{
		r := valid
		r.RequestID = strings.Repeat("a", 101)
		require.Error(t, r.Validate())
	}
}

func TestListManageableSpacesRequest_Validate(t *testing.T) {
	valid := ListManageableSpacesRequest{ExtensionID: coretypes.ExtID("ext1")}
	require.NoError(t, valid.Validate())

	// Empty ExtensionID
	{
		r := ListManageableSpacesRequest{ExtensionID: ""}
		require.Error(t, r.Validate())
	}
}

func TestSpaceItemRequest_Validate(t *testing.T) {
	valid := SpaceItemRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		ID:           "item1",
	}
	require.NoError(t, valid.Validate())

	// Empty ID
	{
		r := valid
		r.ID = ""
		require.Error(t, r.Validate())
	}

	// Invalid SpaceRequest
	{
		r := valid
		r.SpaceID = ""
		require.Error(t, r.Validate())
	}
}

func TestSpaceMetricsRequest_Validate(t *testing.T) {
	valid := SpaceMetricsRequest{
		SpaceRequest: SpaceRequest{SpaceID: coretypes.SpaceID("space1")},
		Metrics:      []string{"visitors", "pageviews"},
	}
	require.NoError(t, valid.Validate())

	// Invalid SpaceRequest
	{
		r := valid
		r.SpaceID = ""
		require.Error(t, r.Validate())
	}

	// Empty Metrics
	{
		r := valid
		r.Metrics = nil
		require.Error(t, r.Validate())
	}

	// Empty metric item
	{
		r := valid
		r.Metrics = []string{"visitors", "   "}
		require.Error(t, r.Validate())
	}
}
