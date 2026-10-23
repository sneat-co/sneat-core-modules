package dbo4oauth

import (
	"strings"
	"testing"
	"time"
)

func TestDeviceInfo_Validate(t *testing.T) {
	valid := DeviceInfo{
		Name:          "My Laptop",
		OS:            "darwin",
		Arch:          "arm64",
		ClientVersion: "v1.0.0",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid device info, got: %v", err)
	}

	// Empty is also valid
	if err := (DeviceInfo{}).Validate(); err != nil {
		t.Fatalf("expected empty device info to be valid, got: %v", err)
	}

	// Length violations
	tests := []struct {
		name string
		info DeviceInfo
	}{
		{"name too long", DeviceInfo{Name: strings.Repeat("a", 121)}},
		{"os too long", DeviceInfo{OS: strings.Repeat("a", 33)}},
		{"arch too long", DeviceInfo{Arch: strings.Repeat("a", 33)}},
		{"client version too long", DeviceInfo{ClientVersion: strings.Repeat("a", 65)}},
		{"name control char", DeviceInfo{Name: "bad\nname"}},
		{"os control char", DeviceInfo{OS: "bad\x01os"}},
		{"arch control char", DeviceInfo{Arch: "bad\tarch"}},
		{"client version control char", DeviceInfo{ClientVersion: "bad\rver"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.info.Validate(); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestDeviceAuthorization_Validate(t *testing.T) {
	now := time.Now()
	valid := DeviceAuthorization{
		ClientID:            "client-1",
		Audience:            "aud-1",
		Product:             "prod-1",
		Scopes:              []string{"read", "write"},
		Status:              StatusPending,
		CreatedAt:           now,
		ExpiresAt:           now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid device auth, got: %v", err)
	}

	// Test missing client/audience/product
	for _, mod := range []func(*DeviceAuthorization){
		func(d *DeviceAuthorization) { d.ClientID = "" },
		func(d *DeviceAuthorization) { d.Audience = "  " },
		func(d *DeviceAuthorization) { d.Product = "" },
	} {
		d := valid
		mod(&d)
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "OAuth client, audience, and product are required") {
			t.Fatalf("expected client/audience/product error, got: %v", err)
		}
	}

	// Test scopes and time window
	for _, mod := range []func(*DeviceAuthorization){
		func(d *DeviceAuthorization) { d.Scopes = nil },
		func(d *DeviceAuthorization) { d.CreatedAt = time.Time{} },
		func(d *DeviceAuthorization) { d.ExpiresAt = d.CreatedAt }, // not after
		func(d *DeviceAuthorization) { d.ExpiresAt = d.CreatedAt.Add(-time.Minute) },
	} {
		d := valid
		mod(&d)
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "OAuth scopes and a valid time window are required") {
			t.Fatalf("expected scopes and time window error, got: %v", err)
		}
	}

	// Test invalid device
	{
		d := valid
		d.Device = DeviceInfo{Name: strings.Repeat("x", 200)}
		if err := d.Validate(); err == nil {
			t.Fatal("expected device validation error")
		}
	}

	// Test status and polling interval
	for _, mod := range []func(*DeviceAuthorization){
		func(d *DeviceAuthorization) { d.Status = "" },
		func(d *DeviceAuthorization) { d.PollIntervalSeconds = 0 },
		func(d *DeviceAuthorization) { d.PollIntervalSeconds = -1 },
	} {
		d := valid
		mod(&d)
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "OAuth status and polling interval are required") {
			t.Fatalf("expected status and polling interval error, got: %v", err)
		}
	}

	// Test approved / consumed / revoked require user
	for _, status := range []Status{StatusApproved, StatusConsumed, StatusRevoked} {
		d := valid
		d.Status = status
		d.UserID = ""
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "approved OAuth authorization requires a user") {
			t.Fatalf("expected user required for status %s, got: %v", status, err)
		}

		// Valid when user is provided
		d.UserID = "user-123"
		if err := d.Validate(); err != nil {
			t.Fatalf("expected valid with user for status %s, got: %v", status, err)
		}
	}

	// Denied does not require user
	{
		d := valid
		d.Status = StatusDenied
		d.UserID = ""
		if err := d.Validate(); err != nil {
			t.Fatalf("expected denied status without user to be valid, got: %v", err)
		}
	}
}

func TestUserCodeRef_Validate(t *testing.T) {
	now := time.Now()
	valid := UserCodeRef{
		AuthorizationID: "auth-1",
		ExpiresAt:       now.Add(5 * time.Minute),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid user code ref, got: %v", err)
	}

	// Missing authorization ID
	{
		r := valid
		r.AuthorizationID = "   "
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Fatalf("expected error on empty authorization id, got: %v", err)
		}
	}

	// Zero expiresAt
	{
		r := valid
		r.ExpiresAt = time.Time{}
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Fatalf("expected error on zero expiresAt, got: %v", err)
		}
	}
}

func TestAuthorizationCode_Validate(t *testing.T) {
	now := time.Now()
	valid := AuthorizationCode{
		ClientID:      "client-1",
		Audience:      "aud-1",
		Product:       "prod-1",
		UserID:        "user-1",
		RedirectURI:   "https://example.com/callback",
		Scopes:        []string{"read"},
		CodeChallenge: "challenge-hash",
		CreatedAt:     now,
		ExpiresAt:     now.Add(5 * time.Minute),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid authorization code, got: %v", err)
	}

	// Identity incomplete (ClientID, UserID, RedirectURI)
	for _, mod := range []func(*AuthorizationCode){
		func(c *AuthorizationCode) { c.ClientID = "" },
		func(c *AuthorizationCode) { c.UserID = "  " },
		func(c *AuthorizationCode) { c.RedirectURI = "" },
	} {
		c := valid
		mod(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "identity is incomplete") {
			t.Fatalf("expected identity incomplete error, got: %v", err)
		}
	}

	// Binding incomplete (CodeChallenge, Scopes, CreatedAt, ExpiresAt)
	for _, mod := range []func(*AuthorizationCode){
		func(c *AuthorizationCode) { c.CodeChallenge = "   " },
		func(c *AuthorizationCode) { c.Scopes = nil },
		func(c *AuthorizationCode) { c.CreatedAt = time.Time{} },
		func(c *AuthorizationCode) { c.ExpiresAt = c.CreatedAt },
		func(c *AuthorizationCode) { c.ExpiresAt = c.CreatedAt.Add(-time.Second) },
	} {
		c := valid
		mod(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "binding is incomplete") {
			t.Fatalf("expected binding incomplete error, got: %v", err)
		}
	}
}
