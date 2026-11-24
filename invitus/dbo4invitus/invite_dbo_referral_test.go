package dbo4invitus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func referralInvite() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "u1"}}},
		FromUserID: "u1",
		Status:     InviteStatusSent,
		TargetType: TargetTypeReferral,
		TargetIDs:  []string{"qnastage", "u1"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "qnastage", RemoteAddr: "server"}},
	}
}

func TestInviteDbo_Validate_ReferralHasNoPin(t *testing.T) {
	if err := referralInvite().Validate(); err != nil {
		t.Fatalf("a PIN-less referral invite must be valid: %v", err)
	}
	if !IsProductOwnedTargetType(TargetTypeReferral) {
		t.Error("referral must be product-owned so the public create route refuses it")
	}
}

func TestInviteDbo_Validate_ReferralRefusals(t *testing.T) {
	personal := func() InviteDbo {
		v := validPersonalInvite()
		v.Pin, v.TargetType, v.TargetIDs = "", TargetTypeReferral, []string{"qnastage", "user123"}
		return v
	}
	for _, tc := range []struct {
		name, field string
		invite      func() InviteDbo
	}{
		{"with pin", "pin", func() InviteDbo { v := referralInvite(); v.Pin = "1234"; return v }},
		{"one target", "targetIDs", func() InviteDbo { v := referralInvite(); v.TargetIDs = []string{"u1"}; return v }},
		{"three targets", "targetIDs", func() InviteDbo { v := referralInvite(); v.TargetIDs = []string{"qnastage", "u1", "x"}; return v }},
		{"referrer differs from creator", "targetIDs", func() InviteDbo { v := referralInvite(); v.TargetIDs[1] = "u2"; return v }},
		{"in a space", "spaceID", func() InviteDbo { v := referralInvite(); v.SpaceID, v.Roles = "s1", []string{"member"}; return v }},
		{"personal", "type", personal},
	} {
		err := tc.invite().Validate()
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: want an error naming %q, got %v", tc.name, tc.field, err)
		}
	}
}

// CommittedMe's cm_referral is unchanged: it still needs a PIN.
func TestInviteDbo_Validate_CMReferralStillNeedsPin(t *testing.T) {
	v := referralInvite()
	v.TargetType, v.TargetIDs = TargetTypeCMReferral, []string{"u1"}
	err := v.Validate()
	if err == nil || !strings.Contains(err.Error(), "pin") {
		t.Fatalf("a cm_referral invite without a PIN must be refused for its pin, got %v", err)
	}
}
