package entries4notificator

import (
	"testing"
)

func TestNewNotificatorUserEntry(t *testing.T) {
	entry := NewNotificatorUserEntry("u1")
	if entry.ID != "u1" {
		t.Fatalf("expected ID=u1, got %q", entry.ID)
	}
	if entry.Data == nil {
		t.Fatal("expected Data to be initialized")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
}
