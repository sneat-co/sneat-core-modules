package dto4spaceus

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

func TestSetSpaceTimezoneRequest_Validate(t *testing.T) {
	for name, wantErr := range map[string]bool{
		"Europe/Dublin":  false,
		"UTC":            false,
		"":               true,
		"Local":          true,
		"EST5EDT":        true,
		"Europe/Nowhere": true,
		"../etc/passwd":  true,
	} {
		t.Run(name, func(t *testing.T) {
			request := SetSpaceTimezoneRequest{SpaceRequest: SpaceRequest{SpaceID: "s1"}, Timezone: name}
			err := request.Validate()
			if !wantErr {
				require.NoError(t, err)
				loc, err := request.Location()
				require.NoError(t, err)
				require.Equal(t, name, loc.String())
				return
			}
			require.Error(t, err)
			require.True(t, validation.IsBadRequestError(err), err)
		})
	}
	require.Error(t, SetSpaceTimezoneRequest{Timezone: "UTC"}.Validate())
}
