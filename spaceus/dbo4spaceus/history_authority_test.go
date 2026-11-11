package dbo4spaceus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestSpaceLineageID_MintAndValidate(t *testing.T) {
	first, err := NewSpaceLineageID()
	require.NoError(t, err)
	second, err := NewSpaceLineageID()
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.NoError(t, ValidateSpaceLineageID(first))
	require.True(t, IsValidSpaceLineageID(second))

	for _, bad := range []string{
		"",
		"short",
		"0123456789ABCDEF0123456789abcdef",
		"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
	} {
		require.Error(t, ValidateSpaceLineageID(bad), "expected %q to fail lineage validation", bad)
		require.False(t, IsValidSpaceLineageID(bad))
	}

	space := SpaceDbo{
		SpaceBrief: SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "Lineage Group",
			Status: dbmodels.StatusActive,
		},
		LineageID: "corrupt-lineage",
	}
	space.CreatedAt = time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	space.CreatedBy = "user_1"
	space.IncreaseVersion(space.CreatedAt, "user_1")
	require.Error(t, space.Validate())

	space.LineageID = first
	require.NoError(t, space.Validate())
}

func TestHistoryOrderKey_PreservesChronologicalOrderAcrossPreAndPostEpoch(t *testing.T) {
	times := []time.Time{
		time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 8, 9, 59, 59, 999000, time.UTC),
		time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC),
	}
	var prev string
	for i, ts := range times {
		k := HistoryOrderKey(ts, "res-a")
		if i > 0 {
			require.Greater(t, k, prev)
		}
		prev = k
	}
	require.Less(t,
		HistoryOrderKey(times[3], "res-1"),
		HistoryOrderKey(times[3], "res-2"),
	)
}

func TestHistoryAuthorityDbos_ValidateAndKeys(t *testing.T) {
	lineageID, err := NewSpaceLineageID()
	require.NoError(t, err)

	key := NewHistorySubcollectionItemKey("group_1", lineageID, HistoryResourcesCollection, "res_1")
	require.Equal(t, "spaces/group_1/ext/spaceus/historyLineages/"+lineageID+"/resources/res_1", key.String())

	require.Error(t, ValidateHistoryDocToken("resourceID", "bad/slash"))
	require.Error(t, ValidateHistoryDocToken("resourceID", " padded "))
	require.NoError(t, ValidateHistoryDocToken("resourceID", "checkin_2026_11_01"))

	// Length-prefixed slot digests never collide across boundary shifts.
	require.NotEqual(t,
		HistoryPairAdmissionSlotID("ab", "c", "adm1"),
		HistoryPairAdmissionSlotID("a", "bc", "adm1"),
	)

	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	acctContID, err := NewSpaceLineageID()
	require.NoError(t, err)
	res := &HistoryResourceDbo{
		SpaceID:                        "group_1",
		LineageID:                      lineageID,
		ResourceID:                     "r1",
		OrderKey:                       HistoryOrderKey(now, "r1"),
		Kind:                           contract4spaceus.HistoryResourceKindCheckIn,
		ContributorUID:                 "alice",
		ContributorAccountContinuityID: acctContID,
		SourceRef:                      "src/r1",
		SourceVersion:                  "v1",
		CreatedAt:                      now,
		UpdatedAt:                      now,
		Visibility:                     contract4spaceus.HistoryVisibilityShared,
		Status:                         contract4spaceus.HistoryResourceStatusActive,
		AuthorityVersion:               1,
	}
	require.NoError(t, res.Validate())

	missingCont := *res
	missingCont.ContributorAccountContinuityID = ""
	require.Error(t, missingCont.Validate())

	// Request expiry on-read without mutation.
	req := &HistoryRequestDbo{
		SpaceID:           "group_1",
		LineageID:         lineageID,
		RequestID:         "req_1",
		OrderKey:          HistoryOrderKey(now, "req_1"),
		ContributorUID:    "alice",
		ViewerUID:         "bob",
		ViewerAdmissionID: "adm_bob",
		Status:            contract4spaceus.HistoryRequestOpen,
		RequestedAt:       now,
		ExpiresAt:         now.Add(30 * 24 * time.Hour),
		UpdatedAt:         now,
		AuthorityVersion:  1,
	}
	require.Equal(t, contract4spaceus.HistoryRequestOpen, req.ToContract(now.Add(30*24*time.Hour-time.Nanosecond)).Status)
	require.Equal(t, contract4spaceus.HistoryRequestLapsed, req.ToContract(now.Add(30*24*time.Hour)).Status)
}
