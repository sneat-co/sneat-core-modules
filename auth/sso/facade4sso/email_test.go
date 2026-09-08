// Copyright 2026 Sneat.app

package facade4sso

import "testing"

func TestEmailDomain(t *testing.T) {
	tests := []struct {
		email  string
		domain string
		valid  bool
	}{
		{email: "alice@Acme.COM", domain: "acme.com", valid: true},
		{email: " alice@acme.com ", domain: "acme.com", valid: true},
		{email: "Alice <alice@acme.com>", valid: false},
		{email: "alice@localhost", valid: false},
		{email: "not-an-email", valid: false},
	}
	for _, test := range tests {
		t.Run(test.email, func(t *testing.T) {
			domain, err := EmailDomain(test.email)
			if (err == nil) != test.valid || domain != test.domain {
				t.Fatalf("EmailDomain(%q) = %q, %v", test.email, domain, err)
			}
		})
	}
}
