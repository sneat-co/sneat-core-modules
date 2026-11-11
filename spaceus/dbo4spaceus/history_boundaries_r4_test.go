package dbo4spaceus

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR4PersistedLineageRejectsCorruptAuthority(t *testing.T) {
	good := HistoryLineageDbo{SpaceID: "group_1", ParentSpaceID: "company_1", SpaceType: "team", LineageID: "0123456789abcdef0123456789abcdef", Version: 1, OriginOwnerUID: "alice", OriginOwnerAccountContinuityID: "0123456789abcdef0123456789abcdef", EnrollmentMode: "created", CreatedAt: time.Now().UTC()}
	require.NoError(t, good.Validate())
	var absent *HistoryLineageDbo
	require.ErrorContains(t, absent.Validate(), "version")
	for _, tc := range []struct {
		name   string
		change func(*HistoryLineageDbo)
	}{
		{"version", func(v *HistoryLineageDbo) { v.Version = 0 }},
		{"space", func(v *HistoryLineageDbo) { v.SpaceID = "" }},
		{"parent", func(v *HistoryLineageDbo) { v.ParentSpaceID = "bad/parent" }},
		{"type", func(v *HistoryLineageDbo) { v.SpaceType = "unknown" }},
		{"lineage", func(v *HistoryLineageDbo) { v.LineageID = "bad" }},
		{"owner", func(v *HistoryLineageDbo) { v.OriginOwnerUID = " " }},
		{"incarnation", func(v *HistoryLineageDbo) { v.OriginOwnerAccountContinuityID = "bad" }},
		{"enrollment", func(v *HistoryLineageDbo) { v.EnrollmentMode = "guessed" }},
		{"time", func(v *HistoryLineageDbo) { v.CreatedAt = time.Time{} }},
	} {
		t.Run(tc.name, func(t *testing.T) { v := good; tc.change(&v); require.Error(t, v.Validate()) })
	}
	good.ParentSpaceID, good.SpaceType, good.OriginOwnerAccountContinuityID, good.EnrollmentMode = "", "", "", "legacy_enrolled"
	require.NoError(t, good.Validate(), "a root legacy anchor preserves optional historical fields")
}

func TestHistoryR4PersistedResourceRejectsCorruptAuthority(t *testing.T) {
	now := time.Now().UTC()
	good := HistoryResourceDbo{SpaceID: "group_1", LineageID: "0123456789abcdef0123456789abcdef", ResourceID: "r1", OrderKey: HistoryOrderKey(now, "r1"), Kind: c.HistoryResourceKindCheckIn, ContributorUID: "alice", ContributorAccountContinuityID: "0123456789abcdef0123456789abcdef", CreatedAt: now, UpdatedAt: now, AuthorityVersion: 1, Visibility: c.HistoryVisibilityPrivate, Status: c.HistoryResourceStatusActive}
	require.NoError(t, good.Validate())
	var absent *HistoryResourceDbo
	require.ErrorContains(t, absent.Validate(), "nil history resource")
	for _, tc := range []struct {
		name   string
		change func(*HistoryResourceDbo)
	}{
		{"space", func(v *HistoryResourceDbo) { v.SpaceID = "" }},
		{"lineage", func(v *HistoryResourceDbo) { v.LineageID = "bad" }},
		{"resource", func(v *HistoryResourceDbo) { v.ResourceID = "bad/resource" }},
		{"order", func(v *HistoryResourceDbo) { v.OrderKey = "" }},
		{"kind", func(v *HistoryResourceDbo) { v.Kind = " " }},
		{"visibility", func(v *HistoryResourceDbo) { v.Visibility = "unknown" }},
		{"active_owner", func(v *HistoryResourceDbo) { v.ContributorUID = "" }},
		{"active_tombstone", func(v *HistoryResourceDbo) { v.Tombstone = &c.HistoryTombstone{} }},
		{"missing_tombstone", func(v *HistoryResourceDbo) { v.Status = c.HistoryResourceStatusTombstoned }},
		{"tombstone_incarnation", func(v *HistoryResourceDbo) {
			v.Status = c.HistoryResourceStatusTombstoned
			v.Tombstone = &c.HistoryTombstone{Kind: c.HistoryTombstoneDeleted, DeletedAt: now}
			v.ContributorAccountContinuityID = "bad"
		}},
		{"missing_quarantine_reason", func(v *HistoryResourceDbo) { v.Status = c.HistoryResourceStatusQuarantined }},
		{"quarantined_incarnation", func(v *HistoryResourceDbo) {
			v.Status = c.HistoryResourceStatusQuarantined
			v.QuarantineReason = "ambiguous owner"
			v.ContributorAccountContinuityID = "bad"
		}},
		{"status", func(v *HistoryResourceDbo) { v.Status = "unknown" }},
		{"created", func(v *HistoryResourceDbo) { v.CreatedAt = time.Time{} }},
		{"updated", func(v *HistoryResourceDbo) { v.UpdatedAt = time.Time{} }},
		{"authority", func(v *HistoryResourceDbo) { v.AuthorityVersion = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) { v := good; tc.change(&v); require.Error(t, v.Validate()) })
	}
	good.Status, good.Tombstone, good.ContributorUID, good.ContributorAccountContinuityID = c.HistoryResourceStatusTombstoned, &c.HistoryTombstone{Kind: c.HistoryTombstoneDeleted, DeletedAt: now}, "", ""
	require.NoError(t, good.Validate(), "content-free tombstones need no live contributor")
	good.Status, good.Tombstone, good.QuarantineReason = c.HistoryResourceStatusQuarantined, nil, "ambiguous original owner"
	require.NoError(t, good.Validate(), "quarantine retains ambiguous provenance without inventing an owner")
}
