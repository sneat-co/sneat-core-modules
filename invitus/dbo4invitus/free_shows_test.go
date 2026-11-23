package dbo4invitus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func freeShowsInvite() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "u-admin"}}},
		FromUserID: "u-admin",
		Status:     InviteStatusPending,
		TargetType: TargetTypeAMAStageFreeShows,
		TargetIDs:  []string{"u-admin", "email:ann@example.com"},
		Limit:      1,
		Expires:    time.Now().Add(time.Hour),
		GrantUnits: 3,
		GrantBand:  "2",
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "amastage", RemoteAddr: "server"}},
	}
}

func TestFreeShows_Valid(t *testing.T) {
	if err := freeShowsInvite().Validate(); err != nil {
		t.Fatal(err)
	}
	revoked := freeShowsInvite()
	revoked.Status, revoked.Revoked = InviteStatusRevoked, time.Now()
	if err := revoked.Validate(); err != nil {
		t.Fatal(err)
	}
	accepted := freeShowsInvite()
	accepted.Status, accepted.AcceptedByUserIDs, accepted.AcceptedCount, accepted.Claimed = InviteStatusAccepted, []string{"u-ann"}, 1, time.Now()
	if err := accepted.Validate(); err != nil {
		t.Fatal(err)
	}
	if !IsProductOwnedTargetType(TargetTypeAMAStageFreeShows) {
		t.Error("free-show codes must be product-owned so the public create route refuses them")
	}
	if !IsFreeShowsID("ABCDEFGH23") || IsFreeShowsID("ABCDEFGH2") || IsFreeShowsID("abcdefgh23") {
		t.Error("IsFreeShowsID")
	}
}

func TestFreeShows_Refusals(t *testing.T) {
	mod := func(f func(*InviteDbo)) func() InviteDbo {
		return func() InviteDbo { v := freeShowsInvite(); f(&v); return v }
	}
	for _, tc := range []struct {
		name, field string
		invite      func() InviteDbo
	}{
		{"personal", "to", mod(func(v *InviteDbo) { v.Type = InviteTypePersonal })},
		{"private", "type", mod(func(v *InviteDbo) { v.Type = InviteTypePrivate; v.To = &InviteTo{} })},
		{"pin", "pin", mod(func(v *InviteDbo) { v.Pin = "1234" })},
		{"one target", "targetIDs", mod(func(v *InviteDbo) { v.TargetIDs = []string{"u-admin"} })},
		{"not the admin first", "targetIDs", mod(func(v *InviteDbo) { v.TargetIDs[0] = "u-x" })},
		{"bad target", "targetIDs", mod(func(v *InviteDbo) { v.TargetIDs[1] = "kick:abc" })},
		{"in a space", "spaceID", mod(func(v *InviteDbo) { v.SpaceID, v.Roles = "s1", []string{"member"} })},
		{"no limit", "limit", mod(func(v *InviteDbo) { v.Limit = 0 })},
		{"no expiry", "expires", mod(func(v *InviteDbo) { v.Expires = time.Time{} })},
		{"no units", "grantUnits", mod(func(v *InviteDbo) { v.GrantUnits = 0 })},
		{"six units", "grantUnits", mod(func(v *InviteDbo) { v.GrantUnits = 6 })},
		{"bad band", "grantBand", mod(func(v *InviteDbo) { v.GrantBand = "6" })},
		{"a discount claim", "discountClaim", mod(func(v *InviteDbo) { v.DiscountClaim = &DiscountClaim{} })},
		{"accepted without claimant", "status", mod(func(v *InviteDbo) { v.Status = InviteStatusAccepted })},
		{"claimant while pending", "status", mod(func(v *InviteDbo) { v.AcceptedByUserIDs, v.AcceptedCount, v.Claimed = []string{"u"}, 1, time.Now() })},
		{"a count while pending", "status", mod(func(v *InviteDbo) { v.AcceptedCount = 2 })},
		{"empty claimant", "status", mod(func(v *InviteDbo) {
			v.Status, v.AcceptedByUserIDs, v.AcceptedCount, v.Claimed = InviteStatusAccepted, []string{""}, 1, time.Now()
		})},
		{"accepted and revoked", "status", mod(func(v *InviteDbo) {
			v.Status, v.AcceptedByUserIDs, v.AcceptedCount, v.Claimed, v.Revoked = InviteStatusAccepted, []string{"u"}, 1, time.Now(), time.Now()
		})},
		{"claimed after the expiry", "claimed", mod(func(v *InviteDbo) {
			v.Status, v.AcceptedByUserIDs, v.AcceptedCount, v.Claimed = InviteStatusAccepted, []string{"u"}, 1, v.Expires
		})},
		{"revoked without a time", "revoked", mod(func(v *InviteDbo) { v.Status = InviteStatusRevoked })},
		{"pending with a revocation", "revoked", mod(func(v *InviteDbo) { v.Revoked = time.Now() })},
		{"declined", "status", mod(func(v *InviteDbo) { v.Status = InviteStatusDeclined })},
		{"grant on another type", "grantUnits", func() InviteDbo { v := referralInvite(); v.GrantUnits = 1; return v }},
		{"band on another type", "grantUnits", func() InviteDbo { v := referralInvite(); v.GrantBand = "1"; return v }},
	} {
		err := tc.invite().Validate()
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: want an error naming %q, got %v", tc.name, tc.field, err)
		}
	}
}

func TestParseFreeShowsTarget(t *testing.T) {
	for _, ok := range []FreeShowsTarget{
		{Kind: FreeShowsTargetEmail, Email: "ann@example.com"},
		{Kind: FreeShowsTargetYouTube, ChannelID: "UCbob-1_x"},
		{Kind: FreeShowsTargetTwitch, ChannelID: "4455667"},
	} {
		got, parsed := ParseFreeShowsTarget(ok.String())
		if !parsed || got != ok {
			t.Errorf("%v: got %v %v", ok, got, parsed)
		}
	}
	for _, bad := range []string{"", "email", "email:Ann@example.com", "email:@x", "email:x@", "email:a b@x", "email:a@b@c", "email:" + strings.Repeat("a", 250) + "@x.io",
		"youtube:", "youtube:UC bob", "twitch:" + strings.Repeat("1", 65), "kick:x"} {
		if _, parsed := ParseFreeShowsTarget(bad); parsed {
			t.Errorf("%q must not parse", bad)
		}
	}
}
