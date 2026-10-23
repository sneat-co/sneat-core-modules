package dbo4spaceus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

func TestValidators(t *testing.T) {
	assert.Error(t, ValidateShippingPointID(" abc "))
	assert.Error(t, ValidateShippingPointID("abc "))
	assert.Error(t, ValidateShippingPointID(" abc"))
	assert.NoError(t, ValidateShippingPointID("abc"))
}

func TestMeetingDurationSettings(t *testing.T) {
	s := MeetingDurationSettings{Total: 60, PerMember: 15}
	assert.NoError(t, s.Validate())
}

func TestSpaceKeyAndModule(t *testing.T) {
	assert.NoError(t, ValidateSpaceID("s123"))
	assert.Error(t, ValidateSpaceID(""))

	k := NewSpaceKey("s123")
	assert.NotNil(t, k)
	assert.Equal(t, "spaces", k.Collection())

	type sampleModuleData struct{ Name string }
	val := &sampleModuleData{Name: "my-data"}
	entry := NewSpaceModuleEntry("s123", "mod1", val)
	assert.Equal(t, coretypes.ExtID("mod1"), entry.ID)
	assert.Equal(t, val, entry.Data)
}

func TestSpaceEntry(t *testing.T) {
	e1 := NewSpaceEntry("s123")
	assert.Equal(t, coretypes.SpaceID("s123"), e1.ID)
	assert.NotNil(t, e1.Data)

	dbo := &SpaceDbo{}
	e2 := NewSpaceEntryWithDbo("s123", dbo)
	assert.Equal(t, coretypes.SpaceID("s123"), e2.ID)
	assert.Same(t, dbo, e2.Data)

	assert.Panics(t, func() {
		NewSpaceEntryWithDbo("s123", nil)
	})
}

func TestCapabilityReservation(t *testing.T) {
	entry := NewCapabilityReservationEntry("s123", "cmd1")
	assert.Equal(t, "cmd1", entry.ID)
	assert.NotNil(t, entry.Key)

	now := time.Now().UTC().Truncate(time.Second)
	ttl := 60 * time.Second
	exp := now.Add(ttl)

	base := CapabilityReservationDbo{
		EvidenceID:     "ev1",
		GrantID:        "gr1",
		CommandDigest:  "cmd-dig",
		BindingDigest:  "bind-dig",
		Capability:     "cap1",
		Purpose:        "purpose1",
		Stage:          "stage1",
		ActorID:        "act1",
		RequiredRoles:  []string{"admin", "member"},
		IssuedAt:       now,
		ExpiresAt:      exp,
		TTLNanoseconds: int64(ttl),
		SpaceRevision:  1,
	}

	assert.NoError(t, base.Validate())

	// Required fields validation
	for _, f := range []string{"evidenceID", "grantID", "commandDigest", "bindingDigest", "capability", "purpose", "stage", "actorID"} {
		bad := base
		switch f {
		case "evidenceID":
			bad.EvidenceID = " "
		case "grantID":
			bad.GrantID = ""
		case "commandDigest":
			bad.CommandDigest = ""
		case "bindingDigest":
			bad.BindingDigest = ""
		case "capability":
			bad.Capability = ""
		case "purpose":
			bad.Purpose = ""
		case "stage":
			bad.Stage = ""
		case "actorID":
			bad.ActorID = ""
		}
		assert.ErrorContains(t, bad.Validate(), f+" is required")
	}

	// Lifecycle invalid
	{
		bad := base
		bad.IssuedAt = time.Time{}
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")

		bad = base
		bad.ExpiresAt = time.Time{}
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")

		bad = base
		bad.ExpiresAt = now.Add(-time.Second)
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")

		bad = base
		bad.TTLNanoseconds = 0
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")

		bad = base
		bad.TTLNanoseconds = int64(6 * time.Minute)
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")

		bad = base
		bad.SpaceRevision = 0
		assert.ErrorContains(t, bad.Validate(), "invalid lifecycle evidence")
	}

	// Expiry mismatch with TTL
	{
		bad := base
		bad.ExpiresAt = now.Add(ttl + time.Second)
		assert.ErrorContains(t, bad.Validate(), "expiry does not match its TTL")
	}

	// RequiredRoles errors
	{
		bad := base
		bad.RequiredRoles = []string{""}
		assert.ErrorContains(t, bad.Validate(), "invalid required roles")

		bad = base
		bad.RequiredRoles = []string{"zebra", "alpha"}
		assert.ErrorContains(t, bad.Validate(), "invalid required roles")

		bad = base
		bad.RequiredRoles = []string{"alpha", "alpha"}
		assert.ErrorContains(t, bad.Validate(), "duplicate required roles")
	}
}

func TestSpaceMetric_Validate(t *testing.T) {
	m := &SpaceMetric{}
	assert.Error(t, m.Validate()) // missing title

	m.Title = "Metric"
	assert.Error(t, m.Validate()) // missing mode

	m.Mode = "invalid"
	assert.Error(t, m.Validate()) // unknown mode

	m.Mode = "personal"
	assert.Error(t, m.Validate()) // missing type

	m.Type = "invalid"
	assert.Error(t, m.Validate()) // unknown type

	for _, mode := range []string{"personal", "space"} {
		for _, typ := range []string{"bool", "int", "options"} {
			m.Mode = mode
			m.Type = typ
			assert.NoError(t, m.Validate())
		}
	}
}

func TestSpaceMeetingInfo_Validate(t *testing.T) {
	mi := &SpaceMeetingInfo{}
	assert.Error(t, mi.Validate()) // missing id

	mi.ID = "meet1"
	assert.Error(t, mi.Validate()) // missing stage

	mi.Stage = "active"
	assert.NoError(t, mi.Validate())

	early := EarliestPossibleTime.Add(-time.Hour)
	validStart := EarliestPossibleTime.Add(time.Hour)
	validFinish := EarliestPossibleTime.Add(2 * time.Hour)

	// Finished before earliest
	mi.Finished = &early
	assert.Error(t, mi.Validate())

	// Finished set, Started nil
	mi.Finished = &validFinish
	mi.Started = nil
	assert.Error(t, mi.Validate())

	// Started before earliest
	mi.Started = &early
	assert.Error(t, mi.Validate())

	// Valid started & finished
	mi.Started = &validStart
	assert.NoError(t, mi.Validate())

	// Only started set
	mi.Finished = nil
	assert.NoError(t, mi.Validate())
}

func TestSpaceBrief_MoreValidation(t *testing.T) {
	// Unknown space type without title
	b1 := SpaceBrief{Type: "nonexistent", Status: dbmodels.StatusActive}
	err := b1.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown value")

	// Unknown space type with title
	b2 := SpaceBrief{Type: "nonexistent", Title: "MySpace", Status: dbmodels.StatusActive}
	err = b2.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown value for space:MySpace")

	// Missing status
	b3 := SpaceBrief{Type: coretypes.SpaceTypePersonal, Status: ""}
	err = b3.Validate()
	require.Error(t, err)

	// Unknown status
	b4 := SpaceBrief{Type: coretypes.SpaceTypePersonal, Status: "bad_status"}
	err = b4.Validate()
	require.Error(t, err)

	// Invalid country ID
	b5 := SpaceBrief{
		Type:              coretypes.SpaceTypePersonal,
		Status:            dbmodels.StatusActive,
		OptionalCountryID: with.OptionalCountryID{CountryID: "TOO_LONG_COUNTRY_CODE"},
	}
	err = b5.Validate()
	require.Error(t, err)
}

func TestIsKnownSpaceStatus(t *testing.T) {
	assert.True(t, IsKnownSpaceStatus(dbmodels.StatusActive))
	assert.True(t, IsKnownSpaceStatus(dbmodels.StatusArchived))
	assert.True(t, IsKnownSpaceStatus(dbmodels.StatusDeleted))
	assert.True(t, IsKnownSpaceStatus(dbmodels.StatusDraft))
	assert.False(t, IsKnownSpaceStatus("unknown"))
}

func TestSpaceDbo(t *testing.T) {
	dbo := &SpaceDbo{}
	now := time.Now()

	// IncreaseVersion
	v := dbo.IncreaseVersion(now, "u1")
	assert.Equal(t, 1, v)
	assert.Equal(t, 1, dbo.Version)
	assert.Equal(t, now, dbo.UpdatedAt)
	assert.Equal(t, "u1", dbo.UpdatedBy)

	// HasUser
	dbo.UserIDs = []string{"u1", "u2"}
	assert.True(t, dbo.HasUser("u1"))
	assert.True(t, dbo.HasUser("u2"))
	assert.False(t, dbo.HasUser("u3"))

	// Validate SpaceDbo
	// SpaceBrief error
	assert.Error(t, dbo.Validate())

	// Set valid SpaceBrief
	dbo.SpaceBrief = SpaceBrief{
		Type:   coretypes.SpaceTypePersonal,
		Status: dbmodels.StatusActive,
	}
	// CreatedFields error
	assert.Error(t, dbo.Validate())

	dbo.CreatedFields = with.CreatedFields{
		CreatedAt: now,
		CreatedBy: "u1",
	}

	// WithUpdatedAndVersion error (Version < 0 is invalid)
	dbo.WithUpdatedAndVersion = dbmodels.WithUpdatedAndVersion{
		WithVersion: dbmodels.WithVersion{Version: -1},
	}
	assert.Error(t, dbo.Validate())

	// Valid WithUpdatedAndVersion
	dbo.WithUpdatedAndVersion = dbmodels.WithUpdatedAndVersion{
		WithVersion: dbmodels.WithVersion{Version: 1},
	}
	dbo.UpdatedAt = now
	dbo.UpdatedBy = "u1"

	// UserIDs with empty string
	dbo.UserIDs = []string{"u1", "  "}
	assert.Error(t, dbo.Validate())

	// Valid UserIDs
	dbo.UserIDs = []string{"u1", "u2"}

	// Invalid timezone
	dbo.Timezone = &dbmodels.Timezone{
		Iana: "Invalid",
	}
	assert.Error(t, dbo.Validate())

	// Valid timezone (or nil)
	dbo.Timezone = nil
	assert.NoError(t, dbo.Validate())

	// Valid timezone struct
	dbo.Timezone = &dbmodels.Timezone{
		Iana: "UTC",
	}
	assert.NoError(t, dbo.Validate())
}
