package facade4auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/appuser"
)

func referralTestCodes() dto4userus.ReferralCodes {
	return dto4userus.ReferralCodes{{Code: fmt.Sprintf("mi_%032d", 1), Source: "x", At: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)}}
}

func referralTestUser() dto4auth.DataToCreateUser {
	return dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: "resolver@example.test"},
		Email:       "resolver@example.test", EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
}

type referralHookCalls struct {
	prepared, written int
	userID, appID     string
	codes             dto4userus.ReferralCodes
	markerAtPrepare   error
}

// installReferralHook records each call. While preparing it reads the app's
// registration marker: not-found proves the hook runs before the marker is
// written, i.e. before any write of the registration transaction.
func installReferralHook(t *testing.T, prepareErr, writeErr error) *referralHookCalls {
	t.Helper()
	calls := &referralHookCalls{}
	SetRegistrationReferralHook(func(ctx context.Context, tx dal.ReadSession, userID, appID string, codes dto4userus.ReferralCodes) (RegistrationReferralWriter, error) {
		calls.prepared++
		calls.userID, calls.appID, calls.codes = userID, appID, codes
		id, _ := RegistrationMarkerID(userID, appID)
		calls.markerAtPrepare = tx.Get(ctx, record.NewRecordWithData(RegistrationMarkerKey(id), &userAppRegistrationMarker{}))
		if prepareErr != nil {
			return nil, prepareErr
		}
		return func(context.Context, dal.ReadwriteTransaction) error {
			calls.written++
			return writeErr
		}, nil
	})
	t.Cleanup(func() { SetRegistrationReferralHook(nil) })
	return calls
}

func TestReferralHook_CreditedOnlyOnFirstRegistrationInTheApp(t *testing.T) {
	ctx, _, _ := personalResolverFixture(t)
	calls := installReferralHook(t, nil, nil)
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "sneat", referralTestCodes()); err != nil {
		t.Fatalf("first registration: %v", err)
	}
	if calls.prepared != 1 || calls.written != 1 || calls.appID != "sneat" || calls.userID != ctx.User().GetUserID() || len(calls.codes) != 1 {
		t.Fatalf("first registration calls = %+v", calls)
	}
	if !record.IsNotFound(calls.markerAtPrepare) {
		t.Fatalf("the hook must run before the registration marker is written, marker read: %v", calls.markerAtPrepare)
	}
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "sneat", referralTestCodes()); err != nil {
		t.Fatalf("repeated init: %v", err)
	}
	if calls.written != 1 {
		t.Fatalf("a repeated init in the same app must not credit again, written=%d", calls.written)
	}
}

func TestReferralHook_NotCalledWithoutCodesAppOrHook(t *testing.T) {
	ctx, _, _ := personalResolverFixture(t)
	calls := installReferralHook(t, nil, nil)
	if _, err := CreateUserRecordsFromClient(ctx, referralTestUser(), false, "sneat"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "", referralTestCodes()); err != nil {
		t.Fatal(err)
	}
	if calls.prepared != 0 {
		t.Fatalf("no codes or no bound app must not call the hook, calls=%+v", calls)
	}
	SetRegistrationReferralHook(nil)
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "datatug", referralTestCodes()); err != nil {
		t.Fatalf("no hook installed must be a no-op: %v", err)
	}
}

func TestReferralHook_FailuresFailTheInit(t *testing.T) {
	for name, tc := range map[string]struct{ prepareErr, writeErr error }{
		"prepare": {prepareErr: errors.New("read failed")},
		"write":   {writeErr: errors.New("write failed")},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, _, _ := personalResolverFixture(t)
			installReferralHook(t, tc.prepareErr, tc.writeErr)
			_, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "sneat", referralTestCodes())
			if err == nil || !strings.Contains(err.Error(), "referral") {
				t.Fatalf("want a referral error, got %v", err)
			}
		})
	}
}

func TestCreateUserRecordsFromClientWithReferrals_RefusesBadInput(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "u1")
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "nope", nil); !errors.Is(err, ErrUnknownRegistrationApp) {
		t.Errorf("unknown app: %v", err)
	}
	bad := dto4userus.ReferralCodes{{Code: "bad", At: time.Now()}}
	if _, err := CreateUserRecordsFromClientWithReferrals(ctx, referralTestUser(), false, "sneat", bad); !errors.Is(err, facade.ErrBadRequest) {
		t.Errorf("invalid codes must be a bad request: %v", err)
	}
}
