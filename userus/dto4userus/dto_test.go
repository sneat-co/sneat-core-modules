package dto4userus

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/security"
	"github.com/strongo/strongoapp/person"
)

func TestInitSpaceInfo_Validate(t *testing.T) {
	// 1. Missing type
	s := InitSpaceInfo{}
	if err := s.Validate(); err == nil {
		t.Fatal("expected error for missing type")
	}

	// 2. Missing title
	s = InitSpaceInfo{Type: "personal"}
	if err := s.Validate(); err == nil {
		t.Fatal("expected error for missing title")
	}

	// 3. Valid
	s = InitSpaceInfo{Type: "personal", Title: "My Space"}
	if err := s.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestInitUserRecordRequest_Validate(t *testing.T) {
	// 1. Empty / valid
	req := &InitUserRecordRequest{}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for empty request: %v", err)
	}

	// 2. AuthProvider invalid
	req = &InitUserRecordRequest{AuthProvider: "invalid provider"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for invalid auth provider")
	}

	// 3. AuthProvider valid
	req = &InitUserRecordRequest{AuthProvider: "google.com"}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for valid auth provider: %v", err)
	}

	// 4. Names invalid
	req = &InitUserRecordRequest{Names: &person.NameFields{}}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for empty names")
	}

	// 5. Names valid
	req = &InitUserRecordRequest{Names: &person.NameFields{FirstName: "Alice"}}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for valid names: %v", err)
	}

	// 6. Email invalid
	req = &InitUserRecordRequest{Email: "invalid-email"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for invalid email")
	}

	// 7. Email valid
	req = &InitUserRecordRequest{Email: "test@example.com"}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for valid email: %v", err)
	}

	// 7a. AppID from Core's registration-app catalog is accepted
	req = &InitUserRecordRequest{AppID: "qnastage"}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for a catalog app ID: %v", err)
	}

	// 7b. AppID outside the catalog is refused on the appId field
	req = &InitUserRecordRequest{AppID: "not-a-registered-app"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for an app ID outside the registration-app catalog")
	} else if !strings.Contains(err.Error(), "appId") {
		t.Errorf("error does not name the appId field: %v", err)
	}

	// 8. Gender: the values the required-fields modal offers, and the other known ones, are valid
	for _, g := range []string{"male", "female", "other", "undisclosed", "nonbinary", "unknown"} {
		req = &InitUserRecordRequest{Gender: g}
		if err := req.Validate(); err != nil {
			t.Errorf("unexpected error for gender %q: %v", g, err)
		}
	}

	// 9. Gender: arbitrary text is refused and not echoed
	req = &InitUserRecordRequest{Gender: "not-a-gender-xyz"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for unknown gender")
	} else if strings.Contains(err.Error(), "not-a-gender-xyz") {
		t.Errorf("error echoes the refused value: %v", err)
	} else if !strings.Contains(err.Error(), "gender") {
		t.Errorf("error does not name the gender field: %v", err)
	}
}

func TestCreateUserRequest_Validate(t *testing.T) {
	security.AddKnownHosts("known-host.com")

	// 1. Invalid email
	req := &CreateUserRequest{Email: "invalid-email"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for invalid email")
	}

	// 2. Missing creator
	req = &CreateUserRequest{Email: "test@example.com"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for missing creator")
	}

	// 3. Unknown creator
	req = &CreateUserRequest{Email: "test@example.com", Creator: "unknown-host.com"}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error for unknown creator")
	}

	// 4. Valid
	req = &CreateUserRequest{Email: "test@example.com", Creator: "known-host.com"}
	if err := req.Validate(); err != nil {
		t.Fatalf("unexpected error for valid request: %v", err)
	}

	_ = CreateUserRequestWithRemoteClientInfo{CreateUserRequest: *req}
}

func TestInitUserRecordRequest_Validate_AgeGroup(t *testing.T) {
	// the values the required-fields modal offers, the other known ones, and none
	for _, g := range []string{"", "adult", "child", "senior", "undisclosed", "unknown"} {
		req := &InitUserRecordRequest{AgeGroup: g}
		if err := req.Validate(); err != nil {
			t.Errorf("unexpected error for ageGroup %q: %v", g, err)
		}
	}
	// arbitrary text is refused on the ageGroup field and not echoed
	err := (&InitUserRecordRequest{AgeGroup: "not-an-age-group-xyz"}).Validate()
	if err == nil {
		t.Fatal("expected error for unknown ageGroup")
	}
	if strings.Contains(err.Error(), "not-an-age-group-xyz") {
		t.Errorf("error echoes the refused value: %v", err)
	}
	if !strings.Contains(err.Error(), "ageGroup") {
		t.Errorf("error does not name the ageGroup field: %v", err)
	}
}
