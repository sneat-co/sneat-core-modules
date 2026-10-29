package dbo4invitus

import (
	"strings"
	"testing"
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

func TestInviteDbo_Validate_Gate(t *testing.T) {
	invite := validPersonalInvite()
	invite.Gate = "datatug.project_join"
	if err := invite.Validate(); err != nil {
		t.Fatalf("a well-formed gate must validate: %v", err)
	}
	invite.Gate = "Not A Gate"
	err := invite.Validate()
	if err == nil {
		t.Fatal("expected a validation error for a malformed gate")
	}
	if !strings.Contains(err.Error(), "gate") {
		t.Errorf("error should name the gate field: %v", err)
	}
}
