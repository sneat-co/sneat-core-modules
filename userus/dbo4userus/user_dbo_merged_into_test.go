package dbo4userus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// TestUserDbo_MergedIntoUserID verifies the tombstone forward pointer
// (SYS-ID-030): a user record tombstoned by an account merge keeps
// MergedIntoUserID pointing at the surviving user and still validates.
func TestUserDbo_MergedIntoUserID(t *testing.T) {
	now := time.Now()
	user := UserDbo{
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: "user"},
		},
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:   briefs4contactus.ContactTypePerson,
				Gender: "unknown",
				Names: &person.NameFields{
					FirstName: "Merged",
					LastName:  "User",
				},
				AgeGroup: "unknown",
			},
			Status: "active",
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{
				HostOrApp:  "unit-test",
				RemoteAddr: "127.0.0.1",
			},
		},
	}
	user.CountryID = with.UnknownCountryID

	t.Run("empty_by_default", func(t *testing.T) {
		if user.MergedIntoUserID != "" {
			t.Fatalf("expected empty MergedIntoUserID by default, got %q", user.MergedIntoUserID)
		}
		if err := user.Validate(); err != nil {
			t.Fatalf("no error expected, got: %v", err)
		}
	})

	t.Run("tombstoned_record_validates", func(t *testing.T) {
		user.MergedIntoUserID = "survivor1"
		if err := user.Validate(); err != nil {
			t.Fatalf("tombstoned user record should still validate, got: %v", err)
		}
		if user.MergedIntoUserID != "survivor1" {
			t.Fatalf("expected MergedIntoUserID=survivor1, got %q", user.MergedIntoUserID)
		}
	})
}
