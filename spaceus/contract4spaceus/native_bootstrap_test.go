// Copyright 2026 Sneat.app

package contract4spaceus

import (
	"testing"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBootstrapReservedSpaceRequest_Validate(t *testing.T) {
	valid := func() BootstrapReservedSpaceRequest {
		return BootstrapReservedSpaceRequest{
			SpaceID:         coretypes.SpaceID("validcompany"),
			Gate:            "cm.system",
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          "committed",
			Title:           "Valid Company",
			OwnerUserID:     "owner1",
			ReservedUserID:  "system1",
			SystemContactID: "syscontact1",
			SystemRoles:     []string{"cm-system"},
		}
	}

	t.Run("valid request passes", func(t *testing.T) {
		req := valid()
		require.NoError(t, req.Validate())
	})

	t.Run("nil request", func(t *testing.T) {
		var req *BootstrapReservedSpaceRequest
		assert.Error(t, req.Validate())
	})

	t.Run("empty space ID", func(t *testing.T) {
		req := valid()
		req.SpaceID = ""
		assert.Error(t, req.Validate())
	})

	t.Run("invalid space ID format rejected", func(t *testing.T) {
		req := valid()
		req.SpaceID = "INVALID/SPACE/ID"
		err := req.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "invalid space ID")
	})

	t.Run("empty gate", func(t *testing.T) {
		req := valid()
		req.Gate = ""
		assert.Error(t, req.Validate())
	})

	t.Run("non-company space type rejected", func(t *testing.T) {
		for _, nonCompanyType := range []coretypes.SpaceType{
			coretypes.SpaceTypePersonal,
			coretypes.SpaceTypeFamily,
			coretypes.SpaceTypeGroup,
			coretypes.SpaceTypeClub,
		} {
			req := valid()
			req.SpaceType = nonCompanyType
			assert.Error(t, req.Validate(), "non-company type %s must be rejected", nonCompanyType)
		}
	})

	t.Run("empty marker rejected", func(t *testing.T) {
		req := valid()
		req.Marker = ""
		assert.Error(t, req.Validate())
	})

	t.Run("empty owner ID rejected", func(t *testing.T) {
		req := valid()
		req.OwnerUserID = ""
		assert.Error(t, req.Validate())
	})

	t.Run("empty reserved user ID rejected", func(t *testing.T) {
		req := valid()
		req.ReservedUserID = ""
		assert.Error(t, req.Validate())
	})

	t.Run("identical owner and reserved user ID rejected", func(t *testing.T) {
		req := valid()
		req.ReservedUserID = req.OwnerUserID
		assert.Error(t, req.Validate())
	})

	t.Run("empty system contact ID rejected", func(t *testing.T) {
		req := valid()
		req.SystemContactID = ""
		assert.Error(t, req.Validate())
	})

	t.Run("empty system roles rejected", func(t *testing.T) {
		req := valid()
		req.SystemRoles = nil
		assert.Error(t, req.Validate())
	})
}
