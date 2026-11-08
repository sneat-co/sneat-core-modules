package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// CommittedMe invites: referral/group links are mass link invites; a voucher
// is a single-use (Limit=1) mass invite delivered by email to Address.
func TestInviteDbo_Validate_CommittedMeTargetTypes(t *testing.T) {
	base := func() InviteDbo {
		return InviteDbo{
			InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "u1"}}},
			FromUserID: "u1",
			Status:     InviteStatusPending,
			Pin:        "1234",
			CreatedAt:  time.Now(),
			Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		}
	}
	for targetType, ids := range map[string][]string{
		TargetTypeCMReferral: {"u1"},
		TargetTypeCMGroup:    {"g1", "u1"},
		TargetTypeCMVoucher:  {"v1", "2"},
	} {
		invite := base()
		invite.TargetType, invite.TargetIDs = targetType, ids
		if targetType == TargetTypeCMVoucher {
			invite.Channel, invite.Address, invite.Limit = "email", "ann@example.com", 1
		}
		if err := invite.Validate(); err != nil {
			t.Errorf("%s: %v", targetType, err)
		}
	}
	invite := base()
	invite.TargetType, invite.TargetIDs = "cm_unknown", []string{"x"}
	if err := invite.Validate(); err == nil {
		t.Error("unknown cm_ target type must be refused")
	}
}

func TestIsProductOwnedTargetType(t *testing.T) {
	for _, tt := range []string{TargetTypeCMReferral, TargetTypeCMGroup, TargetTypeCMVoucher} {
		if !IsProductOwnedTargetType(tt) {
			t.Error(tt)
		}
	}
	for _, tt := range []string{"", "commitment", "tracker", "cm_other"} {
		if IsProductOwnedTargetType(tt) {
			t.Error(tt)
		}
	}
}
