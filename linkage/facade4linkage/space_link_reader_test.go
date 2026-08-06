package facade4linkage

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestSpaceLinkReader_RequiresExactReciprocalDirectedPair(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	command := testSpaceLinkCommand()
	command.Proof = dto4linkage.SpaceLinkProof{}
	linker := NewSpaceLinkFacade(&fakeSpaceLinkAuthorizer{directSpaceAuthority: map[coretypes.SpaceID]bool{
		command.SourceSpaceID: true,
		command.TargetSpaceID: true,
	}})
	require.NoError(t, linker.Apply(newTestSpaceLinkContext(db, "representative"), command))

	reader := NewSpaceLinkReader()
	ctx := facade.WithSneatDB(context.Background(), db)
	exact := contract4linkage.DirectedSpaceLink{
		SourceSpaceID: command.SourceSpaceID,
		TargetSpaceID: command.TargetSpaceID,
		Roles:         command.Roles,
	}
	found, err := reader.HasDirectedSpaceLink(ctx, exact)
	require.NoError(t, err)
	require.True(t, found)

	wrongRole := exact
	wrongRole.Roles.Source = "other-source-role"
	found, err = reader.HasDirectedSpaceLink(ctx, wrongRole)
	require.NoError(t, err)
	require.False(t, found)

	reversed := exact
	reversed.SourceSpaceID, reversed.TargetSpaceID = exact.TargetSpaceID, exact.SourceSpaceID
	found, err = reader.HasDirectedSpaceLink(ctx, reversed)
	require.NoError(t, err)
	require.False(t, found)
}
