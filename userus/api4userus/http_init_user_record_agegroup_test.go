package api4userus

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// Issue #401: the ageGroup picked in the required-fields modal must reach the user record.

func newAgeGroupInitCall(t *testing.T) *initUserRecordCall {
	t.Helper()
	return newInitUserRecordCall(t, &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+353871234567"})
}

func TestInitUserRecord_AgeGroup_NewUserFromModalRequest(t *testing.T) {
	c := newAgeGroupInitCall(t)
	res := c.post("uid-1", `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"female","ageGroup":"adult"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.AgeGroup; got != "adult" {
		t.Errorf("ageGroup = %q, want %q", got, "adult")
	}
}

func TestInitUserRecord_AgeGroup_NewUserWithoutAgeGroupIsUnknown(t *testing.T) {
	c := newAgeGroupInitCall(t)
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.AgeGroup; got != "unknown" {
		t.Errorf("ageGroup = %q, want %q", got, "unknown")
	}
}

// The usual sign-up: a first init without ageGroup, then the modal fills it in.
func TestInitUserRecord_AgeGroup_ModalSetsUnknownAgeGroupOfExistingUser(t *testing.T) {
	c := newAgeGroupInitCall(t)
	if res := c.post("uid-1", `{"authProvider":"phone"}`); res.Code != http.StatusOK {
		t.Fatalf("initial init status = %d, body: %s", res.Code, res.Body.String())
	}
	res := c.post("uid-1", `{"names":{"firstName":"Ada","lastName":"Lovelace"},"gender":"male","ageGroup":"child"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.AgeGroup; got != "child" {
		t.Errorf("ageGroup = %q, want %q", got, "child")
	}
}

// A later init must not overwrite an ageGroup the user already has.
func TestInitUserRecord_AgeGroup_LaterInitKeepsKnownAgeGroup(t *testing.T) {
	c := newAgeGroupInitCall(t)
	if res := c.post("uid-1", `{"names":{"firstName":"Ada"},"ageGroup":"adult"}`); res.Code != http.StatusOK {
		t.Fatalf("initial init status = %d, body: %s", res.Code, res.Body.String())
	}
	res := c.post("uid-1", `{"names":{"firstName":"Ada"},"ageGroup":"child"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", res.Code, res.Body.String())
	}
	if got := c.user("uid-1").Data.AgeGroup; got != "adult" {
		t.Errorf("ageGroup = %q, want the existing %q kept", got, "adult")
	}
}

// Arbitrary text is refused with 400 and never stored; the error does not echo it.
func TestInitUserRecord_AgeGroup_UnknownValueIsRefused(t *testing.T) {
	c := newAgeGroupInitCall(t)
	const bad = "not-an-age-group-xyz"
	res := c.post("uid-1", `{"names":{"firstName":"Ada"},"ageGroup":"`+bad+`"}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body: %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), bad) {
		t.Errorf("error body echoes the refused value: %s", res.Body.String())
	}
	c.requireUserAbsent("uid-1")
}
