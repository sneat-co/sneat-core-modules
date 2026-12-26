package dbo4userus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestGetFirstSpaceBriefBySpaceType_SkipsArchivedSpaces(t *testing.T) {
	brief := func(status dbmodels.Status) *UserSpaceBrief {
		return &UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: status}}
	}
	user := &UserDbo{Spaces: map[string]*UserSpaceBrief{
		"a": brief(dbmodels.StatusArchived),
		"b": brief(dbmodels.StatusArchived),
	}}
	id, got := user.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypeFamily)
	require.Empty(t, id)
	require.Nil(t, got)

	user.Spaces["d"] = brief(dbmodels.StatusActive)
	user.Spaces["c"] = brief(dbmodels.StatusActive)
	id, got = user.GetFirstSpaceBriefBySpaceType(coretypes.SpaceTypeFamily)
	require.Equal(t, coretypes.SpaceID("c"), id)
	require.Same(t, user.Spaces["c"], got)
}
