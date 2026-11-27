package facade4auth

// Issue #401: the age group given at init reaches the stored user record. Runs on the strict memory DB here
// and on the Firestore emulator in carbon_verify_firestore_integration_test.go (TestCarbonFirestoreAgeGroup).
//   - a new user is stored with the age group given;
//   - an existing user whose age group is "unknown" gets it, in the same update as the default Spaces;
//   - an existing user's known age group is kept by a later init;
//   - a stored record with an empty age group is refused at load (UserDbo.Validate requires an age group), so init
//     never sees an empty stored age group (review M2);
//   - the exported tx worker refuses an unknown age group as a bad request without storing or echoing it (M3).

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

func carbonAgeGroupInit(t *testing.T, ctx facade.ContextWithUser, ageGroup string, isCreateDefaultSpaces bool) {
	t.Helper()
	req := carbonRequest(ctx.User().GetUserID())
	req.AgeGroup = ageGroup
	if _, err := CreateUserRecords(ctx, req, isCreateDefaultSpaces); err != nil {
		t.Fatalf("init %s with age group %q: %v", ctx.User().GetUserID(), ageGroup, err)
	}
}

func runCarbonAgeGroup(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	storedAgeGroup := func(t *testing.T, ctx facade.ContextWithUser, db dal.DB) any {
		return carbonRawUser(t, ctx, db, ctx.User().GetUserID())["ageGroup"]
	}

	t.Run("new_user_with_age_group", func(t *testing.T) {
		userID := prefix + "new"
		ctx, db := setup(t, userID)
		carbonAgeGroupInit(t, ctx, "adult", false)
		if got := storedAgeGroup(t, ctx, db); got != "adult" {
			t.Errorf("stored age group = %v, want adult", got)
		}
	})
	t.Run("existing_unknown_is_set", func(t *testing.T) {
		userID := prefix + "unknown"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		if got := storedAgeGroup(t, ctx, db); got != "unknown" {
			t.Fatalf("age group after sign-up without one = %v, want unknown", got)
		}
		carbonAgeGroupInit(t, ctx, "undisclosed", true)
		if got := storedAgeGroup(t, ctx, db); got != "undisclosed" {
			t.Errorf("stored age group = %v, want undisclosed", got)
		}
	})
	t.Run("existing_known_is_kept", func(t *testing.T) {
		userID := prefix + "known"
		ctx, db := setup(t, userID)
		carbonAgeGroupInit(t, ctx, "adult", false)
		carbonAgeGroupInit(t, ctx, "child", true)
		if got := storedAgeGroup(t, ctx, db); got != "adult" {
			t.Errorf("stored age group = %v, want the existing adult kept", got)
		}
	})
	t.Run("existing_empty_age_group_is_refused_at_load", func(t *testing.T) {
		userID := prefix + "empty"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("ageGroup", ""))
		req := carbonRequest(userID)
		req.AgeGroup = "adult"
		_, err := CreateUserRecords(ctx, req, false)
		if err == nil || !strings.Contains(err.Error(), "loaded from DB is not valid") {
			t.Fatalf("init of a stored user with an empty age group: err = %v, want the load-validation refusal", err)
		}
		if got := storedAgeGroup(t, ctx, db); got != "" {
			t.Errorf("stored age group = %v, want it untouched", got)
		}
	})
	const bad = "not-an-age-group-xyz"
	txWorker := func(t *testing.T, ctx facade.ContextWithUser, ageGroup string, isCreateDefaultSpaces bool) error {
		req := carbonRequest(ctx.User().GetUserID())
		req.AgeGroup = ageGroup
		userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: ctx.User().GetUserID()}}
		return dal4userus.RunUserWorker(ctx, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
			params := CreateUserWorkerParams{UserWorkerParams: p}
			if err := CreateUserRecordsTxWorker(ctx, tx, userInfo, req, &params, isCreateDefaultSpaces); err != nil {
				return err
			}
			return dal.ApplyChanges(ctx, tx, &params.Changes)
		})
	}
	requireBadAgeGroup := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, facade.ErrBadRequest) || !strings.Contains(err.Error(), "ageGroup") {
			t.Fatalf("err = %v, want a bad request on age group", err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error echoes the refused value: %v", err)
		}
	}
	t.Run("tx_worker_refuses_unknown_age_group_for_existing_user", func(t *testing.T) {
		userID := prefix + "txexisting"
		ctx, db := setup(t, userID)
		carbonSignUp(t, ctx, false)
		requireBadAgeGroup(t, txWorker(t, ctx, bad, false))
		if got := storedAgeGroup(t, ctx, db); got != "unknown" {
			t.Errorf("stored age group = %v, want unknown kept", got)
		}
	})
	t.Run("tx_worker_refuses_unknown_age_group_for_new_user", func(t *testing.T) {
		userID := prefix + "txnew"
		ctx, db := setup(t, userID)
		requireBadAgeGroup(t, txWorker(t, ctx, bad, true))
		raw := map[string]any{}
		if err := db.Get(ctx, record.NewRecordWithData(dbo4userus.NewUserKey(userID), &raw)); !errors.Is(err, record.ErrRecordNotFound) {
			t.Errorf("user record written for a refused age group (Get err = %v)", err)
		}
	})
}

func TestCarbonAgeGroup(t *testing.T) {
	runCarbonAgeGroup(t, "agegroup-", carbonMemorySetup)
}
