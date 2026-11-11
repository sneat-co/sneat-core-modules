package dal4wallet

import (
	"reflect"
	"strings"
	"testing"
)

func TestProviderWalletKeysAreBoundedAndOwnerBound(t *testing.T) {
	long := strings.Repeat("financial-event:", 300)
	state := NewProviderWalletStateKey("owner", long)
	same := NewProviderWalletStateKey("owner", long)
	if !reflect.DeepEqual(state, same) || len(state.ID.(string)) != 64 {
		t.Fatalf("unstable/unbounded native source key %v", state)
	}
	other := NewProviderWalletStateKey("other", long)
	event := NewProviderWalletEventKey("owner", long)
	different := NewProviderWalletEventKey("owner", long+"other")
	if reflect.DeepEqual(state, other) || reflect.DeepEqual(state, event) || reflect.DeepEqual(event, different) {
		t.Fatal("native financial identities/owners collided")
	}
}
