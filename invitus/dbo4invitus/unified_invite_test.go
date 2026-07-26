package dbo4invitus

import (
	"testing"
	"time"
)

func TestTargetValidate_HappeningRequiresSpaceAndHappeningIDs(t *testing.T) {
	t.Parallel()

	valid := NewHappeningTarget("space-1", "happening-1")
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid happening target: %v", err)
	}
	if got := valid.SpaceID(); got != "space-1" {
		t.Fatalf("SpaceID() = %q, want space-1", got)
	}
	if got := valid.HappeningID(); got != "happening-1" {
		t.Fatalf("HappeningID() = %q, want happening-1", got)
	}

	for _, target := range []Target{
		{Type: TargetTypeHappening},
		{Type: TargetTypeHappening, IDs: []string{"happening-1"}},
		{Type: TargetTypeHappening, IDs: []string{"space-1", ""}},
		{Type: TargetType("event"), IDs: []string{"space-1", "event-1"}},
	} {
		if err := target.Validate(); err == nil {
			t.Fatalf("Target.Validate() unexpectedly accepted %+v", target)
		}
	}
}

func TestInviteResponseDboValidate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 7, 25, 10, 0, 0, 0, time.UTC)
	base := InviteResponseDbo{
		InviteID:        "invite-1",
		Target:          NewHappeningTarget("space-1", "happening-1"),
		TargetKey:       NewHappeningTarget("space-1", "happening-1").IndexKey(),
		ResponderUserID: "user-1",
		Status:          ResponseStatusYes,
		Adults:          1,
		ViaAccount:      true,
		SubmittedAt:     now,
		UpdatedAt:       now,
		OperationID:     "respond-1",
		RequestID:       "request-1",
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid response: %v", err)
	}

	noWithHeadcount := base
	noWithHeadcount.Status = ResponseStatusNo
	if err := noWithHeadcount.Validate(); err == nil {
		t.Fatal("no response with headcount unexpectedly validated")
	}

	unknown := base
	unknown.Status = "later"
	if err := unknown.Validate(); err == nil {
		t.Fatal("unknown response status unexpectedly validated")
	}
}
