package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func TestInviteDbo_Validate(t *testing.T) {
	invite := InviteDbo{}
	if err := invite.Validate(); err == nil {
		t.Fatal("error expected for empty value")
	}
}

// TestInviteDbo_Validate_CommitmentTargetType verifies that a mass/link invite
// with TargetType "commitment" and 3 TargetIDs (commitmentID, assignmentID,
// purpose) passes validation after the allow-list extension.
func TestInviteDbo_Validate_CommitmentTargetType(t *testing.T) {
	invite := InviteDbo{
		InviteBase: InviteBase{
			Type:    InviteTypeMass,
			Channel: "link",
			From: InviteFrom{
				InviteContact: InviteContact{UserID: "user123"},
			},
		},
		FromUserID: "user123",
		Status:     InviteStatusPending,
		Pin:        "1234",
		TargetType: "commitment",
		TargetIDs:  []string{"cmt_abc", "ref_def", "accept"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "commitius", RemoteAddr: "server"}},
		Expires:    time.Now().Add(7 * 24 * time.Hour),
	}
	if err := invite.Validate(); err != nil {
		t.Fatalf("unexpected validation error for commitment invite: %v", err)
	}
}

// validPersonalInvite returns a minimal, otherwise-valid personal invite so
// tests can focus on MemberRole without repeating unrelated required fields.
func validPersonalInvite() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{
			Type:        InviteTypePersonal,
			Channel:     "link",
			ComposeOnly: true,
			From: InviteFrom{
				InviteContact: InviteContact{UserID: "user123"},
			},
			To: &InviteTo{
				InviteContact: InviteContact{Channel: "link", ContactID: "to_contact_1"},
			},
		},
		FromUserID:       "user123",
		Status:           InviteStatusPending,
		Pin:              "1234",
		SpaceID:          "space1",
		Roles:            []string{"contributor"},
		ToSpaceContactID: "space1:to_contact_1",
		CreatedAt:        time.Now(),
		Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
	}
}

// TestInviteDbo_Validate_MemberRoleOmitted proves an invite created before
// MemberRole existed -- or one that intentionally omits it -- is still valid,
// so the claim path's "default to member" fallback (facade4invitus) keeps
// working for every invite already pending.
func TestInviteDbo_Validate_MemberRoleOmitted(t *testing.T) {
	invite := validPersonalInvite()
	if invite.MemberRole != "" {
		t.Fatalf("expected zero-value MemberRole, got %q", invite.MemberRole)
	}
	if err := invite.Validate(); err != nil {
		t.Fatalf("unexpected validation error with MemberRole omitted: %v", err)
	}
}

// TestInviteDbo_Validate_MemberRoleCustomer proves a player invite can carry
// the founder's "customer" role (2026-08-19 ruling) through validation.
func TestInviteDbo_Validate_MemberRoleCustomer(t *testing.T) {
	invite := validPersonalInvite()
	invite.MemberRole = "customer"
	if err := invite.Validate(); err != nil {
		t.Fatalf("unexpected validation error for MemberRole=customer: %v", err)
	}
}

// TestInviteDbo_Validate_MemberRoleBlank proves a present-but-blank
// MemberRole is rejected rather than silently accepted as "unspecified".
func TestInviteDbo_Validate_MemberRoleBlank(t *testing.T) {
	invite := validPersonalInvite()
	invite.MemberRole = "   "
	if err := invite.Validate(); err == nil {
		t.Fatal("expected validation error for blank MemberRole")
	}
}
