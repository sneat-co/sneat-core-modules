package api4userus

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// Issue #392: the gender picked in the required-fields modal must reach the user record.

func newGenderInitCall(t *testing.T) *initUserRecordCall {
	t.Helper()
	return newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
}

func TestInitUserRecord_Gender_NewUserFromModalRequest(t *testing.T) {
	c := newGenderInitCall(t)
	res := c.post("uid-1", `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"female","ageGroup":"adult"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.Gender; got != "female" {
		t.Errorf("gender = %q, want %q", got, "female")
	}
}

func TestInitUserRecord_Gender_NewUserWithoutGenderIsUnknown(t *testing.T) {
	c := newGenderInitCall(t)
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.Gender; got != "unknown" {
		t.Errorf("gender = %q, want %q", got, "unknown")
	}
}

// The usual sign-up: a first init without gender, then the modal fills it in.
func TestInitUserRecord_Gender_ModalSetsUnknownGenderOfExistingUser(t *testing.T) {
	c := newGenderInitCall(t)
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("initial init status = %d, body: %s", res.Code, res.Body.String())
	}
	res := c.post("uid-1", `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"undisclosed","ageGroup":"adult"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.Gender; got != "undisclosed" {
		t.Errorf("gender = %q, want %q", got, "undisclosed")
	}
}

// A later init must not overwrite a gender the user already has.
func TestInitUserRecord_Gender_LaterInitKeepsKnownGender(t *testing.T) {
	c := newGenderInitCall(t)
	if res := c.post("uid-1", `{"names":{"firstName":"Ada"},"gender":"female"}`); res.Code != http.StatusOK {
		t.Fatalf("initial init status = %d, body: %s", res.Code, res.Body.String())
	}
	res := c.post("uid-1", `{"names":{"firstName":"Ada"},"gender":"male"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.Gender; got != "female" {
		t.Errorf("gender = %q, want the existing %q kept", got, "female")
	}
}

// Arbitrary text is refused with 400 and never stored; the error does not echo it.
func TestInitUserRecord_Gender_UnknownValueIsRefused(t *testing.T) {
	c := newGenderInitCall(t)
	const bad = "not-a-gender-xyz"
	res := c.post("uid-1", `{"names":{"firstName":"Ada"},"gender":"`+bad+`"}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body: %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), bad) {
		t.Errorf("error body echoes the refused value: %s", res.Body.String())
	}
	c.requireUserAbsent("uid-1")
}
