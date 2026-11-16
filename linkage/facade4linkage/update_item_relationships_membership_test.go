package facade4linkage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

// countingDB wraps a real dal.DB and records every key read and every write,
// transactional or not (including the optional Select read surface and the
// DB-level WriteSession), so a test can prove that a refused request touched
// nothing but the Space record.
type countingDB struct {
	dal.DB
	reads  []string
	writes int
	txs    int // read-write transactions opened
	// beforeRetry, when set, makes the next read-write transaction behave
	// like a real conflict retry: attempt 1 runs and is rolled back, then
	// beforeRetry runs, then the SAME callback runs again as attempt 2.
	beforeRetry func()
	// retryReadsFrom is len(reads) when attempt 2 started.
	retryReadsFrom int
}

var errSimulatedConflict = errors.New("simulated transaction conflict")

func (c *countingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	c.txs++
	attempt := func() error {
		return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return f(ctx, &countingTx{ReadwriteTransaction: tx, db: c})
		}, options...)
	}
	if retry := c.beforeRetry; retry != nil {
		c.beforeRetry = nil
		_ = c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_ = f(ctx, &countingTx{ReadwriteTransaction: tx, db: c})
			return errSimulatedConflict // roll attempt 1 back, as a conflict would
		}, options...)
		retry()
		c.retryReadsFrom = len(c.reads)
	}
	return attempt()
}

func (c *countingDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, options ...dal.TransactionOption) error {
	return c.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, &countingROTx{ReadTransaction: tx, db: c})
	}, options...)
}

func (c *countingDB) Get(ctx context.Context, r dalrecord.Record) error {
	c.reads = append(c.reads, r.Key().String())
	return c.DB.Get(ctx, r)
}

func (c *countingDB) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		c.reads = append(c.reads, r.Key().String())
	}
	return c.DB.GetMulti(ctx, records)
}

func (c *countingDB) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	c.reads = append(c.reads, key.String())
	return c.DB.Exists(ctx, key)
}

func (c *countingDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	c.reads = append(c.reads, "query")
	return c.DB.ExecuteQueryToRecordsReader(ctx, q)
}

func (c *countingDB) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	c.reads = append(c.reads, "query")
	return c.DB.ExecuteQueryToRecordsetReader(ctx, q, options...)
}

func (c *countingDB) Select(ctx context.Context, q dal.Query) (dal.Reader, error) {
	c.reads = append(c.reads, "select")
	return c.DB.(interface {
		Select(context.Context, dal.Query) (dal.Reader, error)
	}).Select(ctx, q)
}

func (c *countingDB) ws() dal.WriteSession { return c.DB.(dal.WriteSession) }

func (c *countingDB) Set(ctx context.Context, r dalrecord.Record) error {
	c.writes++
	return c.ws().Set(ctx, r)
}

func (c *countingDB) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	c.writes += len(records)
	return c.ws().SetMulti(ctx, records)
}

func (c *countingDB) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	c.writes++
	return c.ws().Insert(ctx, r, opts...)
}

func (c *countingDB) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	c.writes += len(records)
	return c.ws().InsertMulti(ctx, records, opts...)
}

func (c *countingDB) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	c.writes++
	return c.ws().Update(ctx, key, updates, preconditions...)
}

func (c *countingDB) UpdateRecord(ctx context.Context, r dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	c.writes++
	return c.ws().UpdateRecord(ctx, r, updates, preconditions...)
}

func (c *countingDB) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	c.writes += len(keys)
	return c.ws().UpdateMulti(ctx, keys, updates, preconditions...)
}

func (c *countingDB) Delete(ctx context.Context, key *dalrecord.Key) error {
	c.writes++
	return c.ws().Delete(ctx, key)
}

func (c *countingDB) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	c.writes += len(keys)
	return c.ws().DeleteMulti(ctx, keys)
}

type countingROTx struct {
	dal.ReadTransaction
	db *countingDB
}

func (t *countingROTx) Get(ctx context.Context, r dalrecord.Record) error {
	t.db.reads = append(t.db.reads, r.Key().String())
	return t.ReadTransaction.Get(ctx, r)
}

func (t *countingROTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		t.db.reads = append(t.db.reads, r.Key().String())
	}
	return t.ReadTransaction.GetMulti(ctx, records)
}

func (t *countingROTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	t.db.reads = append(t.db.reads, key.String())
	return t.ReadTransaction.Exists(ctx, key)
}

func (t *countingROTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	t.db.reads = append(t.db.reads, "query")
	return t.ReadTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

func (t *countingROTx) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	t.db.reads = append(t.db.reads, "query")
	return t.ReadTransaction.ExecuteQueryToRecordsetReader(ctx, q, options...)
}

func (t *countingROTx) Select(ctx context.Context, q dal.Query) (dal.Reader, error) {
	t.db.reads = append(t.db.reads, "select")
	return t.ReadTransaction.(interface {
		Select(context.Context, dal.Query) (dal.Reader, error)
	}).Select(ctx, q)
}

type countingTx struct {
	dal.ReadwriteTransaction
	db *countingDB
}

func (t *countingTx) Get(ctx context.Context, r dalrecord.Record) error {
	t.db.reads = append(t.db.reads, r.Key().String())
	return t.ReadwriteTransaction.Get(ctx, r)
}

func (t *countingTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		t.db.reads = append(t.db.reads, r.Key().String())
	}
	return t.ReadwriteTransaction.GetMulti(ctx, records)
}

func (t *countingTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	t.db.reads = append(t.db.reads, key.String())
	return t.ReadwriteTransaction.Exists(ctx, key)
}

func (t *countingTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	t.db.reads = append(t.db.reads, "query")
	return t.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

func (t *countingTx) ExecuteQueryToRecordsetReader(ctx context.Context, q dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	t.db.reads = append(t.db.reads, "query")
	return t.ReadwriteTransaction.ExecuteQueryToRecordsetReader(ctx, q, options...)
}

func (t *countingTx) Select(ctx context.Context, q dal.Query) (dal.Reader, error) {
	t.db.reads = append(t.db.reads, "select")
	return t.ReadwriteTransaction.(interface {
		Select(context.Context, dal.Query) (dal.Reader, error)
	}).Select(ctx, q)
}

func (t *countingTx) Set(ctx context.Context, r dalrecord.Record) error {
	t.db.writes++
	return t.ReadwriteTransaction.Set(ctx, r)
}

func (t *countingTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.SetMulti(ctx, records)
}

func (t *countingTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes++
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t *countingTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	t.db.writes += len(records)
	return t.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (t *countingTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (t *countingTx) UpdateRecord(ctx context.Context, r dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes++
	return t.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (t *countingTx) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (t *countingTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	t.db.writes++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

func (t *countingTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	t.db.writes += len(keys)
	return t.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

// membershipProtected is a collection declared protected only by these tests,
// so a request touching it needs a relationship policy the context lacks.
var membershipProtected = coretypes.ModuleCollectionRef{ModuleID: "membership_protected", Collection: "items"}

const (
	membershipSpaceID  = coretypes.SpaceID("s_membership")
	membershipMemberID = "member_user"
	membershipOutsider = "outsider_user"
)

// newMembershipFixture stores a Space whose only member is membershipMemberID,
// plus a source and a target item in that Space with no relationships yet.
func newMembershipFixture(t *testing.T) dal.DB {
	t.Helper()
	return newMembershipFixtureOfType(t, coretypes.SpaceTypeFamily)
}

func newMembershipFixtureOfType(t *testing.T, spaceType coretypes.SpaceType) dal.DB {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, RegisterProtectedRelationshipCollection(membershipProtected))
	db := sneatcoretesting.NewMemoryDB()
	spaceDbo := &dbo4spaceus.SpaceDbo{}
	spaceDbo.Type = spaceType
	spaceDbo.Title = "Membership test space" // required for team and club Spaces
	spaceDbo.Status = dbmodels.StatusActive
	spaceDbo.UserIDs = []string{membershipMemberID}
	spaceDbo.CreatedBy = membershipMemberID
	spaceDbo.CreatedAt = time.Now()
	spaceDbo.UpdatedBy = membershipMemberID
	spaceDbo.UpdatedAt = time.Now()
	spaceDbo.Version = 1
	space := dbo4spaceus.NewSpaceEntryWithDbo(membershipSpaceID, spaceDbo)
	newItem := func(id string) dalrecord.Record {
		return dalrecord.NewRecordWithData(
			dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", id),
			&dbo4linkage.WithRelatedAndIDsAndUserID{
				WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
					WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
				},
			})
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		protectedItem := dalrecord.NewRecordWithData(
			dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, membershipProtected.ModuleID, membershipProtected.Collection, "source"),
			&dbo4linkage.WithRelatedAndIDsAndUserID{
				WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
					WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
				},
			})
		return tx.InsertMulti(ctx, []dalrecord.Record{space.Record, newItem("source"), newItem("target"), protectedItem})
	}))
	return db
}

func membershipRequest(spaceID coretypes.SpaceID, sourceID string) dto4linkage.UpdateItemRequest {
	return dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		ItemRef:      dbo4linkage.NewItemRefSameSpace("m1", "c1", sourceID),
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "target"),
					Add: &dbo4linkage.RolesCommand{
						RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
					},
				},
			},
		},
	}
}

// anonymousUser is a user context without a user ID; facade.NewUserContext
// refuses to build one, but a caller can still hand one in.
type anonymousUser struct{}

func (anonymousUser) GetUserID() string { return "" }

func runMembershipRequest(db dal.DB, userID string, request dto4linkage.UpdateItemRequest) (*countingDB, error) {
	counting, _, err := runMembershipRequestOn(&countingDB{DB: db}, userID, request)
	return counting, err
}

func runMembershipRequestOn(counting *countingDB, userID string, request dto4linkage.UpdateItemRequest) (*countingDB, dalrecord.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID], error) {
	var user facade.UserContext = anonymousUser{}
	if userID != "" {
		user = facade.NewUserContext(userID)
	}
	ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), counting), user)
	item, err := UpdateItemRelationships(ctx, request)
	return counting, item, err
}

func loadMembershipItem(t *testing.T, db dal.DB, id string) *dbo4linkage.WithRelatedAndIDsAndUserID {
	t.Helper()
	data := dbo4linkage.NewWithRelatedAndIDsAndUserID()
	rec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", id), data)
	require.NoError(t, db.Get(context.Background(), rec))
	return data
}

// Issue sneat-co/backstage#711: a user who is not a member of the Space must
// not be able to store a relationship on a record of that Space, and the
// refusal must happen before any record other than the Space is read.
func TestUpdateItemRelationships_NonMemberIsRefusedBeforeAnyRecordRead(t *testing.T) {
	db := newMembershipFixture(t)

	counting, err := runMembershipRequest(db, membershipOutsider, membershipRequest(membershipSpaceID, "source"))

	require.Error(t, err)
	require.True(t, errors.Is(err, facade.ErrUnauthorized), "want ErrUnauthorized (HTTP 401, parity with /v0/space/update_related), got: %v", err)
	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped, as from UpdateRelatedAndIDsOfSpaceItem")
	require.Zero(t, counting.writes, "a refused request must not write")
	require.Equal(t, []string{dbo4spaceus.NewSpaceKey(membershipSpaceID).String()}, counting.reads,
		"only the Space record may be read before the membership check")
	require.Empty(t, loadMembershipItem(t, db, "source").Related, "source must stay without relationships")
	require.Empty(t, loadMembershipItem(t, db, "target").Related, "target must stay without relationships")
}

// Issue sneat-co/sneat-core-modules#404: a non-member must get one fixed answer
// whether the record exists, is missing, or the Space itself does not exist.
func TestUpdateItemRelationships_NonMemberGetsIdenticalAnswerForExistingAndMissing(t *testing.T) {
	db := newMembershipFixture(t)
	cases := []struct {
		name    string
		request dto4linkage.UpdateItemRequest
	}{
		{name: "existing_record", request: membershipRequest(membershipSpaceID, "source")},
		{name: "missing_record", request: membershipRequest(membershipSpaceID, "no_such_record")},
		{name: "missing_space", request: membershipRequest("s_no_such_space", "source")},
		{name: "unknown_module_collection", request: func() dto4linkage.UpdateItemRequest {
			r := membershipRequest(membershipSpaceID, "source")
			r.ExtID, r.Collection = "no_such_module", "no_such_collection"
			return r
		}()},
		{name: "protected_collection_without_policy", request: func() dto4linkage.UpdateItemRequest {
			r := membershipRequest(membershipSpaceID, "source")
			r.ExtID, r.Collection = membershipProtected.ModuleID, membershipProtected.Collection
			return r
		}()},
	}
	var answers []string
	for _, tc := range cases {
		counting, err := runMembershipRequest(db, membershipOutsider, tc.request)
		require.Error(t, err, tc.name)
		require.True(t, errors.Is(err, facade.ErrUnauthorized), "%s: want ErrUnauthorized (HTTP 401), got: %v", tc.name, err)
		require.Zero(t, counting.writes, tc.name)
		require.Equal(t, []string{dbo4spaceus.NewSpaceKey(tc.request.SpaceID).String()}, counting.reads, tc.name)
		answers = append(answers, err.Error())
	}
	for i := 1; i < len(answers); i++ {
		require.Equal(t, answers[0], answers[i], "%s answer differs from %s", cases[i].name, cases[0].name)
	}
}

func TestUpdateItemRelationships_MemberStillStoresRelationship(t *testing.T) {
	db := newMembershipFixture(t)

	counting, err := runMembershipRequest(db, membershipMemberID, membershipRequest(membershipSpaceID, "source"))

	require.NoError(t, err)
	require.NotZero(t, counting.writes)
	// The Space is read first, before the source item.
	require.NotEmpty(t, counting.reads)
	require.Equal(t, dbo4spaceus.NewSpaceKey(membershipSpaceID).String(), counting.reads[0])
	sourceKey := dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", "source").String()
	targetKey := dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", "target").String()
	require.GreaterOrEqual(t, len(counting.reads), 3)
	require.Equal(t, []string{dbo4spaceus.NewSpaceKey(membershipSpaceID).String(), sourceKey, targetKey}, counting.reads[:3],
		"reads must go Space, then source, then target")
	source := loadMembershipItem(t, db, "source")
	require.NotNil(t, source.Related["m1"]["c1"]["target"], "source must now relate to target")
	target := loadMembershipItem(t, db, "target")
	require.NotNil(t, target.Related["m1"]["c1"]["source"], "target must now relate back to source")
}

func TestUpdateItemRelationships_InvalidSourceRefIsRejectedBeforeAnyRead(t *testing.T) {
	db := newMembershipFixture(t)
	request := membershipRequest(membershipSpaceID, "source")
	request.ExtID = ""

	counting, err := runMembershipRequest(db, membershipOutsider, request)

	require.True(t, validation.IsValidationError(err), "want a validation error (HTTP 400), got: %v", err)
	require.Empty(t, counting.reads)
	require.Zero(t, counting.writes)
}

// The membership check must hold for every ordinary Space type, not only for
// family Spaces: a check skipped for team or club Spaces would otherwise go
// unnoticed.
func TestUpdateItemRelationships_MembershipAppliesToEverySpaceType(t *testing.T) {
	for _, spaceType := range []coretypes.SpaceType{
		coretypes.SpaceTypeFamily, coretypes.SpaceTypeTeam, coretypes.SpaceTypeClub, coretypes.SpaceTypePersonal,
	} {
		t.Run(string(spaceType), func(t *testing.T) {
			db := newMembershipFixtureOfType(t, spaceType)

			counting, err := runMembershipRequest(db, membershipOutsider, membershipRequest(membershipSpaceID, "source"))
			require.True(t, errors.Is(err, facade.ErrUnauthorized), "non-member: want ErrUnauthorized, got: %v", err)
			require.Zero(t, counting.writes, "non-member must not write")
			require.Equal(t, []string{dbo4spaceus.NewSpaceKey(membershipSpaceID).String()}, counting.reads)
			require.Empty(t, loadMembershipItem(t, db, "source").Related)

			counting, err = runMembershipRequest(db, membershipMemberID, membershipRequest(membershipSpaceID, "source"))
			require.NoError(t, err, "member")
			require.NotZero(t, counting.writes)
			require.NotNil(t, loadMembershipItem(t, db, "source").Related["m1"]["c1"]["target"])
		})
	}
}

// B1: system Spaces admit any signed-in user in AuthorizeSpaceAccess, but this
// generic route has no owning extension to authorize each record, so it must
// require real membership there too, with the same answer as anywhere else.
func TestUpdateItemRelationships_SystemSpaceNonMemberIsRefused(t *testing.T) {
	db := newMembershipFixtureOfType(t, coretypes.SpaceTypeSystem)

	counting, err := runMembershipRequest(db, membershipOutsider, membershipRequest(membershipSpaceID, "source"))

	require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
	require.Zero(t, counting.writes)
	require.Equal(t, []string{dbo4spaceus.NewSpaceKey(membershipSpaceID).String()}, counting.reads)
	require.Empty(t, loadMembershipItem(t, db, "source").Related)

	_, familyErr := runMembershipRequest(newMembershipFixture(t), membershipOutsider, membershipRequest(membershipSpaceID, "source"))
	require.Equal(t, familyErr.Error(), err.Error(), "a system Space must answer a non-member exactly like any other Space")

	counting, err = runMembershipRequest(db, membershipMemberID, membershipRequest(membershipSpaceID, "source"))
	require.NoError(t, err, "a member of a system Space is still allowed")
	require.NotZero(t, counting.writes)
}

// B2: a caller without a user ID is refused before anything is read.
func TestUpdateItemRelationships_AnonymousCallerIsRefusedBeforeAnyRead(t *testing.T) {
	db := newMembershipFixture(t)

	counting, err := runMembershipRequest(db, "", membershipRequest(membershipSpaceID, "source"))

	require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
	require.Empty(t, counting.reads)
	require.Zero(t, counting.writes)
	require.Empty(t, loadMembershipItem(t, db, "source").Related)
}

// Issue sneat-co/sneat-core-modules#410: the generic update_related route on
// an UNPROTECTED collection let a signed-in non-member write records of a
// system Space; it now requires real membership, with the fixed refusal.
func TestUpdateRelatedAndIDsOfSpaceItem_SystemSpaceRequiresMembership(t *testing.T) {
	registerSystemRelatedFactory()
	db := newMembershipFixtureOfType(t, coretypes.SpaceTypeSystem)
	request := dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest:    dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: membershipSpaceID}, ID: "source"},
		ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: "m1", Collection: "c1"},
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{{
				ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "target"),
				Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
			}},
		},
	}
	run := func(userID string) (*countingDB, error) {
		counting := &countingDB{DB: db}
		ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), counting), facade.NewUserContext(userID))
		return counting, UpdateRelatedAndIDsOfSpaceItem(ctx, request)
	}

	counting, err := run(membershipOutsider)
	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Zero(t, counting.writes)
	sourceKey := dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", "source").String()
	require.NotContains(t, counting.reads, sourceKey, "the item must not be read for a non-member")
	require.Empty(t, loadMembershipItem(t, db, "source").Related)

	counting, err = run(membershipMemberID)
	require.NoError(t, err)
	require.NotZero(t, counting.writes)
	require.NotNil(t, loadMembershipItem(t, db, "source").Related["m1"]["c1"]["target"])
}

// systemRelatedItemDbo is an item of an unprotected collection with no
// owning-extension validation.
type systemRelatedItemDbo struct {
	dbo4linkage.WithRelatedAndIDs
}

func (v *systemRelatedItemDbo) Validate() error { return nil }

func (v *systemRelatedItemDbo) RelatedAndIDs() *dbo4linkage.WithRelatedAndIDs {
	return &v.WithRelatedAndIDs
}

var registerSystemRelatedFactory = sync.OnceFunc(func() {
	RegisterDboFactory("m1", "c1", NewDboFactory(
		func() SpaceItemDboWithRelatedAndIDs {
			return new(systemRelatedItemDbo)
		},
		func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
	))
})

// M3a: a REAL retry. One transaction call whose callback runs twice; the
// member is evicted between attempts. Attempt 2 must be refused, return a
// zero item (not attempt 1's loaded record), and read nothing but the Space.
func TestUpdateItemRelationships_RetryAfterEvictionReturnsZeroItem(t *testing.T) {
	db := newMembershipFixture(t)
	counting := &countingDB{DB: db}
	counting.beforeRetry = func() {
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4spaceus.NewSpaceKey(membershipSpaceID), []update.Update{update.ByFieldName("userIDs", []string{"someone_else"})})
		}))
	}

	_, item, err := runMembershipRequestOn(counting, membershipMemberID, membershipRequest(membershipSpaceID, "source"))

	require.True(t, errors.Is(err, facade.ErrUnauthorized), "attempt 2 must be refused, got: %v", err)
	require.Nil(t, item.Data, "a refused call must not return attempt 1's record")
	require.Nil(t, item.Record)
	sourceKey := dbo4spaceus.NewSpaceModuleItemKey(membershipSpaceID, "m1", "c1", "source").String()
	require.Contains(t, counting.reads[:counting.retryReadsFrom], sourceKey, "attempt 1 did load the source")
	require.Equal(t, []string{dbo4spaceus.NewSpaceKey(membershipSpaceID).String()}, counting.reads[counting.retryReadsFrom:],
		"attempt 2 reads only the Space")
	require.Empty(t, loadMembershipItem(t, db, "source").Related, "attempt 1 was rolled back")
}

// M3b: the facade itself, not only the HTTP handler, rejects a missing or
// malformed spaceID as a validation error before opening a transaction.
func TestUpdateItemRelationships_InvalidSpaceIDIsAValidationErrorBeforeAnyTransaction(t *testing.T) {
	for _, spaceID := range []coretypes.SpaceID{"", "bad-space"} {
		t.Run(string(spaceID), func(t *testing.T) {
			counting := &countingDB{DB: newMembershipFixture(t)}
			var err error
			require.NotPanics(t, func() {
				_, _, err = runMembershipRequestOn(counting, membershipMemberID, membershipRequest(spaceID, "source"))
			})
			require.True(t, validation.IsValidationError(err), "want a validation error, got: %v", err)
			require.Zero(t, counting.txs, "no transaction may be opened")
			require.Empty(t, counting.reads)
		})
	}
}

func TestUpdateItemRelationships_ForeignSpaceSourceIsRefusedBeforeAnyRead(t *testing.T) {
	db := newMembershipFixture(t)
	request := membershipRequest(membershipSpaceID, "source")
	request.ItemID = "source" + dbo4linkage.SpaceItemIDSeparator + "other_space"

	counting, err := runMembershipRequest(db, membershipMemberID, request)

	require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
	require.Empty(t, counting.reads)
	require.Zero(t, counting.writes)
}
