package facade4linkage

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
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

	require.NoError(t, validateProposedRelationshipGraph(recordValidationSpaceID, emptyRelationshipGraph(), valid))

	// A legacy item that stays invalid after the change touched it is tolerated:
	// the change did not make it worse, and the command cannot add blank keys.
	touchedLegacy := clone(legacy)
	touchedLegacy.Related[ext]["items"]["legacy"].RolesOfItem["reader"] = &dbo4linkage.RelationshipRole{}
	require.NoError(t, validateProposedRelationshipGraph(recordValidationSpaceID, legacy, touchedLegacy))

	// A new defect added onto an item that was already invalid is refused: only
	// the unchanged legacy roles are tolerated.
	worseLegacy := clone(legacy)
	worseLegacy.Related[ext]["items"]["legacy"].RolesOfItem["reader"] = &dbo4linkage.RelationshipRole{CreatedField: with.CreatedField{Created: with.Created{At: "2026-01-01T00:00:00Z"}}}
	require.True(t, validation.IsBadRequestError(validateProposedRelationshipGraph(recordValidationSpaceID, legacy, worseLegacy)))

	// A valid STORED item that the change breaks on an already-invalid record
	// is refused (prior != nil).
	seeded := clone(legacy)
	seeded.Related[ext]["items"]["target"] = &dbo4linkage.RelatedItem{RolesToItem: dbo4linkage.RelationshipRoles{"reader": {}}}
	require.Error(t, seeded.Validate())
	brokenSeeded := clone(seeded)
	brokenSeeded.Related[ext]["items"]["target"].RolesToItem[" "] = &dbo4linkage.RelationshipRole{}
	require.True(t, validation.IsBadRequestError(validateProposedRelationshipGraph(recordValidationSpaceID, seeded, brokenSeeded)))

	// A valid item that the change breaks on an already-invalid record is refused.
	brokenOnLegacy := clone(legacy)
	brokenOnLegacy.Related[ext]["items"]["target"] = &dbo4linkage.RelatedItem{RolesToItem: dbo4linkage.RelationshipRoles{" ": {}}}
	err = validateProposedRelationshipGraph(recordValidationSpaceID, legacy, brokenOnLegacy)
	require.True(t, validation.IsBadRequestError(err))
	require.False(t, strings.Contains(err.Error(), "target"))

	// Sub-paths of a legacy item: an unchanged child is skipped, a new valid
	// child is accepted, and a stored child that the change breaks is refused.
	withChildren := clone(legacy)
	legacyItem := withChildren.Related[ext]["items"]["legacy"]
	legacyItem.SubPaths = map[string]*dbo4linkage.RelatedItem{"/items/@id=a": {RolesOfItem: dbo4linkage.RelationshipRoles{"reader": {}}}}
	dbo4linkage.UpdateRelatedIDs(recordValidationSpaceID, &withChildren.WithRelated, &withChildren.WithRelatedIDs)
	require.Error(t, withChildren.Validate())
	newChild := clone(withChildren)
	newChild.Related[ext]["items"]["legacy"].SubPaths["/items/@id=b"] = &dbo4linkage.RelatedItem{RolesOfItem: dbo4linkage.RelationshipRoles{"writer": {}}}
	dbo4linkage.UpdateRelatedIDs(recordValidationSpaceID, &newChild.WithRelated, &newChild.WithRelatedIDs)
	require.NoError(t, validateProposedRelationshipGraph(recordValidationSpaceID, withChildren, newChild))
	brokenChild := clone(withChildren)
	brokenChild.Related[ext]["items"]["legacy"].SubPaths["/items/@id=a"].RolesOfItem[" "] = &dbo4linkage.RelationshipRole{}
	require.True(t, validation.IsBadRequestError(validateProposedRelationshipGraph(recordValidationSpaceID, withChildren, brokenChild)))
}
