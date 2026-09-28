package dto4userus

import (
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
