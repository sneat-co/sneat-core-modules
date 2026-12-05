package facade4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPersonalSpaceCannotBeDeleted guards plan ledger L8: at launch money
// lives only in Personal Spaces (founder ruling R-A, 2026-12-05), so no
// payment can be in flight in a deleted space as long as DeleteSpace refuses
// every Personal Space, including one stored under the legacy "private" type.
// Its sole owner is the caller and it holds no data, so the type is the only
// thing that refuses it.
func TestPersonalSpaceCannotBeDeleted(t *testing.T) {
	for _, storedType := range []coretypes.SpaceType{coretypes.SpaceTypePersonal, "private"} {
		t.Run(string(storedType), func(t *testing.T) {
			f := newDeleteSpaceFixture(t, func(f *deleteFixture) {
				f.space.Data.Type = storedType
			})
			err := DeleteSpace(f.ctx(delOwnerID), dto4spaceus.SpaceRequest{SpaceID: delSpaceID})
			require.ErrorIs(t, err, ErrDeleteSpaceNotGroup)
			require.ErrorIs(t, err, facade.ErrBadRequest)
			f.requireUntouched(t)
			assert.Empty(t, f.contactus.deletedModules)
			assert.Empty(t, f.module.deletedModules)
		})
	}

	t.Run("the owner's own Personal Space", func(t *testing.T) {
		f := newDeleteSpaceFixture(t)
		err := DeleteSpace(f.ctx(delOwnerID), dto4spaceus.SpaceRequest{SpaceID: delPersonalID})
		require.ErrorIs(t, err, ErrDeleteSpaceNotGroup)
		assert.True(t, f.exists(t, dbo4spaceus.NewSpaceKey(delPersonalID)), "personal space stays")
		owner := f.reloadOwner(t)
		assert.Contains(t, owner.Data.SpaceIDs, string(delPersonalID))
		assert.NotNil(t, owner.Data.Spaces[string(delPersonalID)])
	})
}
