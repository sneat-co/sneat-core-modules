package dbo4spaceus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func TestValidateInviteGate(t *testing.T) {
	for _, gate := range []string{"", "datatug.project_join", "a", "x-1.y_2.z"} {
		if err := ValidateInviteGate(gate); err != nil {
			t.Errorf("ValidateInviteGate(%q) = %v, want nil", gate, err)
		}
	}
	for _, gate := range []string{
		" datatug", "DataTug.join", "datatug.", ".datatug", "datatug..join", "_x", "a b",
		strings.Repeat("a", MaxInviteGateLength+1),
	} {
		if err := ValidateInviteGate(gate); err == nil {
			t.Errorf("ValidateInviteGate(%q) = nil, want error", gate)
		}
	}
}

func TestSpaceDbo_Validate_InviteGate(t *testing.T) {
	now := time.Now()
	space := SpaceDbo{
		SpaceBrief: SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Project", Status: dbmodels.StatusActive},
		InviteGate: "datatug.project_join",
	}
	space.CreatedAt, space.CreatedBy = now, "u1"
	space.UpdatedAt, space.UpdatedBy, space.Version = now, "u1", 1
	if err := space.Validate(); err != nil {
		t.Fatalf("a gated Space must validate: %v", err)
	}
	space.InviteGate = "Not A Gate"
	err := space.Validate()
	if err == nil || !strings.Contains(err.Error(), "inviteGate") {
		t.Fatalf("expected an inviteGate validation error, got %v", err)
	}
}
