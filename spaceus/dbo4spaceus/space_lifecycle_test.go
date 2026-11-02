package dbo4spaceus

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestNewSpaceLifecycleEpochIsCanonical128Bit(t *testing.T) {
	first, err := NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	second, err := NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	require.Len(t, first, SpaceLifecycleEpochLength)
	require.Len(t, second, SpaceLifecycleEpochLength)
	require.NotEqual(t, first, second)
	require.NoError(t, ValidateSpaceLifecycleEpoch(first))
	require.NoError(t, ValidateSpaceLifecycleEpoch(second))
	require.True(t, IsValidSpaceLifecycleEpoch(first))
}

func TestNewSpaceLifecycleEpochPropagatesEntropyFailure(t *testing.T) {
	previous := readSpaceLifecycleEpochRandom
	t.Cleanup(func() { readSpaceLifecycleEpochRandom = previous })
	entropyErr := errors.New("simulated entropy failure")
	readSpaceLifecycleEpochRandom = func([]byte) (int, error) { return 0, entropyErr }

	epoch, err := NewSpaceLifecycleEpoch()
	require.Empty(t, epoch)
	require.ErrorIs(t, err, entropyErr)
}

func TestValidateSpaceLifecycleEpochRejectsMissingAndCorruptValues(t *testing.T) {
	for _, epoch := range []string{
		"",
		"not-hex",
		strings.Repeat("A", 32),
		strings.Repeat("a", 31),
		strings.Repeat("a", 33),
		strings.Repeat("g", 32),
	} {
		require.Error(t, ValidateSpaceLifecycleEpoch(epoch), "epoch %q", epoch)
		require.False(t, IsValidSpaceLifecycleEpoch(epoch), "epoch %q", epoch)
	}
}

func TestSpaceDboAllowsLegacyEmptyEpochButRejectsCorruptEpoch(t *testing.T) {
	data := &SpaceDbo{}
	data.Type = "group"
	data.Title = "Legacy root"
	data.Status = dbmodels.StatusActive
	data.UserIDs = []string{"user"}
	data.Version = 1
	data.CreatedAt = time.Now()
	data.CreatedBy = "user"
	data.UpdatedAt = time.Now()
	data.UpdatedBy = "user"
	require.NoError(t, data.Validate(), "an empty epoch is the legacy pre-enrollment state")

	epoch, err := NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	data.LifecycleEpoch = epoch
	require.NoError(t, data.Validate())

	data.LifecycleEpoch = "corrupt"
	require.Error(t, data.Validate())
}

func TestRootSpaceLifecycleStatuses(t *testing.T) {
	require.True(t, IsRootSpaceLifecycleStatus(dbmodels.StatusActive))
	require.True(t, IsRootSpaceLifecycleStatus(dbmodels.StatusArchived))
	require.False(t, IsRootSpaceLifecycleStatus(dbmodels.StatusDraft))
	require.False(t, IsRootSpaceLifecycleStatus(dbmodels.StatusDeleted))
	require.False(t, IsRootSpaceLifecycleStatus("unknown"))
}
