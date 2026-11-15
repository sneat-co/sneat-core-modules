package facade4auth

// Issue #392: the gender given at init reaches the stored user record. Runs on the strict memory DB here
// and on the Firestore emulator in carbon_verify_firestore_integration_test.go (TestCarbonFirestoreGender).
//   - a new user is stored with the gender given;
//   - an existing user whose gender is "unknown" gets it, in the same update as the default Spaces;
//   - an existing user's known gender is kept by a later init.

import (
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
)

func carbonGenderInit(t *testing.T, ctx facade.ContextWithUser, gender string, isCreateDefaultSpaces bool) {
	t.Helper()
	req := carbonRequest(ctx.User().GetUserID())
	req.Gender = gender
	if _, err := CreateUserRecords(ctx, req, isCreateDefaultSpaces); err != nil {
		t.Fatalf("init %s with gender %q: %v", ctx.User().GetUserID(), gender, err)
	}
}

func runCarbonGender(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	storedGender := func(t *testing.T, ctx facade.ContextWithUser, db dal.DB) any {
		return carbonRawUser(t, ctx, db, ctx.User().GetUserID())["gender"]
	}

	t.Run("new_user_with_gender", func(t *testing.T) {
		userID := prefix + "new"
		ctx, db := setup(t, userID)
		carbonGenderInit(t, ctx, "female", false)
		if got := storedGender(t, ctx, db); got != "female" {
			t.Errorf("stored gender = %v, want female", got)
		}
	})
	t.Run("existing_unknown_is_set", func(t *testing.T) {
		userID := prefix + "unknown"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		if got := storedGender(t, ctx, db); got != "unknown" {
			t.Fatalf("gender after sign-up without one = %v, want unknown", got)
		}
		carbonGenderInit(t, ctx, "undisclosed", true)
		if got := storedGender(t, ctx, db); got != "undisclosed" {
			t.Errorf("stored gender = %v, want undisclosed", got)
		}
	})
	t.Run("existing_known_is_kept", func(t *testing.T) {
		userID := prefix + "known"
		ctx, db := setup(t, userID)
		carbonGenderInit(t, ctx, "female", false)
		carbonGenderInit(t, ctx, "male", true)
		if got := storedGender(t, ctx, db); got != "female" {
			t.Errorf("stored gender = %v, want the existing female kept", got)
		}
	})
}

func TestCarbonGender(t *testing.T) {
	runCarbonGender(t, "gender-", carbonMemorySetup)
}
