package facade4auth

// Regression cases from the independent verification of #385-#388 (the "Carbon" review). They run on the
// strict memory DB here and on the Firestore emulator in carbon_verify_firestore_integration_test.go:
//   - M3a: a non-active user is given no default Spaces.
//   - M5c: init that creates no Spaces still sends a valid update list.
//   - M6: an unmodeled user field survives init with init data, and concurrent inits converge.
//   - Minor 7: the refusal warning carries no Space ID.
//   - B2 (issues #390, #399): a refused init (merge tombstone, not active) writes nothing at all, whatever
//     the app and Space policy; a personal-Space anomaly only stops default Spaces, on every path.
//   - M3b (issue #390): ResolvePersonalSpace commits no Space for a non-active user.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// carbonMemorySetup runs a case on a fresh strict memory DB that logs its writes.
func carbonMemorySetup(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
	fixtureCtx, memoryDB, _ := personalResolverFixture(t)
	// personalResolverFixture installs its own one-user auth stub; restore the per-UID one.
	carbonAuth(t)
	db := strictUpdateDB{DB: memoryDB, writes: new(writeLog)}
	return facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, db), userID), db
}

// carbonWrites returns the write log of a DB built by a carbon setup.
func carbonWrites(t *testing.T, db dal.DB) *writeLog {
	t.Helper()
	strict, ok := db.(strictUpdateDB)
	if !ok || strict.writes == nil {
		t.Fatalf("db %T does not log its writes", db)
	}
	return strict.writes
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

// ---- B2: a refused init writes nothing (issues #390, #399) -----------------------------------------

// carbonInitCall is one way to init an existing user: an app and a Space policy.
type carbonInitCall struct {
	name string
	run  func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error
}

// carbonInitCalls are the inits a refused account must refuse, whatever the app and the Space policy:
// an app with default Spaces, QnAStage (no default Spaces), default Spaces not requested, no app.
var carbonInitCalls = []carbonInitCall{
	{"datatug_default_spaces", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecordsForApp(ctx, req, true, "datatug")
		return err
	}},
	{"qnastage", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecordsForApp(ctx, req, true, "qnastage")
		return err
	}},
	{"qnastage_from_client", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecordsFromClient(ctx, req, true, "qnastage")
		return err
	}},
	{"datatug_no_default_spaces", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecordsForApp(ctx, req, false, "datatug")
		return err
	}},
	{"no_app_default_spaces", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecords(ctx, req, true)
		return err
	}},
	{"no_app_no_default_spaces", func(ctx facade.ContextWithUser, req dto4auth.DataToCreateUser) error {
		_, err := CreateUserRecords(ctx, req, false)
		return err
	}},
}

// carbonRefusal is a record an init refuses, and the inits that refuse it.
type carbonRefusal struct {
	name string
	// withDefaultSpaces: the user already has a family and a personal Space. A merge leaves both on the
	// tombstone, so this is the normal tombstone.
	withDefaultSpaces bool
	prepare           func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser)
	calls             []carbonInitCall
}

// carbonRefusals: a merge tombstone and a user who is not active are refused by every init (#399), with
// or without default Spaces.
func carbonRefusals() []carbonRefusal {
	status := func(value string) func(*testing.T, facade.ContextWithUser, dal.DB, facade.ContextWithUser) {
		return func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, _ facade.ContextWithUser) {
			carbonRawUpdate(t, ctx, db, ctx.User().GetUserID(), update.ByFieldName("status", value))
		}
	}
	mergedAway := func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, _ facade.ContextWithUser) {
		carbonRawUpdate(t, ctx, db, ctx.User().GetUserID(), update.ByFieldName("mergedIntoUserID", "survivor-user"))
	}
	var refusals []carbonRefusal
	for _, withSpaces := range []bool{false, true} {
		suffix := "_no_spaces"
		if withSpaces {
			suffix = "_with_default_spaces"
		}
		refusals = append(refusals,
			carbonRefusal{"merged_away" + suffix, withSpaces, mergedAway, carbonInitCalls},
			carbonRefusal{"archived" + suffix, withSpaces, status(dbmodels.StatusArchived), carbonInitCalls},
			carbonRefusal{"deleted" + suffix, withSpaces, status(dbmodels.StatusDeleted), carbonInitCalls},
		)
	}
	return refusals
}

// carbonLinkUnownedPersonal links a personal Space the owner created onto the user, as a member.
func carbonLinkUnownedPersonal(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser) {
	t.Helper()
	p, err := facade4spaceus.CreateSpace(owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal})
	if err != nil {
		t.Fatal(err)
	}
	carbonLinkSpace(t, ctx, db, ctx.User().GetUserID(), p.Space, const4contactus.SpaceMemberRoleMember)
}

// carbonLinkSecondPersonal links the owner's personal Space onto the user as a second personal brief.
func carbonLinkSecondPersonal(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser) {
	t.Helper()
	p, err := facade4spaceus.CreateSpace(owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal})
	if err != nil {
		t.Fatal(err)
	}
	carbonLinkSpace(t, ctx, db, ctx.User().GetUserID(), p.Space, const4contactus.SpaceMemberRoleOwner)
}

// runCarbonB2 runs every refused init (see carbonRefusals) with names and a timezone. Each must succeed,
// as before, and write nothing: no names, timezone, title or timestamp, no Space, no registration marker
// or outbox row, and no registration hook call.
func runCarbonB2(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	var hookCalls atomic.Int32
	SetRegistrationRecordedHook(func(context.Context) { hookCalls.Add(1) })
	t.Cleanup(func() { SetRegistrationRecordedHook(nil) })
	for _, refusal := range carbonRefusals() {
		for _, call := range refusal.calls {
			name := refusal.name + "/" + call.name
			t.Run(name, func(t *testing.T) {
				userID := prefix + strings.ReplaceAll(name, "/", "-")
				ctx, db := setup(t, userID)
				owner := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), userID+"-owner")
				carbonSignUp(t, owner, false)
				carbonSignUp(t, ctx, refusal.withDefaultSpaces)
				if refusal.withDefaultSpaces && !hasAllDefaultSpaces(carbonUser(t, ctx, db, userID).Data) {
					t.Fatal("fixture: the user must have both default Spaces")
				}
				refusal.prepare(t, ctx, db, owner)
				before := carbonRawUser(t, ctx, db, userID)

				writes := carbonWrites(t, db)
				// Positive control: the fixture wrote through this log, so an empty log below is a real zero.
				if len(writes.written()) == 0 {
					t.Fatal("write log recorded none of the fixture's writes: it is not connected")
				}
				writes.reset()
				hookCalls.Store(0)
				req := carbonRequest(userID)
				req.Names = person.NameFields{FirstName: "New", LastName: "Name"}
				req.IanaTimezone = "Europe/Dublin"
				req.AgeGroup = "adult" // a refused init writes no age group either (#401)
				if err := call.run(ctx, req); err != nil {
					t.Fatalf("refused init must succeed without Spaces, as before: %v", err)
				}
				written := writes.written()
				t.Logf("refused init %s: %d document write(s)", name, len(written))
				if len(written) != 0 {
					t.Errorf("refused init wrote %d record(s), want none: %v", len(written), written)
				}
				if n := hookCalls.Load(); n != 0 {
					t.Errorf("refused init called the registration hook %d time(s)", n)
				}
				if after := carbonRawUser(t, ctx, db, userID); fmt.Sprint(before) != fmt.Sprint(after) {
					t.Errorf("refused init changed the user record:\nbefore %v\nafter  %v", before, after)
				}
			})
		}
	}
	runCarbonPersonalAnomalies(t, prefix, setup, &hookCalls)
}

func carbonUser(t *testing.T, ctx context.Context, db dal.DB, userID string) dbo4userus.UserEntry {
	t.Helper()
	user, err := dal4userus.GetUserByID(ctx, db, userID)
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func TestCarbonB2RefusedInitWritesNothing(t *testing.T) {
	runCarbonB2(t, "b2-", carbonMemorySetup)
}

// ---- R3/R4: a personal-Space anomaly only stops default Spaces (issues #390, #399) ----------------

// runCarbonPersonalAnomalies: an active account with more than one personal brief (R3) or a personal
// brief whose ownership does not verify (R4) gets no default Space on any init, with or without a family
// Space, and the rest of the init proceeds as for any active account: the user record gets the names and
// timezone, and an init with an app writes its registration marker and outbox row and calls the hook.
// Every path writes the same kinds of documents and never a Space.
func runCarbonPersonalAnomalies(t *testing.T, prefix string, setup ensureDefaultSpacesSetup, hookCalls *atomic.Int32) {
	type anomaly struct {
		name string
		// family: the user already has a family Space.
		family bool
		// ownPersonal: the user also has an own personal Space before the anomaly is added.
		ownPersonal bool
		link        func(*testing.T, facade.ContextWithUser, dal.DB, facade.ContextWithUser)
		// kind is the anomaly the warning names.
		kind string
	}
	anomalies := []anomaly{
		{"duplicate_personal_no_family", false, true, carbonLinkSecondPersonal, "multiple_personal_briefs"},
		{"duplicate_personal_with_family", true, true, carbonLinkSecondPersonal, "multiple_personal_briefs"},
		{"unowned_personal_no_family", false, false, carbonLinkUnownedPersonal, "personal_space_ownership_refused"},
		{"unowned_personal_with_family", true, false, carbonLinkUnownedPersonal, "personal_space_ownership_refused"},
	}
	for _, a := range anomalies {
		for _, call := range carbonInitCalls {
			name := "anomaly/" + a.name + "/" + call.name
			t.Run(name, func(t *testing.T) {
				userID := prefix + strings.ReplaceAll(name, "/", "-")
				ctx, db := setup(t, userID)
				owner := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), userID+"-owner")
				carbonSignUp(t, owner, false)
				carbonSignUp(t, ctx, false)
				var types []coretypes.SpaceType
				if a.family {
					types = append(types, coretypes.SpaceTypeFamily)
				}
				if a.ownPersonal {
					types = append(types, coretypes.SpaceTypePersonal)
				}
				for _, spaceType := range types {
					if _, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: spaceType}); err != nil {
						t.Fatal(err)
					}
				}
				a.link(t, ctx, db, owner)
				before := carbonRawUser(t, ctx, db, userID)
				spacesBefore, err := userSpaceRecords(ctx, db, userID)
				if err != nil {
					t.Fatal(err)
				}

				writes := carbonWrites(t, db)
				if len(writes.written()) == 0 {
					t.Fatal("write log recorded none of the fixture's writes: it is not connected")
				}
				writes.reset()
				hookCalls.Store(0)
				req := carbonRequest(userID)
				req.Names = person.NameFields{FirstName: "New", LastName: "Name"}
				req.IanaTimezone = "Europe/Dublin"
				logs := carbonCaptureLogs()
				if err = call.run(ctx, req); err != nil {
					t.Fatalf("init of an active account with a personal-Space anomaly must succeed: %v", err)
				}
				carbonCheckAnomalyLog(t, logs(), userID, a.kind, carbonUser(t, ctx, db, userID).Data)

				written := writes.written()
				t.Logf("anomaly init %s: %d document write(s): %v", name, len(written), written)
				withApp := !strings.HasPrefix(call.name, "no_app")
				want := []string{"user"}
				if withApp {
					want = []string{"marker", "outbox", "user"}
				}
				var kinds []string
				for _, key := range written {
					switch {
					case key == "users/"+userID:
						kinds = append(kinds, "user")
					case strings.Contains(key, "user_app_registration_markers/"):
						kinds = append(kinds, "marker")
					case strings.Contains(key, "user_app_registration_outbox/"):
						kinds = append(kinds, "outbox")
					default:
						kinds = append(kinds, "unexpected:"+key)
					}
				}
				slices.Sort(kinds)
				if !slices.Equal(kinds, want) {
					t.Errorf("init wrote %v, want exactly %v and no Space", kinds, want)
				}
				wantHook := int32(0)
				if withApp {
					wantHook = 1
				}
				if n := hookCalls.Load(); n != wantHook {
					t.Errorf("registration hook calls = %d, want %d", n, wantHook)
				}
				after := carbonRawUser(t, ctx, db, userID)
				for _, field := range []string{"spaces", "spaceIDs"} {
					if fmt.Sprint(before[field]) != fmt.Sprint(after[field]) {
						t.Errorf("init changed %q of a user with a personal-Space anomaly", field)
					}
				}
				if err = checkInitData(carbonUser(t, ctx, db, userID).Data, req.Names, req.IanaTimezone); err != nil {
					t.Errorf("init data not applied: %v", err)
				}
				spacesAfter, err := userSpaceRecords(ctx, db, userID)
				if err != nil {
					t.Fatal(err)
				}
				if len(spacesAfter) != len(spacesBefore) {
					t.Errorf("init created %d Space(s) for a user with a personal-Space anomaly", len(spacesAfter)-len(spacesBefore))
				}
			})
		}
	}
}

// The write log sees every write the code under test can make, including a direct write on the
// context's Sneat DB reached through dal.As, which production DBs support.
func TestStrictUpdateDBLogsDirectWrites(t *testing.T) {
	ctx, db := carbonMemorySetup(t, "direct-writes")
	writes := carbonWrites(t, db)
	sneatDB, err := facade.GetSneatDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ws, ok := dal.As[dal.WriteSession](sneatDB)
	if !ok {
		t.Fatal("the context's Sneat DB has no direct write session")
	}
	key := func(id string) *record.Key { return record.NewKeyWithID("strict_direct_writes", id) }
	data := func() any { return &map[string]any{"v": 1} }
	rec := func(id string) record.Record { return record.NewRecordWithData(key(id), data()) }
	steps := []struct {
		name  string
		run   func() error
		wantN int
	}{
		{"Set", func() error { return ws.Set(ctx, rec("a")) }, 1},
		{"SetMulti", func() error { return ws.SetMulti(ctx, []record.Record{rec("b"), rec("c")}) }, 2},
		{"Insert", func() error { return ws.Insert(ctx, rec("d")) }, 1},
		{"InsertMulti", func() error { return ws.InsertMulti(ctx, []record.Record{rec("e"), rec("f")}) }, 2},
		{"Update", func() error { return ws.Update(ctx, key("a"), []update.Update{update.ByFieldName("v", 2)}) }, 1},
		{"UpdateRecord", func() error { return ws.UpdateRecord(ctx, rec("b"), []update.Update{update.ByFieldName("v", 2)}) }, 1},
		{"UpdateMulti", func() error {
			return ws.UpdateMulti(ctx, []*record.Key{key("c"), key("d")}, []update.Update{update.ByFieldName("v", 2)})
		}, 2},
		{"Delete", func() error { return ws.Delete(ctx, key("a")) }, 1},
		{"DeleteMulti", func() error { return ws.DeleteMulti(ctx, []*record.Key{key("b"), key("c")}) }, 2},
	}
	for _, step := range steps {
		writes.reset()
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if n := len(writes.written()); n != step.wantN {
			t.Errorf("%s: logged %d write(s), want %d", step.name, n, step.wantN)
		}
	}
	// A dotted field name is refused on the direct path too, before it is logged.
	writes.reset()
	dotted := []update.Update{dottedFieldName{}}
	for name, run := range map[string]func() error{
		"Update":       func() error { return ws.Update(ctx, key("d"), dotted) },
		"UpdateRecord": func() error { return ws.UpdateRecord(ctx, rec("d"), dotted) },
		"UpdateMulti":  func() error { return ws.UpdateMulti(ctx, []*record.Key{key("d")}, dotted) },
	} {
		if err := run(); err == nil {
			t.Errorf("direct %s accepted a dotted field name", name)
		}
	}
	if n := len(writes.written()); n != 0 {
		t.Errorf("refused updates logged %d write(s)", n)
	}
}

// A DB with no direct write session makes every direct write an error, never a silent pass.
func TestStrictUpdateDBWithoutWriteSessionFails(t *testing.T) {
	d := strictUpdateDB{DB: readOnlyDB{}, writes: new(writeLog)}
	k := record.NewKeyWithID("strict_direct_writes", "x")
	r := record.NewRecordWithData(k, &map[string]any{})
	ctx := context.Background()
	for name, err := range map[string]error{
		"Set":          d.Set(ctx, r),
		"SetMulti":     d.SetMulti(ctx, []record.Record{r}),
		"Insert":       d.Insert(ctx, r),
		"InsertMulti":  d.InsertMulti(ctx, []record.Record{r}),
		"Update":       d.Update(ctx, k, nil),
		"UpdateRecord": d.UpdateRecord(ctx, r, nil),
		"UpdateMulti":  d.UpdateMulti(ctx, []*record.Key{k}, nil),
		"Delete":       d.Delete(ctx, k),
		"DeleteMulti":  d.DeleteMulti(ctx, []*record.Key{k}),
	} {
		if err == nil {
			t.Errorf("%s on a DB without a write session succeeded", name)
		}
	}
	if n := len(d.writes.written()); n != 0 {
		t.Errorf("failed direct writes logged %d write(s)", n)
	}
}

// readOnlyDB is a dal.DB with no direct write session.
type readOnlyDB struct{ dal.DB }

// An unknown app is an error even for a refused account: input is validated before state.
func TestRefusedInitWithUnknownAppIsAnError(t *testing.T) {
	carbonAuth(t)
	userID := "b2-unknown-app"
	ctx, db := carbonMemorySetup(t, userID)
	carbonSignUp(t, ctx, false)
	carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("mergedIntoUserID", "survivor-user"))
	userInfo, _ := sneatauth.GetUserInfo(ctx, userID)
	err := dal4userus.RunUserWorker(ctx, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		params := CreateUserWorkerParams{UserWorkerParams: p}
		return CreateUserRecordsTxWorkerForApp(ctx, tx, userInfo, carbonRequest(userID), &params, true, "unknown-app")
	})
	if !errors.Is(err, ErrUnknownRegistrationApp) {
		t.Fatalf("err = %v, want ErrUnknownRegistrationApp", err)
	}
}

// ---- M3b: the resolver commits no Space for a non-active user (issue #390) ------------------------

// runCarbonM3Resolver: ResolvePersonalSpace for a non-active user with no personal brief refuses with
// the usual unavailable-account error and writes nothing. It used to commit a personal Space and only
// then refuse in the post-commit ownership check.
func runCarbonM3Resolver(t *testing.T, prefix string, setup ensureDefaultSpacesSetup) {
	carbonAuth(t)
	userID := prefix + "resolver"
	ctx, db := setup(t, userID)
	carbonSignUp(t, ctx, false)
	carbonRawUpdate(t, ctx, db, userID, update.ByFieldName("status", dbmodels.StatusArchived))
	writes := carbonWrites(t, db)
	if len(writes.written()) == 0 {
		t.Fatal("write log recorded none of the fixture's writes: it is not connected")
	}
	writes.reset()
	_, err := ResolvePersonalSpace(ctx, nil)
	if !errors.Is(err, facade.ErrUnauthorized) {
		t.Errorf("resolver err = %v, want the unavailable personal account error", err)
	}
	written := writes.written()
	t.Logf("refused resolver: %d document write(s)", len(written))
	if len(written) != 0 {
		t.Errorf("resolver refused a non-active user but wrote %d record(s): %v", len(written), written)
	}
	created, err := userSpaceRecords(ctx, db, userID)
	if err != nil {
		t.Fatalf("query the user's Spaces: %v", err)
	}
	if len(created) != 0 {
		t.Errorf("resolver left %d committed Space(s) for a non-active user", len(created))
	}
}

func TestCarbonM3ResolverCommitsSpaceForNonActiveUser(t *testing.T) {
	runCarbonM3Resolver(t, "m3-", carbonMemorySetup)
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
		if _, err := CreateUserRecordsForApp(ctx, req, true, "qnastage"); err != nil {
			t.Fatalf("init %d: %v", i, err)
		}
	}
	if raw := carbonRawUser(t, ctx, db, userID); raw["spaces"] != nil && len(raw["spaces"].(map[string]any)) != 0 {
		t.Errorf("qnastage init created Spaces: %v", raw["spaces"])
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
	logs := carbonCaptureLogs()
	carbonSignUp(t, ctx, true)
	lines := logs()
	for _, line := range lines {
		if strings.Contains(line, string(p.Space.ID)) {
			t.Errorf("log line carries the other user's personal Space ID %q: %s", p.Space.ID, line)
		}
	}
	carbonCheckAnomalyLog(t, lines, userID, "personal_space_ownership_refused", carbonUser(t, ctx, db, userID).Data)
}

// carbonCaptureLogs starts capturing log lines and returns a function that reports the lines logged
// since. Tests in this package run one at a time, so the shared sink sees only the test's own lines.
func carbonCaptureLogs() func() []string {
	carbonSinkOnce.Do(func() { logus.AddLogEntryHandler(carbonSink) })
	carbonSink.mu.Lock()
	carbonSink.lines = nil
	carbonSink.mu.Unlock()
	return func() []string {
		carbonSink.mu.Lock()
		defer carbonSink.mu.Unlock()
		return slices.Clone(carbonSink.lines)
	}
}

// carbonCheckAnomalyLog asserts that the init logged exactly one personal-Space anomaly warning, naming
// the user and the anomaly kind, and that no logged line carries a Space ID, a Space title or the user's
// email.
func carbonCheckAnomalyLog(t *testing.T, lines []string, userID, kind string, user *dbo4userus.UserDbo) {
	t.Helper()
	var anomalyLines []string
	for _, line := range lines {
		if strings.Contains(line, "anomaly=") {
			anomalyLines = append(anomalyLines, line)
		}
	}
	if len(anomalyLines) != 1 {
		t.Fatalf("anomaly warnings = %d, want exactly 1: %q", len(anomalyLines), anomalyLines)
	}
	line := anomalyLines[0]
	if want := "init creates no default Spaces: userID=" + userID + " anomaly=" + kind; line != want {
		t.Errorf("anomaly warning %q, want exactly %q", line, want)
	}
	// Raw error text from the ownership check must never reach the log either.
	secrets := []string{userID + "@example.test", "ownership is unavailable", "unauthorized"}
	for id, brief := range user.Spaces {
		secrets = append(secrets, id)
		if brief != nil && brief.Title != "" {
			secrets = append(secrets, brief.Title)
		}
	}
	for _, line := range lines {
		for _, secret := range secrets {
			if strings.Contains(line, secret) {
				t.Errorf("log line %q carries %q (a Space ID, a Space title, the email or raw error text)", line, secret)
			}
		}
	}
}

func TestCarbonMinor7RefusalLogHasNoSpaceID(t *testing.T) {
	runCarbonMinor7(t, "m7-", carbonMemorySetup)
}
