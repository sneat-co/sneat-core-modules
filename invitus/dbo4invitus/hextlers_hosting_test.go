package dbo4invitus

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func validHextlersHostingInvite() InviteDbo {
	created := time.Date(2026, 12, 28, 12, 0, 0, 123456000, time.UTC)
	return InviteDbo{
		InviteBase: InviteBase{
			Type: InviteTypeMass, Channel: "email",
			From: InviteFrom{InviteContact: InviteContact{UserID: "test-owner"}},
		},
		TargetType: TargetTypeHextlersHostDays, Environment: "test",
		Status: InviteStatusPending, Limit: 1, GrantUnits: 37,
		FromUserID: "test-owner", Address: "Sam+tag@bücher.example",
		CreatedAt: created, Expires: created.AddDate(0, 0, 60),
	}
}

func TestHextlersHostingInviteRecordValidation(t *testing.T) {
	valid := validHextlersHostingInvite()
	require.NoError(t, valid.Validate())
	require.True(t, IsProductOwnedTargetType(valid.TargetType))
	require.True(t, IsProductClaimedTargetType(valid.TargetType))

	sent := valid
	sent.Status, sent.Sent = InviteStatusSent, sent.Expires.Add(time.Second)
	require.NoError(t, sent.Validate(), "a late provider acceptance proves dispatch only")
	claimed := sent
	claimed.Status, claimed.ToUserID, claimed.Claimed = InviteStatusAccepted, "test-recipient", claimed.Expires.Add(-time.Microsecond)
	claimed.HostClaim = &HextlersClaim{
		AttemptHash: strings.Repeat("a", 64), UID: claimed.ToUserID, Space: "test_personal",
		ObservedAt: claimed.CreatedAt, IdentityUntil: claimed.Expires, SnapshotAt: claimed.CreatedAt,
		From: claimed.Claimed, Until: claimed.Claimed.AddDate(0, 0, claimed.GrantUnits),
	}
	require.NoError(t, claimed.Validate())
	revoked := sent
	revoked.Status, revoked.Revoked = InviteStatusRevoked, revoked.CreatedAt.Add(time.Second)
	require.NoError(t, revoked.Validate())

	for name, mutate := range map[string]func(*InviteDbo){
		"other environment":         func(v *InviteDbo) { v.Environment = "live" },
		"no environment":            func(v *InviteDbo) { v.Environment = "" },
		"wrong purpose":             func(v *InviteDbo) { v.TargetType = "user" },
		"wrong type":                func(v *InviteDbo) { v.Type = InviteTypePersonal },
		"channel":                   func(v *InviteDbo) { v.Channel = "sms" },
		"PIN":                       func(v *InviteDbo) { v.Pin = "1234" },
		"target IDs":                func(v *InviteDbo) { v.TargetIDs = []string{"test-target"} },
		"contact proof":             func(v *InviteDbo) { v.To = &InviteTo{} },
		"missing issuer":            func(v *InviteDbo) { v.FromUserID = "" },
		"mismatched issuer":         func(v *InviteDbo) { v.From.UserID = "someone-else" },
		"issuer contact":            func(v *InviteDbo) { v.From.ContactID = "test-contact" },
		"space":                     func(v *InviteDbo) { v.SpaceID = "test-space" },
		"space payload":             func(v *InviteDbo) { v.Space = &InviteSpace{} },
		"roles":                     func(v *InviteDbo) { v.Roles = []string{"owner"} },
		"member role":               func(v *InviteDbo) { v.MemberRole = "owner" },
		"gate":                      func(v *InviteDbo) { v.Gate = "hextlers.test" },
		"gift":                      func(v *InviteDbo) { v.Gift = &InviteGift{} },
		"product":                   func(v *InviteDbo) { v.Product = "hextlers" },
		"discount":                  func(v *InviteDbo) { v.DiscountClaim = &DiscountClaim{} },
		"show band":                 func(v *InviteDbo) { v.GrantBand = "1" },
		"empty address":             func(v *InviteDbo) { v.Address = "" },
		"name":                      func(v *InviteDbo) { v.Address = "Sam <Sam@example.org>" },
		"untrimmed address":         func(v *InviteDbo) { v.Address += " " },
		"two claims":                func(v *InviteDbo) { v.Limit = 2 },
		"stored history":            func(v *InviteDbo) { v.AcceptedByUserIDs = []string{"test-recipient"} },
		"missing creation":          func(v *InviteDbo) { v.CreatedAt = time.Time{} },
		"missing expiry":            func(v *InviteDbo) { v.Expires = time.Time{} },
		"expiry equal to creation":  func(v *InviteDbo) { v.Expires = v.CreatedAt },
		"submicrosecond expiry":     func(v *InviteDbo) { v.Expires = v.Expires.Add(time.Nanosecond) },
		"year out of range":         func(v *InviteDbo) { v.Expires = v.Expires.AddDate(8000, 0, 0) },
		"zero days":                 func(v *InviteDbo) { v.GrantUnits = 0 },
		"negative days":             func(v *InviteDbo) { v.GrantUnits = -1 },
		"day overflow":              func(v *InviteDbo) { v.GrantUnits = math.MaxInt },
		"creation metadata":         func(v *InviteDbo) { v.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test"} },
		"generic delivery":          func(v *InviteDbo) { v.InlineQueryID = "test-query" },
		"sent before creation":      func(v *InviteDbo) { v.Status = InviteStatusSent; v.Sent = v.CreatedAt.Add(-time.Second) },
		"sent without receipt":      func(v *InviteDbo) { v.Status = InviteStatusSent },
		"pending with send receipt": func(v *InviteDbo) { v.Sent = v.CreatedAt },
		"pending with claimant":     func(v *InviteDbo) { v.ToUserID = "test-recipient" },
		"pending with revocation":   func(v *InviteDbo) { v.Revoked = v.CreatedAt },
		"accepted without proof":    func(v *InviteDbo) { v.Status = InviteStatusAccepted },
		"accepted at expiry":        func(v *InviteDbo) { *v = claimed; v.Claimed = v.Expires },
		"accepted and revoked":      func(v *InviteDbo) { *v = claimed; v.Revoked = v.CreatedAt },
		"revoked without time":      func(v *InviteDbo) { v.Status = InviteStatusRevoked },
		"unsupported status":        func(v *InviteDbo) { v.Status = InviteStatusLegacyActive },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := valid
			mutate(&invalid)
			require.Error(t, invalid.Validate())
		})
	}
}

func TestHextlersHostingInviteRecordOptionalEnvironment(t *testing.T) {
	field, ok := reflect.TypeFor[InviteDbo]().FieldByName("Environment")
	require.True(t, ok)
	require.Equal(t, "environment,omitempty", field.Tag.Get("firestore"))

	v := validHextlersHostingInvite()
	payload, err := json.Marshal(v)
	require.NoError(t, err)
	var roundTrip InviteDbo
	require.NoError(t, json.Unmarshal(payload, &roundTrip))
	require.Equal(t, v, roundTrip)
	require.NoError(t, roundTrip.Validate())

	v.TargetType, v.Environment, v.GrantUnits, v.Address, v.Pin = "", "", 0, "", "legacy-pin"
	v.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	require.NoError(t, v.Validate())
	payload, err = json.Marshal(v)
	require.NoError(t, err)
	require.NotContains(t, string(payload), `"environment"`)
}
