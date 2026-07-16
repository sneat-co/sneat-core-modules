package const4userus

import "testing"

func TestIsKnownUserAccountProvider(t *testing.T) {
	knownProviders := []AuthProviderCode{
		TelegramAuthProvider,
		GoogleAuthProvider,
		FacebookAuthProvider,
		FacebookMessengerAuthProvider,
		EmailAuthProvider,
		ViberAuthProvider,
		LineAuthProvider,
		WeChatAuthProvider,
		WhatsAppAuthProvider,
	}
	for _, p := range knownProviders {
		if !IsKnownUserAccountProvider(p) {
			t.Errorf("IsKnownUserAccountProvider(%q) = false, want true", p)
		}
	}
	if IsKnownUserAccountProvider("unknown") {
		t.Error("IsKnownUserAccountProvider(\"unknown\") = true, want false")
	}
	if IsKnownUserAccountProvider("") {
		t.Error("IsKnownUserAccountProvider(\"\") = true, want false")
	}
}
