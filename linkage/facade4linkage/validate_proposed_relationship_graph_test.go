package facade4linkage

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

func TestValidateProposedRelationshipGraph(t *testing.T) {
	const ext = "validate709c"
	legacy := legacyBlankKeyGraph(ext)
	valid := emptyRelationshipGraph()
	_, err := valid.AddRelationshipAndID(time.Now(), "actor", recordValidationSpaceID, linkContact(dbo4linkage.ItemRef{ExtID: ext, Collection: "items", ItemID: "target"}, "reader"))
	require.NoError(t, err)
	clone := func(graph dbo4linkage.WithRelatedAndIDs) dbo4linkage.WithRelatedAndIDs {
		copyOfGraph, cloneErr := cloneRelationshipValue(graph)
		require.NoError(t, cloneErr)
		return copyOfGraph
	}

	require.NoError(t, validateProposedRelationshipGraph(emptyRelationshipGraph(), valid))

	// A legacy item that stays invalid after the change touched it is tolerated:
	// the change did not make it worse, and the command cannot add blank keys.
	touchedLegacy := clone(legacy)
	touchedLegacy.Related[ext]["items"]["legacy"].RolesOfItem["reader"] = &dbo4linkage.RelationshipRole{}
	require.NoError(t, validateProposedRelationshipGraph(legacy, touchedLegacy))

	// A valid item that the change breaks on an already-invalid record is refused.
	brokenOnLegacy := clone(legacy)
	brokenOnLegacy.Related[ext]["items"]["target"] = &dbo4linkage.RelatedItem{RolesToItem: dbo4linkage.RelationshipRoles{" ": {}}}
	err = validateProposedRelationshipGraph(legacy, brokenOnLegacy)
	require.True(t, validation.IsBadRequestError(err))
	require.False(t, strings.Contains(err.Error(), "target"))
}
