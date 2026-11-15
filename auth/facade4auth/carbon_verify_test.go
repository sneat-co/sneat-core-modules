package facade4auth

// Regression cases from the independent verification of #385-#388 (the "Carbon" review). They run on the
// strict memory DB here and on the Firestore emulator in carbon_verify_firestore_integration_test.go:
//   - M3a: a non-active user is given no default Spaces.
//   - M5c: init that creates no Spaces still sends a valid update list.
//   - M6: an unmodeled user field survives init with init data, and concurrent inits converge.
//   - Minor 7: the refusal warning carries no Space ID.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/logus"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

// carbonMemorySetup runs a case on a fresh strict memory DB.
func carbonMemorySetup(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
	fixtureCtx, memoryDB, _ := personalResolverFixture(t)
	// personalResolverFixture installs its own one-user auth stub; restore the per-UID one.
	carbonAuth(t)
	db := strictUpdateDB{DB: memoryDB}
	return facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, db), userID), db
}

func carbonAuth(t *testing.T) {
	previous := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previous })
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID: uid, ProviderID: "firebase", Email: uid + "@example.test",
		}, EmailVerified: true}, nil
	}
}

func carbonRequest(userID string) dto4auth.DataToCreateUser {
	email := userID + "@example.test"
	return dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: email},
		Email:       email, EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
}

func carbonSignUp(t *testing.T, ctx facade.ContextWithUser, isCreateDefaultSpaces bool) {
	t.Helper()
	if _, err := CreateUserRecords(ctx, carbonRequest(ctx.User().GetUserID()), isCreateDefaultSpaces); err != nil {
		t.Fatalf("sign-up %s: %v", ctx.User().GetUserID(), err)
	}
}

func carbonRawUpdate(t *testing.T, ctx context.Context, db dal.DB, userID string, updates ...update.Update) {
	t.Helper()
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, dbo4userus.NewUserKey(userID), updates)
	}); err != nil {
		t.Fatalf("raw update of %s: %v", userID, err)
	}
}

func carbonLinkSpace(t *testing.T, ctx context.Context, db dal.DB, userID string, space dbo4spaceus.SpaceEntry, roles ...string) {
	t.Helper()
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(userID)
		if err := tx.Get(ctx, user.Record); err != nil {
			return err
		}
		return tx.Update(ctx, user.Key, user.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
			SpaceBrief: space.Data.SpaceBrief, UserContactID: "member-" + userID, Roles: roles,
		}))
	})
	if err != nil {
		t.Fatalf("link %s to %s: %v", userID, space.ID, err)
	}
}

func carbonRawUser(t *testing.T, ctx context.Context, db dal.DB, userID string) map[string]any {
	t.Helper()
	raw := map[string]any{}
	r := record.NewRecordWithData(dbo4userus.NewUserKey(userID), &raw)
	if err := db.Get(ctx, r); err != nil {
		t.Fatal(err)
	}
	return raw
}

// ---- M3: non-active user must not be given default Spaces -----------------------------------------

func runCarbonM3(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	for _, status := range []string{dbmodels.StatusArchived, dbmodels.StatusDeleted} {
		for _, existing := range []coretypes.SpaceType{"", coretypes.SpaceTypeGroup, coretypes.SpaceTypeFamily} {
			name := status + "_" + string(existing)
			t.Run(name, func(t *testing.T) {
				userID := prefix + strings.TrimSuffix(name, "_")
				ctx, db := setup(t, userID)
				carbonSignUp(t, ctx, false)
				if existing != "" {
					if _, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: existing, Title: "Existing"}); err != nil {
						t.Fatal(err)
					}
				}
				carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("status", status))
				before, err := userSpaceRecords(ctx, db, userID)
				if err != nil {
					t.Fatalf("Spaces before init: %v", err)
				}
				if _, err = CreateUserRecords(ctx, carbonRequest(userID), true); err != nil {
					t.Fatalf("init of a non-active (%s) user: %v", status, err)
				}
				after, err := userSpaceRecords(ctx, db, userID)
				if err != nil {
					t.Fatalf("Spaces after init: %v", err)
				}
				if len(after) != len(before) {
					t.Errorf("non-active (%s) user given %d new Space(s) by init", status, len(after)-len(before))
				}
			})
		}
	}
}

func TestCarbonM3NonActiveUserGetsNoDefaultSpaces(t *testing.T) {
	runCarbonM3(t, "m3-", carbonMemorySetup)
}

// M5(c): no Spaces created (NoDefaultSpaces app) + names + timezone + placeholder title still
// yields a Firestore-valid update list (no de-dup needed). Expected GREEN.
func runCarbonM5NoSpacesUpdateValid(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	userID := prefix + "nospaces"
	ctx, db := setup(t, userID)
	carbonSignUp(t, ctx, false)
	req := carbonRequest(userID)
	req.Names = person.NameFields{FirstName: "A", LastName: "B"}
	req.IanaTimezone = "Europe/Dublin"
	for i := 0; i < 2; i++ {
		if _, err := CreateUserRecordsForApp(ctx, req, true, "askstage"); err != nil {
			t.Fatalf("init %d: %v", i, err)
		}
	}
	if raw := carbonRawUser(t, ctx, db, userID); raw["spaces"] != nil && len(raw["spaces"].(map[string]any)) != 0 {
		t.Errorf("askstage init created Spaces: %v", raw["spaces"])
	}
}

func TestCarbonM5NoSpacesUpdateValid(t *testing.T) {
	runCarbonM5NoSpacesUpdateValid(t, "m5-", carbonMemorySetup)
}

// ---- M6: unmodelled field kept WITH init-data updates (expected GREEN => coverage gap only) -------

func runCarbonM6UnmodeledWithInitData(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	for _, tc := range []struct {
		name  string
		names person.NameFields
		tz    string
	}{
		{"names_and_timezone", person.NameFields{FirstName: "Test", LastName: "Person"}, "Europe/Dublin"},
		{"timezone_only", person.NameFields{}, "Europe/Dublin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := prefix + tc.name
			ctx, db := setup(t, userID)
			carbonSignUp(t, ctx, false) // no timezone, placeholder title = email
			carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("legacyUnmodeled", "kept"))
			req := carbonRequest(userID)
			req.Names, req.IanaTimezone = tc.names, tc.tz
			if _, err := CreateUserRecords(ctx, req, true); err != nil {
				t.Fatal(err)
			}
			raw := carbonRawUser(t, ctx, db, userID)
			if raw["legacyUnmodeled"] != "kept" {
				t.Errorf("legacyUnmodeled = %v, want kept", raw["legacyUnmodeled"])
			}
			user, _ := dal4userus.GetUserByID(ctx, db, userID)
			if len(user.Data.Spaces) != 2 || user.Data.Timezone == nil || user.Data.Timezone.Iana != tc.tz {
				t.Errorf("spaces=%d timezone=%+v", len(user.Data.Spaces), user.Data.Timezone)
			}
		})
	}
}

func TestCarbonM6UnmodeledWithInitData(t *testing.T) {
	runCarbonM6UnmodeledWithInitData(t, "m6-", carbonMemorySetup)
}

// M6 concurrency: N concurrent inits of one existing Space-less user must end with exactly one
// family + one personal Space and no orphans.
func runCarbonM6Concurrent(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	userID := prefix + "concurrent"
	ctx, db := setup(t, userID)
	carbonSignUp(t, ctx, false)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = CreateUserRecords(ctx, carbonRequest(userID), true)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Logf("init %d: %v", i, err)
		}
	}
	user, err := dal4userus.GetUserByID(ctx, db, userID)
	if err != nil {
		t.Fatal(err)
	}
	created, _ := userSpaceRecords(ctx, db, userID)
	f := len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily))
	p := len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal))
	if f != 1 || p != 1 || len(created) != 2 {
		t.Errorf("after %d concurrent inits: family=%d personal=%d space records=%d, want 1/1/2", n, f, p, len(created))
	}
}

func TestCarbonM6Concurrent(t *testing.T) {
	runCarbonM6Concurrent(t, "m6-", carbonMemorySetup)
}

// ---- Minor 7: refusal warning must not log the Space ID ------------------------------------------

type carbonLogSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *carbonLogSink) Log(_ context.Context, e logus.LogEntry) error {
	s.mu.Lock()
	s.lines = append(s.lines, fmt.Sprintf(e.MessageFormat, e.MessageArgs...))
	s.mu.Unlock()
	return nil
}

var carbonSink = &carbonLogSink{}
var carbonSinkOnce sync.Once

func runCarbonMinor7(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonSinkOnce.Do(func() { logus.AddLogEntryHandler(carbonSink) })
	carbonAuth(t)
	userID := prefix + "unowned-log"
	ctx, db := setup(t, userID)
	owner := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), userID+"-owner")
	carbonSignUp(t, owner, false)
	carbonSignUp(t, ctx, false)
	p, err := facade4spaceus.CreateSpace(owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal, Title: "Owner Personal Space"})
	if err != nil {
		t.Fatal(err)
	}
	carbonLinkSpace(t, ctx, db, userID, p.Space, const4contactus.SpaceMemberRoleMember)
	carbonSink.mu.Lock()
	carbonSink.lines = nil
	carbonSink.mu.Unlock()
	carbonSignUp(t, ctx, true)
	carbonSink.mu.Lock()
	defer carbonSink.mu.Unlock()
	// The refusal must be logged, as the fixed message with the user ID and reason code only.
	want := "init withholds default Spaces: userID=" + userID + " reason=personal_space_ownership_refused"
	if !slices.Contains(carbonSink.lines, want) {
		t.Errorf("refusal line %q not logged; lines: %q", want, carbonSink.lines)
	}
	for _, line := range carbonSink.lines {
		for _, leak := range []string{string(p.Space.ID), "ownership is unavailable", "unauthorized"} {
			if strings.Contains(line, leak) {
				t.Errorf("log line carries %q (a Space ID or raw error text): %s", leak, line)
			}
		}
	}
}

func TestCarbonMinor7RefusalLogHasNoSpaceID(t *testing.T) {
	runCarbonMinor7(t, "m7-", carbonMemorySetup)
}
