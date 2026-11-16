package facade4auth

// Issue #392: the gender given at init reaches the stored user record. Runs on the strict memory DB here
// and on the Firestore emulator in carbon_verify_firestore_integration_test.go (TestCarbonFirestoreGender).
//   - a new user is stored with the gender given;
//   - an existing user whose gender is "unknown" gets it, in the same update as the default Spaces;
//   - an existing user's known gender is kept by a later init;
//   - a stored record with an empty gender is refused at load (UserDbo.Validate requires gender), so init
//     never sees an empty stored gender (review M2);
//   - the exported tx worker refuses an unknown gender as a bad request without storing or echoing it (M3).

import (
	"errors"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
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
	t.Run("existing_empty_gender_is_refused_at_load", func(t *testing.T) {
		userID := prefix + "empty"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("gender", ""))
		req := carbonRequest(userID)
		req.Gender = "female"
		_, err := CreateUserRecords(ctx, req, false)
		if err == nil || !strings.Contains(err.Error(), "loaded from DB is not valid") {
			t.Fatalf("init of a stored user with an empty gender: err = %v, want the load-validation refusal", err)
		}
		if got := storedGender(t, ctx, db); got != "" {
			t.Errorf("stored gender = %v, want it untouched", got)
		}
	})
	const bad = "not-a-gender-xyz"
	txWorker := func(t *testing.T, ctx facade.ContextWithUser, gender string, isCreateDefaultSpaces bool) error {
		req := carbonRequest(ctx.User().GetUserID())
		req.Gender = gender
		userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID()}}
		return dal4userus.RunUserWorker(ctx, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
			params := CreateUserWorkerParams{UserWorkerParams: p}
			if err := CreateUserRecordsTxWorker(ctx, tx, userInfo, req, &params, isCreateDefaultSpaces); err != nil {
				return err
			}
			return dal.ApplyChanges(ctx, tx, &params.Changes)
		})
	}
	requireBadGender := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, facade.ErrBadRequest) || !strings.Contains(err.Error(), "gender") {
			t.Fatalf("err = %v, want a bad request on gender", err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error echoes the refused value: %v", err)
		}
	}
	t.Run("tx_worker_refuses_unknown_gender_for_existing_user", func(t *testing.T) {
		userID := prefix + "txexisting"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		requireBadGender(t, txWorker(t, ctx, bad, false))
		if got := storedGender(t, ctx, db); got != "unknown" {
			t.Errorf("stored gender = %v, want unknown kept", got)
		}
	})
	t.Run("tx_worker_refuses_unknown_gender_for_new_user", func(t *testing.T) {
		userID := prefix + "txnew"
		ctx, db := setup(t, userID)
		requireBadGender(t, txWorker(t, ctx, bad, true))
		raw := map[string]any{}
		if err := db.Get(ctx, record.NewRecordWithData(dbo4userus.NewUserKey(userID), &raw)); !errors.Is(err, record.ErrRecordNotFound) {
			t.Errorf("user record written for a refused gender (Get err = %v)", err)
		}
	})
}

func TestCarbonGender(t *testing.T) {
	runCarbonGender(t, "gender-", carbonMemorySetup)
}
