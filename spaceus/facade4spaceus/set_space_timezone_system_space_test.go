package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// tzWriteCountingDB counts every write made inside a read-write transaction;
// SetSpaceTimezone writes only transactionally.
type tzWriteCountingDB struct {
	dal.DB
	writes int
}

func (c *tzWriteCountingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &tzWriteCountingTx{ReadwriteTransaction: tx, db: c})
	}, options...)
}

type tzWriteCountingTx struct {
	dal.ReadwriteTransaction
	db *tzWriteCountingDB
}

func (t *tzWriteCountingTx) Set(ctx context.Context, r dalrecord.Record) error {
	t.db.writes++
	return t.ReadwriteTransaction.Set(ctx, r)
}

func (t *tzWriteCountingTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.SetMulti(ctx, records)
}

func (t *tzWriteCountingTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (t *tzWriteCountingTx) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (t *tzWriteCountingTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func (t *tzWriteCountingTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes++
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t *tzWriteCountingTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (t *tzWriteCountingTx) UpdateRecord(ctx context.Context, r dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (t *tzWriteCountingTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	t.db.writes++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

const (
	tzSpaceID  = coretypes.SpaceID("s_tz")
	tzMember   = "tz_member"
	tzOutsider = "tz_outsider"
)

// newTimezoneFixture provisions a Space of spaceType directly in the store,
// with tzMember as its only member and no timezone.
func newTimezoneFixture(t *testing.T, spaceType coretypes.SpaceType) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	now := time.Now()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = spaceType
	dbo.Title = "Timezone space"
	dbo.Status = dbmodels.StatusActive
	dbo.UserIDs = []string{tzMember}
	dbo.CreatedBy = tzMember
	dbo.CreatedAt = now
	dbo.UpdatedBy = tzMember
	dbo.UpdatedAt = now
	dbo.Version = 1
	space := dbo4spaceus.NewSpaceEntryWithDbo(tzSpaceID, dbo)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, space.Record)
	}))
	return db
}

func storedTimezone(t *testing.T, db dal.DB) *dbmodels.Timezone {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(tzSpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	return space.Data.Timezone
}

func setTimezoneAs(t *testing.T, db dal.DB, userID string) (*tzWriteCountingDB, error) {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	counting := &tzWriteCountingDB{DB: db}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), counting), userID)
	_, err = SetSpaceTimezone(ctx, tzSpaceID, loc)
	return counting, err
}

// Issue sneat-co/sneat-core-modules#412: SetSpaceTimezone (reached from the
// anybot timezone command) let a signed-in NON-member set the timezone of a
// system Space.
func TestSetSpaceTimezone_SystemSpaceNonMemberIsRefusedWithoutWrites(t *testing.T) {
	db := newTimezoneFixture(t, coretypes.SpaceTypeSystem)

	counting, err := setTimezoneAs(t, db, tzOutsider)

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Zero(t, counting.writes)
	require.Nil(t, storedTimezone(t, db), "the system Space must be unchanged")
}

func TestSetSpaceTimezone_SystemSpaceMemberIsAllowed(t *testing.T) {
	db := newTimezoneFixture(t, coretypes.SpaceTypeSystem)

	counting, err := setTimezoneAs(t, db, tzMember)

	require.NoError(t, err)
	require.NotZero(t, counting.writes)
	require.Equal(t, "Europe/Paris", storedTimezone(t, db).Iana)
}

func TestSetSpaceTimezone_FamilySpaceUnchanged(t *testing.T) {
	db := newTimezoneFixture(t, coretypes.SpaceTypeFamily)

	counting, err := setTimezoneAs(t, db, tzOutsider)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Zero(t, counting.writes)
	require.Nil(t, storedTimezone(t, db))

	counting, err = setTimezoneAs(t, db, tzMember)
	require.NoError(t, err)
	require.NotZero(t, counting.writes)
	require.Equal(t, "Europe/Paris", storedTimezone(t, db).Iana)
}

var errAbortAttempt = errors.New("attempt aborted at commit")

// evictBeforeRetryDB runs every read-write transaction twice, like a store
// whose first commit is aborted by a conflict: attempt 1 runs and is rolled
// back, evict runs, then attempt 2 runs for real.
type evictBeforeRetryDB struct {
	dal.DB
	evict func()
}

func (d *evictBeforeRetryDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	_ = d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := f(ctx, tx); err != nil {
			return err
		}
		return errAbortAttempt
	}, options...)
	d.evict()
	return d.DB.RunReadwriteTransaction(ctx, f, options...)
}

// evictMemberBeforeRetry wraps db so that, between attempt 1 and attempt 2 of
// every read-write transaction, the Space's only member is replaced.
func evictMemberBeforeRetry(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) *evictBeforeRetryDB {
	t.Helper()
	return &evictBeforeRetryDB{DB: db, evict: func() {
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("userIDs", []string{"someone_else"})})
		}))
	}}
}

// Carbon review F5.1 on sneat-co/sneat-core-modules#413: a member evicted
// between attempts is refused on attempt 2, and must not get back the Space
// attempt 1 loaded and mutated but never committed.
func TestSetSpaceTimezone_RetryAfterEvictionReturnsZeroSpace(t *testing.T) {
	retrying := evictMemberBeforeRetry(t, newTimezoneFixture(t, coretypes.SpaceTypeSystem), tzSpaceID)
	loc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), retrying), tzMember)

	space, err := SetSpaceTimezone(ctx, tzSpaceID, loc)

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Equal(t, dbo4spaceus.SpaceEntry{}, space, "a refused call must not return attempt 1's Space")
}
