package facade4auth

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

// TestInitExistingUserWithInitDataLinksDefaultSpaces runs against the real in-memory database and the
// real CreateSpaceTxWorker. An existing user with no Spaces whose init request carries names or a
// timezone the user lacks used to be saved with a partial TxUpdateUser that dropped the Space briefs.
// Repeated inits must link exactly one family and one personal Space and must not write orphan Space
// records. The database refuses update lists Firestore refuses (see strictUpdateDB); the Firestore
// emulator roundtrip in init_user_firestore_integration_test.go proves the same cases on Firestore.
func TestInitExistingUserWithInitDataLinksDefaultSpaces(t *testing.T) {
	for _, tc := range []struct {
		name     string
		names    person.NameFields
		timezone string
	}{
		{name: "names_and_timezone", names: person.NameFields{FirstName: "Test", LastName: "Person"}, timezone: "Europe/Dublin"},
		{name: "names_only", names: person.NameFields{FirstName: "Test"}},
		{name: "timezone_only", timezone: "Europe/Dublin"},
		{name: "neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureCtx, memoryDB, _ := personalResolverFixture(t)
			userID := fixtureCtx.User().GetUserID()
			db := strictUpdateDB{DB: memoryDB}
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, db), userID)
			sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: userID, ProviderID: "firebase", Email: "orphan@example.test",
				}, EmailVerified: true}, nil
			}
			request := dto4auth.DataToCreateUser{
				AuthAccount: appuser.AccountKey{Provider: "password", ID: "orphan@example.test"},
				Email:       "orphan@example.test", EmailIsVerified: true,
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			}
			// Sign-up without default Spaces leaves an existing user with zero Spaces.
			if _, err := CreateUserRecords(ctx, request, false); err != nil {
				t.Fatalf("sign-up: %v", err)
			}
			request.Names, request.IanaTimezone = tc.names, tc.timezone
			for i := 0; i < 3; i++ {
				if _, err := CreateUserRecords(ctx, request, true); err != nil {
					t.Fatalf("init %d: %v", i, err)
				}
				if i == 0 {
					// After the first init, which also creates the Spaces: later inits rewrite the names
					// alone and would hide a names or timezone update lost beside the Space updates.
					first, err := dal4userus.GetUserByID(ctx, db, userID)
					if err != nil {
						t.Fatal(err)
					}
					if err = checkInitData(first.Data, tc.names, tc.timezone); err != nil {
						t.Fatalf("after the first init: %v", err)
					}
				}
			}
			user, err := dal4userus.GetUserByID(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			if err = user.Data.Validate(); err != nil {
				t.Fatalf("user record after repeated init: %v", err)
			}
			family := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)
			personal := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
			if len(family) != 1 || len(personal) != 1 || len(user.Data.SpaceIDs) != 2 {
				t.Fatalf("linked spaces: family=%d personal=%d spaceIDs=%v, want 1, 1 and 2 IDs", len(family), len(personal), user.Data.SpaceIDs)
			}
			spaces, err := dal.ExecuteQueryAndReadAllToRecords(ctx,
				dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).NewQuery().
					SelectIntoRecord(func() record.Record {
						return record.NewRecordWithIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, new(dbo4spaceus.SpaceDbo))
					}), db)
			if err != nil {
				t.Fatal(err)
			}
			if len(spaces) != 2 {
				t.Fatalf("space records = %d, want 2 (no orphans)", len(spaces))
			}
			for _, space := range spaces {
				if _, linked := user.Data.Spaces[fmt.Sprint(space.Key().ID)]; !linked {
					t.Errorf("orphan space record %v is not linked to the user", space.Key())
				}
			}
		})
	}
}

// checkInitData reports whether the user holds the names and timezone an init request carried.
func checkInitData(user *dbo4userus.UserDbo, names person.NameFields, timezone string) error {
	if timezone != "" && (user.Timezone == nil || user.Timezone.Iana != timezone) {
		return fmt.Errorf("timezone = %+v, want %q", user.Timezone, timezone)
	}
	if !names.IsEmpty() && (user.Names == nil || user.Names.FirstName != names.FirstName || user.Names.LastName != names.LastName) {
		return fmt.Errorf("names = %+v, want %+v", user.Names, names)
	}
	return nil
}

// strictUpdateDB makes the memory DB refuse what Firestore refuses in one update: a field name with a "."
// (dalgo2firestore wants a FieldPath) and a field path that repeats, or is a prefix of, another one.
// With writes set it also records the key of every write: those made in a read-write transaction and
// those made directly on the DB. Production DBs (ProtectSneatDB, dal's validated write DB) implement
// dal.WriteSession though dal.DB does not declare it, so strictUpdateDB wraps it too: a direct write
// reached by a type assertion or dal.As is logged, not stripped.
type strictUpdateDB struct {
	dal.DB
	writes *writeLog
}

var _ dal.WriteSession = strictUpdateDB{}

func (d strictUpdateDB) writeSession() (dal.WriteSession, error) {
	if ws, ok := dal.As[dal.WriteSession](d.DB); ok {
		return ws, nil
	}
	return nil, fmt.Errorf("%T has no direct write session", d.DB)
}

func (d strictUpdateDB) Set(ctx context.Context, r record.Record) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(r.Key())
	return ws.Set(ctx, r)
}

func (d strictUpdateDB) SetMulti(ctx context.Context, records []record.Record) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(recordKeys(records)...)
	return ws.SetMulti(ctx, records)
}

func (d strictUpdateDB) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(r.Key())
	return ws.Insert(ctx, r, opts...)
}

func (d strictUpdateDB) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(recordKeys(records)...)
	return ws.InsertMulti(ctx, records, opts...)
}

func (d strictUpdateDB) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	ws, err := d.writeSession()
	if err == nil {
		err = checkFirestoreUpdatePaths(updates)
	}
	if err != nil {
		return err
	}
	d.writes.add(key)
	return ws.Update(ctx, key, updates, preconditions...)
}

func (d strictUpdateDB) UpdateRecord(ctx context.Context, r record.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	ws, err := d.writeSession()
	if err == nil {
		err = checkFirestoreUpdatePaths(updates)
	}
	if err != nil {
		return err
	}
	d.writes.add(r.Key())
	return ws.UpdateRecord(ctx, r, updates, preconditions...)
}

func (d strictUpdateDB) UpdateMulti(ctx context.Context, keys []*record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	ws, err := d.writeSession()
	if err == nil {
		err = checkFirestoreUpdatePaths(updates)
	}
	if err != nil {
		return err
	}
	d.writes.add(keys...)
	return ws.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (d strictUpdateDB) Delete(ctx context.Context, key *record.Key) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(key)
	return ws.Delete(ctx, key)
}

func (d strictUpdateDB) DeleteMulti(ctx context.Context, keys []*record.Key) error {
	ws, err := d.writeSession()
	if err != nil {
		return err
	}
	d.writes.add(keys...)
	return ws.DeleteMulti(ctx, keys)
}

func (d strictUpdateDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return worker(c, strictUpdateTx{ReadwriteTransaction: tx, writes: d.writes})
	}, opts...)
}

// writeLog is the list of keys written through a strictUpdateDB. A nil log records nothing.
type writeLog struct {
	mu   sync.Mutex
	keys []string
}

func (l *writeLog) add(keys ...*record.Key) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		l.keys = append(l.keys, key.String())
	}
}

func (l *writeLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keys = nil
}

func (l *writeLog) written() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.keys)
}

func recordKeys(records []record.Record) []*record.Key {
	keys := make([]*record.Key, len(records))
	for i, r := range records {
		keys[i] = r.Key()
	}
	return keys
}

type strictUpdateTx struct {
	dal.ReadwriteTransaction
	writes *writeLog
}

func (tx strictUpdateTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFirestoreUpdatePaths(updates); err != nil {
		return err
	}
	tx.writes.add(key)
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (tx strictUpdateTx) UpdateRecord(ctx context.Context, r record.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFirestoreUpdatePaths(updates); err != nil {
		return err
	}
	tx.writes.add(r.Key())
	return tx.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (tx strictUpdateTx) UpdateMulti(ctx context.Context, keys []*record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFirestoreUpdatePaths(updates); err != nil {
		return err
	}
	tx.writes.add(keys...)
	return tx.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (tx strictUpdateTx) Set(ctx context.Context, r record.Record) error {
	tx.writes.add(r.Key())
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func (tx strictUpdateTx) SetMulti(ctx context.Context, records []record.Record) error {
	tx.writes.add(recordKeys(records)...)
	return tx.ReadwriteTransaction.SetMulti(ctx, records)
}

func (tx strictUpdateTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	tx.writes.add(r.Key())
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (tx strictUpdateTx) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	tx.writes.add(recordKeys(records)...)
	return tx.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (tx strictUpdateTx) Delete(ctx context.Context, key *record.Key) error {
	tx.writes.add(key)
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx strictUpdateTx) DeleteMulti(ctx context.Context, keys []*record.Key) error {
	tx.writes.add(keys...)
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func checkFirestoreUpdatePaths(updates []update.Update) error {
	paths := make([]string, 0, len(updates))
	for _, u := range updates {
		path := u.FieldName()
		if strings.Contains(path, ".") {
			return fmt.Errorf("field name %q has a '.', use a FieldPath", path)
		}
		if path == "" {
			path = strings.Join(u.FieldPath(), ".")
		}
		for _, other := range paths {
			if path == other || strings.HasPrefix(path, other+".") || strings.HasPrefix(other, path+".") {
				return fmt.Errorf("field path [%s] cannot be used in the same update as [%s]", path, other)
			}
		}
		paths = append(paths, path)
	}
	return nil
}

func TestCheckFirestoreUpdatePaths(t *testing.T) {
	ok := []update.Update{update.ByFieldName("names", 1), update.ByFieldPath([]string{"timezone", "iana"}, 2), update.ByFieldName("spaceIDs", 3)}
	if err := checkFirestoreUpdatePaths(ok); err != nil {
		t.Fatal(err)
	}
	for name, updates := range map[string][]update.Update{
		"duplicate": {update.ByFieldName("spaceIDs", 1), update.ByFieldName("spaceIDs", 2)},
		"prefix":    {update.ByFieldName("timezone", 1), update.ByFieldPath([]string{"timezone", "iana"}, 2)},
		"dotted":    {dottedFieldName{}},
	} {
		if err := checkFirestoreUpdatePaths(updates); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := (strictUpdateTx{}).Update(context.Background(), nil, []update.Update{dottedFieldName{}}); err == nil {
		t.Error("strictUpdateTx.Update accepted a dotted field name")
	}
}

// dottedFieldName is an update with a dotted plain field name, which update.ByFieldName no longer builds.
type dottedFieldName struct{ update.Update }

func (dottedFieldName) FieldName() string { return "timezone.iana" }

// failingInsertMultiDB fails every InsertMulti, the call dal.ApplyChanges stages inserts with.
type failingInsertMultiDB struct{ dal.DB }

func (d failingInsertMultiDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return worker(c, failingInsertMultiTx{ReadwriteTransaction: tx})
	}, opts...)
}

type failingInsertMultiTx struct{ dal.ReadwriteTransaction }

func (failingInsertMultiTx) InsertMulti(context.Context, []record.Record, ...dal.InsertOption) error {
	return errInsertMulti
}

var errInsertMulti = errors.New("insert multi refused by the test")

// A failure to apply the staged changes (the default Spaces) fails init.
func TestInitFailsWhenStagedChangesCannotBeApplied(t *testing.T) {
	carbonAuth(t)
	fixtureCtx, memoryDB, _ := personalResolverFixture(t)
	userID := fixtureCtx.User().GetUserID()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, failingInsertMultiDB{DB: memoryDB}), userID)
	_, err := CreateUserRecords(ctx, carbonRequest(userID), true)
	if !errors.Is(err, errInsertMulti) || !strings.Contains(err.Error(), "failed to apply changes") {
		t.Fatalf("err = %v, want the apply-changes failure", err)
	}
}

// The registration event needs the verified user ID.
func TestInitRefusesRegistrationWithoutUserID(t *testing.T) {
	user := dbo4userus.NewUserEntry("no-id")
	user.Record.SetError(record.ErrRecordNotFound) // a new user
	user.ID = ""
	params := CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: user}}
	userInfo := &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: "no-id", Email: "no-id@example.test"}}
	err := CreateUserRecordsTxWorkerForApp(context.Background(), nil, userInfo, carbonRequest("no-id"), &params, false, "")
	if err == nil || !strings.Contains(err.Error(), "no verified user ID") {
		t.Fatalf("err = %v, want the missing user ID error", err)
	}
}

func TestCreateUserRecordsForAppRejectsUnknownApp(t *testing.T) {
	if _, err := CreateUserRecordsForApp(nil, dto4auth.DataToCreateUser{}, false, "caller-chosen-label"); !errors.Is(err, ErrUnknownRegistrationApp) {
		t.Fatalf("err = %v, want ErrUnknownRegistrationApp", err)
	}
}
