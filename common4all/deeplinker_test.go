package common4all

import "testing"

func TestHost_Production(t *testing.T) {
	if got := host("production"); got != "debtus.app" {
		t.Fatalf("host(production) = %q, want %q", got, "debtus.app")
	}
}
