package dbo4invitus

import (
	"strings"
	"testing"
)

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
