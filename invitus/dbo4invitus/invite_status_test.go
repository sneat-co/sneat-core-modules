package dbo4invitus

import "testing"

func TestPendingLikeInviteStatuses(t *testing.T) {
	statuses := PendingLikeInviteStatuses()
	if len(statuses) != 5 {
		t.Fatalf("expected 5 pending-like statuses, got %v", statuses)
	}
	statuses[0] = InviteStatusRevoked
	if PendingLikeInviteStatuses()[0] != InviteStatusPending {
		t.Fatal("PendingLikeInviteStatuses must return a copy")
	}
	for _, s := range []InviteStatus{InviteStatusPending, InviteStatusSending, InviteStatusSent, "active", ""} {
		if !IsPendingLikeInviteStatus(s) {
			t.Errorf("%s should be pending-like", s)
		}
	}
	for _, s := range []InviteStatus{InviteStatusAccepted, InviteStatusDeclined, InviteStatusRevoked, InviteStatusExpired, "unknown"} {
		if IsPendingLikeInviteStatus(s) {
			t.Errorf("%q should not be pending-like", s)
		}
	}
}
