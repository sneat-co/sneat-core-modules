package const4oauth

import "testing"

func TestIsAuthorityClientIdentifier(t *testing.T) {
	for value, want := range map[string]bool{
		ClientIDDataTugAuthorityCLI: true,
		ClientIDDataTugAuthorityWeb: true,
		ClientIDDataTugCLI:          false,
		ClientIDSneatWeb:            false,
		"":                          false,
	} {
		if got := IsAuthorityClientIdentifier(value); got != want {
			t.Errorf("IsAuthorityClientIdentifier(%q) = %v, want %v", value, got, want)
		}
	}
}
