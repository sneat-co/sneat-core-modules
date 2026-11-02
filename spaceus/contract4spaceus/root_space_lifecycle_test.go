package contract4spaceus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestRootSpaceLifecycleSnapshotValidate(t *testing.T) {
	valid := RootSpaceLifecycleSnapshot{
		SpaceID:        "space1",
		SpaceType:      coretypes.SpaceTypeGroup,
		Status:         dbmodels.StatusActive,
		LifecycleEpoch: strings.Repeat("a", 32),
		Version:        1,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}
	require.NoError(t, valid.Validate())

	for _, mutate := range []func(*RootSpaceLifecycleSnapshot){
		func(v *RootSpaceLifecycleSnapshot) { v.SpaceID = "" },
		func(v *RootSpaceLifecycleSnapshot) { v.SpaceType = "unknown" },
		func(v *RootSpaceLifecycleSnapshot) { v.Status = "unknown" },
		func(v *RootSpaceLifecycleSnapshot) { v.LifecycleEpoch = "" },
		func(v *RootSpaceLifecycleSnapshot) { v.LifecycleEpoch = strings.Repeat("A", 32) },
		func(v *RootSpaceLifecycleSnapshot) { v.LifecycleEpoch = "not-hex" },
		func(v *RootSpaceLifecycleSnapshot) { v.Version = 0 },
	} {
		bad := valid
		mutate(&bad)
		require.Error(t, bad.Validate())
	}
}

func TestRootSpaceStatusTransitionRequestValidate(t *testing.T) {
	for _, status := range []dbmodels.Status{dbmodels.StatusActive, dbmodels.StatusArchived} {
		require.NoError(t, (RootSpaceStatusTransitionRequest{SpaceID: "space1", TargetStatus: status}).Validate())
	}
	for _, status := range []dbmodels.Status{"", dbmodels.StatusDraft, dbmodels.StatusDeleted, "suspended"} {
		require.Error(t, (RootSpaceStatusTransitionRequest{SpaceID: "space1", TargetStatus: status}).Validate())
	}
	require.Error(t, (RootSpaceStatusTransitionRequest{TargetStatus: dbmodels.StatusActive}).Validate())
}

func TestRootSpaceLegacyLifecycleEnrollmentRequestValidate(t *testing.T) {
	require.NoError(t, (RootSpaceLegacyLifecycleEnrollmentRequest{SpaceID: "space1"}).Validate())
	require.Error(t, (RootSpaceLegacyLifecycleEnrollmentRequest{}).Validate())
}
