package contract4invitus

import "testing"

func TestInviteGiftGrant_IdempotencyKey(t *testing.T) {
	g := InviteGiftGrant{InviteID: "mi_abc123"}
	if got, want := g.IdempotencyKey(), "invitus:gift:mi_abc123"; got != want {
		t.Fatalf("IdempotencyKey() = %q, want %q", got, want)
	}
}
