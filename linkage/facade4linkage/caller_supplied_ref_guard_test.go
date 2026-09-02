package facade4linkage

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const guardSpaceID = coretypes.SpaceID("school1")

func contactRef(itemID string) dbo4linkage.ItemRef {
	return dbo4linkage.ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: itemID}
}

// TestValidateCallerSuppliedItemRefRefusesForeignSpace is the B' guard: a client
// must not be able to assert a relationship into a Space it holds no authority
// in.
//
// Forging one is a single field: the ref's itemID carries an "@{spaceID}"
// suffix (sneat-specs Decision 0002), so "victimcontact@othersschool" names a
// contact in a different organisation entirely.
func TestValidateCallerSuppliedItemRefRefusesForeignSpace(t *testing.T) {
	for _, itemID := range []string{
		"victimcontact@otherschool",
		"c1@anotherspace",
	} {
		t.Run(itemID, func(t *testing.T) {
			err := ValidateCallerSuppliedItemRef(guardSpaceID, contactRef(itemID))
			require.Error(t, err, "a caller-supplied foreign-space ref must be refused")
			assert.ErrorIs(t, err, facade.ErrForbidden,
				"a policy refusal must map to 403, not 401 -- SPAs read 401 as an expired token")
			assert.Contains(t, err.Error(), itemID, "the refusal must name the offending key")
		})
	}
}

// TestValidateCallerSuppliedItemRefRefusesSpacelessRef pins the fail-closed
// choice for the "/ext/" namespace. It is authorized elsewhere by a per-record
// ACL, and neither product path this guard protects loads one -- so here it is
// refused rather than waved through.
func TestValidateCallerSuppliedItemRefRefusesSpacelessRef(t *testing.T) {
	err := ValidateCallerSuppliedItemRef(guardSpaceID, contactRef("someitem@"))
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrForbidden)
}

// TestValidateCallerSuppliedItemRefAllowsSameSpace is the compatibility
// contract: every legitimate call today is same-space, in one of two spellings.
func TestValidateCallerSuppliedItemRefAllowsSameSpace(t *testing.T) {
	require.NoError(t, ValidateCallerSuppliedItemRef(guardSpaceID, contactRef("contact1")),
		"a bare same-space itemID is the normal shape")
	require.NoError(t, ValidateCallerSuppliedItemRef(guardSpaceID, contactRef("contact1@school1")),
		"an explicit same-space suffix resolves to the request space and must pass")
}

// TestValidateCallerSuppliedRelatedRefsWalksTheWholeMap proves a forged entry
// cannot hide behind valid siblings -- contactus persists the whole `related`
// map, so one bad key must refuse the request.
func TestValidateCallerSuppliedRelatedRefsWalksTheWholeMap(t *testing.T) {
	related := dbo4linkage.RelatedModules{
		"contactus": {
			"contacts": {
				"good1":               &dbo4linkage.RelatedItem{},
				"forged@victimschool": &dbo4linkage.RelatedItem{},
			},
		},
	}
	err := ValidateCallerSuppliedRelatedRefs(guardSpaceID, related)
	require.Error(t, err, "a forged entry must refuse the whole request, not be silently dropped")
	assert.ErrorIs(t, err, facade.ErrForbidden)
	assert.Contains(t, err.Error(), "forged@victimschool")

	require.NoError(t, ValidateCallerSuppliedRelatedRefs(guardSpaceID, dbo4linkage.RelatedModules{
		"contactus": {"contacts": {"good1": &dbo4linkage.RelatedItem{}, "good2": &dbo4linkage.RelatedItem{}}},
	}), "an all-same-space map must pass")

	require.NoError(t, ValidateCallerSuppliedRelatedRefs(guardSpaceID, nil),
		"an absent related map is the overwhelmingly common shape and must pass")
}

// TestStorageLayerStaysPermissive is the architectural assertion, and the reason
// this guard lives in the facade rather than in dbo4linkage.
//
// The legitimate cross-Space link a Window depends on IS a foreign ref. It will
// be written by a server-side flow with confirmed authority in both Spaces,
// through its own path -- not through caller input. If a future change moves
// this check down into the storage helpers, that feature becomes unbuildable and
// this test is where that decision must be argued.
func TestStorageLayerStaysPermissive(t *testing.T) {
	var withRelated dbo4linkage.WithRelated
	_, err := withRelated.ProcessRelatedCommand(
		time.Now(),
		"server-side-flow",
		dbo4linkage.RelationshipItemRolesCommand{
			ItemRef: contactRef("legitimate@familyspace"),
			Add:     &dbo4linkage.RolesCommand{RolesOfItem: []string{"guardian"}},
		},
	)
	require.NoError(t, err,
		"dbo4linkage must keep accepting a foreign ref: the server-side link flow "+
			"writes exactly this, and gating storage would forbid the Window, not secure it")
	require.NoError(t, withRelated.Validate(),
		"and the stored shape must remain valid -- the boundary is provenance, not shape")
}
