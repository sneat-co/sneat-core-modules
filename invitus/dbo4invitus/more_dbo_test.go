// Copyright 2026 Sneat.app

package dbo4invitus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInviteBase_Validate(t *testing.T) {
	// 1. Missing type
	base := InviteBase{}
	assert.Error(t, base.Validate())

	// 2. Private invite
	basePrivate := InviteBase{
		Type:    InviteTypePrivate,
		Channel: "link",
		From:    InviteFrom{InviteContact: InviteContact{UserID: "u1"}},
	}
	assert.Error(t, basePrivate.Validate()) // missing To

	basePrivate.To = &InviteTo{InviteContact: InviteContact{Channel: "link"}}
	require.NoError(t, basePrivate.Validate())

	// 3. Personal invite
	basePersonal := InviteBase{
		Type:    InviteTypePersonal,
		Channel: "link",
		From:    InviteFrom{InviteContact: InviteContact{UserID: "u1"}},
	}
	assert.Error(t, basePersonal.Validate()) // missing To

	basePersonal.To = &InviteTo{InviteContact: InviteContact{Channel: ""}} // invalid To
	assert.Error(t, basePersonal.Validate())

	basePersonal.To = &InviteTo{InviteContact: InviteContact{Channel: "link"}}
	require.NoError(t, basePersonal.Validate())

	// 4. Mass invite
	baseMass := InviteBase{
		Type:    InviteTypeMass,
		Channel: "link",
		From:    InviteFrom{InviteContact: InviteContact{UserID: "u1"}},
		To:      &InviteTo{InviteContact: InviteContact{Channel: "link"}},
	}
	assert.Error(t, baseMass.Validate()) // mass invite cannot have To

	baseMass.To = nil
	require.NoError(t, baseMass.Validate())

	// 5. Unknown invite type
	baseUnknown := InviteBase{
		Type:    "unsupported",
		Channel: "link",
		From:    InviteFrom{InviteContact: InviteContact{UserID: "u1"}},
	}
	assert.Error(t, baseUnknown.Validate())

	// 6. Invalid From
	baseBadFrom := InviteBase{
		Type:    InviteTypeMass,
		Channel: "link",
		From:    InviteFrom{}, // missing UserID
	}
	assert.Error(t, baseBadFrom.Validate())

	// 7. Invalid Channel
	baseBadChannel := InviteBase{
		Type:    InviteTypeMass,
		Channel: "nonexistent-channel",
		From:    InviteFrom{InviteContact: InviteContact{UserID: "u1"}},
	}
	assert.Error(t, baseBadChannel.Validate())
}

func TestInviteBrief_ValidateAndNew(t *testing.T) {
	// 1. Missing ID
	brief := InviteBrief{}
	assert.Error(t, brief.Validate())

	// 2. Missing From
	brief.ID = "b1"
	assert.Error(t, brief.Validate())

	// 3. Invalid From
	brief.From = &InviteFrom{}
	assert.Error(t, brief.Validate())

	// 4. Invalid To
	brief.From = &InviteFrom{InviteContact: InviteContact{UserID: "u1"}}
	brief.To = &InviteTo{InviteContact: InviteContact{Channel: ""}}
	assert.Error(t, brief.Validate())

	// 5. Valid brief
	brief.To = &InviteTo{InviteContact: InviteContact{Channel: "link"}}
	require.NoError(t, brief.Validate())

	// 6. NewInviteBriefFromDbo with and without To
	dboWithTo := validPersonalInvite()
	b1 := NewInviteBriefFromDbo("inv-1", dboWithTo)
	assert.Equal(t, "inv-1", b1.ID)
	assert.NotNil(t, b1.To)

	dboWithoutTo := dboWithTo
	dboWithoutTo.To = nil
	b2 := NewInviteBriefFromDbo("inv-2", dboWithoutTo)
	assert.Equal(t, "inv-2", b2.ID)
	assert.Nil(t, b2.To)
}

func TestValidateChannel(t *testing.T) {
	// Required = true
	assert.Error(t, ValidateChannel("", true))
	// Required = false
	assert.NoError(t, ValidateChannel("", false))

	// Known channels
	channels := []InviteChannel{"email", "sms", "link", "telegram"}
	for _, ch := range channels {
		assert.NoError(t, ValidateChannel(ch, true))
	}

	// Unknown channel
	assert.Error(t, ValidateChannel("pager", true))
}

func TestInviteContact_Validate(t *testing.T) {
	c := &InviteContact{Channel: "unknown"}
	assert.Error(t, c.Validate())

	c = &InviteContact{Channel: "email", Address: "bad-email"}
	assert.Error(t, c.Validate())

	c = &InviteContact{Channel: "email", Address: "good@test.com"}
	assert.NoError(t, c.Validate())
}

func TestInviteFrom_Validate(t *testing.T) {
	from := InviteFrom{}
	assert.Error(t, from.Validate())

	from.UserID = "u1"
	from.Channel = "unknown-channel"
	assert.Error(t, from.Validate())

	from.Channel = "link"
	assert.NoError(t, from.Validate())
}

func TestInviteTo_Validate(t *testing.T) {
	to := &InviteTo{}
	// Channel is empty
	assert.Error(t, to.Validate())

	to.Channel = "bad-channel"
	assert.Error(t, to.Validate())

	// Channel email
	to.Channel = "email"
	to.Address = ""
	assert.Error(t, to.Validate())

	to.Address = "invalid"
	assert.Error(t, to.Validate())

	to.Address = "valid@test.com"
	assert.NoError(t, to.Validate())

	// Channel sms
	to.Channel = "sms"
	to.Phone = ""
	assert.Error(t, to.Validate())

	to.Phone = "+15551234567"
	assert.NoError(t, to.Validate())

	// Title too long
	to.Title = strings.Repeat("A", 101)
	assert.Error(t, to.Validate())

	to.Title = "Valid Title"
	assert.NoError(t, to.Validate())
}

func TestInviteDbo_IsClaimed(t *testing.T) {
	dbo := InviteDbo{}
	assert.False(t, dbo.IsClaimed())

	dbo.Claimed = time.Now()
	assert.True(t, dbo.IsClaimed())

	dbo.Claimed = time.Time{}
	dbo.Status = InviteStatusAccepted
	assert.True(t, dbo.IsClaimed())

	dbo.Status = InviteStatusDeclined
	assert.True(t, dbo.IsClaimed())

	dbo.Status = InviteStatusPending
	assert.False(t, dbo.IsClaimed())
}

func TestInviteDbo_ValidateType(t *testing.T) {
	dbo := InviteDbo{}
	assert.Error(t, dbo.validateType(InviteTypePersonal))

	dbo.Type = InviteTypeMass
	assert.Error(t, dbo.validateType(InviteTypePersonal))

	dbo.Type = InviteTypePersonal
	assert.NoError(t, dbo.validateType(InviteTypePersonal))
}

func TestInviteDbo_Validate_ErrorBranches(t *testing.T) {
	// Status empty
	d := validPersonalInvite()
	d.Status = ""
	assert.Error(t, d.Validate())

	// Status unknown
	d = validPersonalInvite()
	d.Status = "unknown"
	assert.Error(t, d.Validate())

	// TargetType empty but TargetIDs present
	d = validPersonalInvite()
	d.TargetType = ""
	d.TargetIDs = []string{"t1"}
	assert.Error(t, d.Validate())

	// TargetType present but TargetIDs empty
	d = validPersonalInvite()
	d.TargetType = "tracker"
	d.TargetIDs = nil
	assert.Error(t, d.Validate())

	// TargetType unknown
	d = validPersonalInvite()
	d.TargetType = "unknown"
	d.TargetIDs = []string{"t1"}
	assert.Error(t, d.Validate())

	// TargetIDs element empty
	d = validPersonalInvite()
	d.TargetType = "tracker"
	d.TargetIDs = []string{""}
	assert.Error(t, d.Validate())

	// TargetIDs element with leading/trailing spaces
	d = validPersonalInvite()
	d.TargetType = "tracker"
	d.TargetIDs = []string{" t1 "}
	assert.Error(t, d.Validate())

	// Valid tracker target
	d.TargetIDs = []string{"t1"}
	require.NoError(t, d.Validate())

	// FromUserID empty
	d = validPersonalInvite()
	d.FromUserID = ""
	assert.Error(t, d.Validate())

	// FromUserID mismatch
	d = validPersonalInvite()
	d.FromUserID = "different_user"
	assert.Error(t, d.Validate())

	// SpaceID empty with Space not nil
	d = validPersonalInvite()
	d.SpaceID = ""
	d.Space = &InviteSpace{Type: "family"}
	assert.Error(t, d.Validate())

	// Created invalid
	d = validPersonalInvite()
	d.Created = dbmodels.CreatedInfo{} // invalid client info
	assert.Error(t, d.Validate())

	// Space invalid
	d = validPersonalInvite()
	d.Space = &InviteSpace{Type: ""}
	assert.Error(t, d.Validate())

	// Roles empty when SpaceID present
	d = validPersonalInvite()
	d.Roles = nil
	assert.Error(t, d.Validate())

	// Roles element blank
	d = validPersonalInvite()
	d.Roles = []string{"   "}
	assert.Error(t, d.Validate())

	// Personal invite missing ToSpaceContactID
	d = validPersonalInvite()
	d.ToSpaceContactID = ""
	assert.Error(t, d.Validate())

	// Mass invite with ToSpaceContactID
	dMass := validPersonalInvite()
	dMass.Type = InviteTypeMass
	dMass.To = nil
	dMass.ToSpaceContactID = "space1:contact1"
	assert.Error(t, dMass.Validate())

	// ToSpaceContactID starts with ':'
	d = validPersonalInvite()
	d.ToSpaceContactID = ":contact1"
	assert.Error(t, d.Validate())

	// ToSpaceContactID ends with ':'
	d = validPersonalInvite()
	d.ToSpaceContactID = "contact1:"
	assert.Error(t, d.Validate())

	// Email channel address validation
	dEmail := validPersonalInvite()
	dEmail.Channel = "email"
	dEmail.Address = "invalid-address"
	assert.Error(t, dEmail.Validate())

	dEmail.Address = "Name <test@acme.test>"
	assert.Error(t, dEmail.Validate())

	dEmail.Address = "Test@acme.test"
	assert.Error(t, dEmail.Validate())

	dEmail.Address = "test@acme.test"
	require.NoError(t, dEmail.Validate())

	// Unknown channel on Dbo
	dBadChan := validPersonalInvite()
	dBadChan.Channel = "bad-channel"
	assert.Error(t, dBadChan.Validate())

	// Missing Address on non-compose-only personal invite without SMS phone
	dNoAddr := validPersonalInvite()
	dNoAddr.ComposeOnly = false
	dNoAddr.Address = ""
	assert.Error(t, dNoAddr.Validate())

	// SMS with phone satisfies delivery target
	dSms := validPersonalInvite()
	dSms.ComposeOnly = false
	dSms.Channel = "sms"
	dSms.Address = ""
	dSms.To = &InviteTo{
		InviteContact: InviteContact{Channel: "sms", Phone: "+15551234567"},
	}
	require.NoError(t, dSms.Validate())

	// Pin empty
	d = validPersonalInvite()
	d.Pin = ""
	assert.Error(t, d.Validate())
}

func TestInviteSpace_Validate(t *testing.T) {
	// Type empty
	sp := InviteSpace{}
	assert.Error(t, sp.Validate())

	// Family space with empty title -> valid
	sp = InviteSpace{Type: "family"}
	require.NoError(t, sp.Validate())

	// Work space with empty title -> invalid
	sp = InviteSpace{Type: "work"}
	assert.Error(t, sp.Validate())

	// Work space with title -> valid
	sp.Title = "Acme Corp"
	require.NoError(t, sp.Validate())
}

func TestMemberInviteBrief_Validate(t *testing.T) {
	mb := &MemberInviteBrief{}
	assert.Error(t, mb.Validate())

	mb.ID = "c1"
	assert.Error(t, mb.Validate()) // CreateTime zero

	mb.CreateTime = time.Now()
	mb.To = InviteTo{} // invalid To (empty channel)
	assert.Error(t, mb.Validate())

	mb.To = InviteTo{InviteContact: InviteContact{Channel: "link"}}
	require.NoError(t, mb.Validate())
}

func TestWithInvites(t *testing.T) {
	wi := WithInvites{
		Invites: []*MemberInviteBrief{nil},
	}
	assert.Error(t, wi.Validate())

	wi.Invites[0] = &MemberInviteBrief{}
	assert.Error(t, wi.Validate())

	now := time.Now()
	validBrief := &MemberInviteBrief{
		ID:         "c1",
		CreateTime: now,
		To:         InviteTo{InviteContact: InviteContact{Channel: "link", ContactID: "contact-1"}},
	}
	wi.Invites[0] = validBrief
	require.NoError(t, wi.Validate())

	// Lookup match
	got := wi.GetInviteBriefByChannelAndToContactID("link", "contact-1")
	assert.Equal(t, validBrief, got)

	// Lookup no match
	assert.Nil(t, wi.GetInviteBriefByChannelAndToContactID("link", "contact-unknown"))
	assert.Nil(t, wi.GetInviteBriefByChannelAndToContactID("email", "contact-1"))
}
