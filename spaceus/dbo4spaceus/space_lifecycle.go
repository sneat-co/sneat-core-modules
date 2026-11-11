package dbo4spaceus

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// SpaceLifecycleEpochBytes is the size of the opaque native root Space
// lifecycle epoch. It is deliberately fixed at 128 bits.
const SpaceLifecycleEpochBytes = 16

// SpaceLifecycleEpochLength is the canonical hexadecimal length of a root
// Space lifecycle epoch (128 bits encoded as lowercase hex).
const SpaceLifecycleEpochLength = SpaceLifecycleEpochBytes * 2

// readSpaceLifecycleEpochRandom is a narrow seam over crypto/rand for tests
// that must prove entropy failure propagation. Production always uses rand.Read.
var readSpaceLifecycleEpochRandom = rand.Read

// NewSpaceLifecycleEpoch mints a fresh server-owned opaque 128-bit root Space
// lifecycle epoch encoded as canonical lowercase hexadecimal.
//
// A Space lifecycle epoch fences inherited access across archive/restore ABA.
// It must be minted by trusted native Core code, never accepted from a browser
// request or copied from a caller-supplied record.
func NewSpaceLifecycleEpoch() (string, error) {
	var token [SpaceLifecycleEpochBytes]byte
	if _, err := readSpaceLifecycleEpochRandom(token[:]); err != nil {
		return "", fmt.Errorf("failed to mint space lifecycle epoch: %w", err)
	}
	return hex.EncodeToString(token[:]), nil
}

// ValidateSpaceLifecycleEpoch validates a required canonical 128-bit Space
// lifecycle epoch. An empty value is invalid here; legacy records that predate
// the field are explicitly allowed by SpaceDbo.Validate and must go through
// trusted native enrollment before their epoch is used as evidence.
func ValidateSpaceLifecycleEpoch(epoch string) error {
	if epoch == "" {
		return fmt.Errorf("space lifecycle epoch is required")
	}
	if len(epoch) != SpaceLifecycleEpochLength {
		return fmt.Errorf("space lifecycle epoch must be %d lowercase hexadecimal characters", SpaceLifecycleEpochLength)
	}
	if epoch != strings.ToLower(epoch) {
		return fmt.Errorf("space lifecycle epoch must be lowercase hexadecimal")
	}
	raw, err := hex.DecodeString(epoch)
	if err != nil || len(raw) != SpaceLifecycleEpochBytes {
		return fmt.Errorf("space lifecycle epoch must be %d lowercase hexadecimal characters", SpaceLifecycleEpochLength)
	}
	return nil
}

// IsValidSpaceLifecycleEpoch reports whether epoch is a canonical 128-bit
// epoch. It is false for the empty legacy value.
func IsValidSpaceLifecycleEpoch(epoch string) bool {
	return ValidateSpaceLifecycleEpoch(epoch) == nil
}

// IsRootSpaceLifecycleStatus reports whether status is one of the native
// statuses that the root Space lifecycle command can transition between.
func IsRootSpaceLifecycleStatus(status dbmodels.Status) bool {
	switch status {
	case dbmodels.StatusActive, dbmodels.StatusArchived:
		return true
	default:
		return false
	}
}

// SpaceLineageIDBytes is the size of the immutable original Space lineage
// identifier (128 bits).
const SpaceLineageIDBytes = 16

// SpaceLineageIDLength is the canonical lowercase hexadecimal length of an
// original Space lineage identifier.
const SpaceLineageIDLength = SpaceLineageIDBytes * 2

var readSpaceLineageRandom = rand.Read

// NewSpaceLineageID mints a fresh server-owned opaque 128-bit Space lineage
// identifier encoded as canonical lowercase hexadecimal.
//
// Unlike LifecycleEpoch, LineageID never rotates on active<->archived status
// transitions; it identifies a specific Space incarnation and is never
// inherited when a Space is recreated at a reused SpaceID.
func NewSpaceLineageID() (string, error) {
	return newSpaceLineageIDWithReader(readSpaceLineageRandom)
}

func newSpaceLineageIDWithReader(read func([]byte) (int, error)) (string, error) {
	var token [SpaceLineageIDBytes]byte
	if _, err := read(token[:]); err != nil {
		return "", fmt.Errorf("failed to mint space lineage ID: %w", err)
	}
	return hex.EncodeToString(token[:]), nil
}

// ValidateSpaceLineageID validates a required canonical 128-bit Space lineage
// identifier. Empty values are invalid here; legacy records awaiting trusted
// enrollment are permitted by SpaceDbo.Validate only while empty.
func ValidateSpaceLineageID(lineageID string) error {
	if lineageID == "" {
		return fmt.Errorf("space lineage ID is required")
	}
	if len(lineageID) != SpaceLineageIDLength {
		return fmt.Errorf("space lineage ID must be %d lowercase hexadecimal characters", SpaceLineageIDLength)
	}
	if lineageID != strings.ToLower(lineageID) {
		return fmt.Errorf("space lineage ID must be lowercase hexadecimal")
	}
	raw, err := hex.DecodeString(lineageID)
	if err != nil || len(raw) != SpaceLineageIDBytes {
		return fmt.Errorf("space lineage ID must be %d lowercase hexadecimal characters", SpaceLineageIDLength)
	}
	return nil
}

// IsValidSpaceLineageID reports whether lineageID is a canonical 128-bit
// Space lineage identifier.
func IsValidSpaceLineageID(lineageID string) bool {
	return ValidateSpaceLineageID(lineageID) == nil
}
