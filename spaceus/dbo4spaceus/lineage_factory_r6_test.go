package dbo4spaceus

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHistoryR6LineagePerCallEntropyFailureAndSuccess(t *testing.T) {
	failure := errors.New("r6 entropy unavailable")
	id, err := newSpaceLineageIDWithReader(func([]byte) (int, error) { return 0, failure })
	require.Empty(t, id)
	require.ErrorIs(t, err, failure)
	id, err = newSpaceLineageIDWithReader(func(dst []byte) (int, error) {
		for i := range dst {
			dst[i] = byte(i)
		}
		return len(dst), nil
	})
	require.NoError(t, err)
	require.Equal(t, "000102030405060708090a0b0c0d0e0f", id)
	require.NoError(t, ValidateSpaceLineageID(id))
	ordinary, err := NewSpaceLineageID()
	require.NoError(t, err)
	require.NoError(t, ValidateSpaceLineageID(ordinary))
}
