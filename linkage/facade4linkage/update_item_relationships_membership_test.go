package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// countingDB wraps a real dal.DB and records every key read and every write
// issued through a transaction, so a test can prove that a refused request
// touched nothing but the Space record.
type countingDB struct {
	dal.DB
	reads  []string
	writes int
}

func (c *countingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &countingTx{ReadwriteTransaction: tx, db: c})
	}, options...)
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
		return tx.InsertMulti(ctx, []dalrecord.Record{space.Record, newItem("source"), newItem("target")})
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

func runMembershipRequest(db dal.DB, userID string, request dto4linkage.UpdateItemRequest) (*countingDB, error) {
	counting := &countingDB{DB: db}
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), counting), userID)
	_, err := UpdateItemRelationships(ctx, request)
	return counting, err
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
	require.True(t, errors.Is(err, facade.ErrUnauthorized), "want a 403-class error, got: %v", err)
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
	}
	var answers []string
	for _, tc := range cases {
		counting, err := runMembershipRequest(db, membershipOutsider, tc.request)
		require.Error(t, err, tc.name)
		require.True(t, errors.Is(err, facade.ErrUnauthorized), "%s: want a 403-class error, got: %v", tc.name, err)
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

	require.Error(t, err)
	require.Empty(t, counting.reads)
	require.Zero(t, counting.writes)
}

// The membership check must hold for every ordinary Space type, not only for
// family Spaces: a check skipped for team or club Spaces would otherwise go
// unnoticed.
func TestUpdateItemRelationships_MembershipAppliesToEverySpaceType(t *testing.T) {
	for _, spaceType := range []coretypes.SpaceType{
		coretypes.SpaceTypeFamily, coretypes.SpaceTypeTeam, coretypes.SpaceTypeClub,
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
