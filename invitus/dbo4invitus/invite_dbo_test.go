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
