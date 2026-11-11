package contract4spaceus

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHistoryR5NilReflectionBoundary(t *testing.T) {
	// This primitive utility's explicit invalid-value contract is independent
	// of proof minting. No sealed capability or canonical state is constructed.
	require.True(t, isNilReflectValue(reflect.Value{}))
	var pointer *int
	require.True(t, isNilReflectValue(reflect.ValueOf(pointer)))
	require.False(t, isNilReflectValue(reflect.ValueOf(new(int))))
	require.False(t, isNilReflectValue(reflect.ValueOf(0)))
}
