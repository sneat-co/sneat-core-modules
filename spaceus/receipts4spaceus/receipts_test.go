package receipts4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const (
	spaceID = coretypes.SpaceID("family1")
	id1     = "123e4567-e89b-12d3-a456-426614174000"
	id1Up   = "123E4567-E89B-12D3-A456-426614174000"
	id2     = "123e4567-e89b-12d3-a456-426614174001"
)

func newDB(t *testing.T, userIDs ...string) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	dbo := new(dbo4spaceus.SpaceDbo)
	dbo.Type, dbo.Status, dbo.UserIDs = coretypes.SpaceTypeFamily, dbmodels.StatusActive, userIDs
	dbo.CreatedAt, dbo.CreatedBy = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "u1"
	dbo.IncreaseVersion(dbo.CreatedAt, "u1")
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dbo4spaceus.NewSpaceEntryWithDbo(spaceID, dbo).Record)
	}))
	return db
}

// try runs one attempt of a change; applied is nil if the change was made.
func try(db dal.DB, userID string, change Change, resultIDs ...string) (applied *Applied, err error) {
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return db, nil })
	err = dal4spaceus.RunSpaceWorkerWithUserContext(facade.NewContextWithUserID(ctx, userID), spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) (err error) {
			var pending *Pending
			if pending, applied, err = Begin(ctx, tx, params, change); err != nil || applied != nil {
				return err
			}
			return pending.Save(ctx, tx, resultIDs...)
		})
	return
}

func addMilk(requestID string) Change {
	return Change{ExtID: "listus", Tool: "list_items_add", RequestID: requestID, Content: map[string]string{"title": "milk"}}
}

func TestRepeatReturnsTheFirstResult(t *testing.T) {
	db := newDB(t, "u1", "u2")
	before := time.Now()
	applied, err := try(db, "u1", addMilk(id1), "i2", "i1")
	require.NoError(t, err)
	require.Nil(t, applied)

	for _, id := range []string{id1, id1Up} {
		applied, err = try(db, "u1", addMilk(id), "other")
		require.NoError(t, err)
		require.NotNil(t, applied)
		require.Equal(t, []string{"i2", "i1"}, applied.ResultIDs)
		require.WithinRange(t, applied.AppliedAt, before, time.Now())
	}

	t.Run("other content is refused", func(t *testing.T) {
		change := addMilk(id1)
		change.Content = map[string]string{"title": "bread"}
		applied, err := try(db, "u1", change)
		require.ErrorIs(t, err, ErrOtherContent)
		require.ErrorIs(t, err, facade.ErrConflict)
		require.Nil(t, applied)
	})
	t.Run("another person, tool, extension or ID is another change", func(t *testing.T) {
		otherTool, otherExt := addMilk(id1), addMilk(id1)
		otherTool.Tool, otherExt.ExtID = "list_items_set_done", "assetus"
		for user, change := range map[string]Change{"u2": addMilk(id1), "u1": otherTool} {
			applied, err := try(db, user, change)
			require.NoError(t, err)
			require.Nil(t, applied)
		}
		for _, change := range []Change{otherExt, addMilk(id2)} {
			applied, err := try(db, "u1", change)
			require.NoError(t, err)
			require.Nil(t, applied)
		}
	})
}

func TestARequestMayLeaveOutTheID(t *testing.T) {
	require.NoError(t, WithRequestID{}.ValidateRequestID())
	require.NoError(t, WithRequestID{RequestID: id1}.ValidateRequestID())
	require.Error(t, WithRequestID{RequestID: "milk"}.ValidateRequestID())
}

func TestTheStoredReceiptHoldsNoContent(t *testing.T) {
	db := newDB(t, "u1")
	_, err := try(db, "u1", addMilk(id1))
	require.NoError(t, err)
	stored := new(ReceiptDbo)
	key := record.NewKeyWithParentAndID(dbo4spaceus.NewSpaceModuleKey(spaceID, "listus"), Collection,
		hash("u1", connection, "list_items_add", id1))
	require.NoError(t, db.Get(context.Background(), record.NewRecordWithData(key, stored)))
	require.Equal(t, KeepFor, stored.ExpireAt.Sub(stored.CreatedAt))
	require.Equal(t, "u1", stored.UserID)
	require.Equal(t, "list_items_add", stored.Tool)
	require.Equal(t, []string{}, stored.ResultIDs)
	require.Len(t, stored.ContentHash, 64)
}

func TestARemovedMemberLearnsNothing(t *testing.T) {
	db := newDB(t, "u1", "u2")
	_, err := try(db, "u1", addMilk(id1), "i1")
	require.NoError(t, err)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	space.Data.UserIDs = []string{"u2"}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, space.Record)
	}))
	other := addMilk(id1)
	other.Content = "other"
	for _, change := range []Change{addMilk(id1), other, addMilk(id2)} { // repeated, contradicting and new
		applied, err := try(db, "u1", change)
		require.Nil(t, applied)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		require.NotErrorIs(t, err, facade.ErrConflict)
	}
}

func TestWithoutARequestIDNothingIsReadOrSaved(t *testing.T) {
	pending, applied, err := Begin(context.Background(), nil, nil, addMilk(""))
	require.NoError(t, err)
	require.Nil(t, applied)
	require.NoError(t, pending.Save(context.Background(), nil, "i1"))
}

func TestAFailedChangeLeavesNoReceipt(t *testing.T) {
	db := newDB(t, "u1")
	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return db, nil }), "u1")
	failure := errors.New("failed later")
	err := dal4spaceus.RunSpaceWorkerWithUserContext(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			pending, _, err := Begin(ctx, tx, params, addMilk(id1))
			require.NoError(t, err)
			require.NoError(t, pending.Save(ctx, tx, "i1"))
			return failure
		})
	require.ErrorIs(t, err, failure)
	applied, err := try(db, "u1", addMilk(id1), "i1")
	require.NoError(t, err)
	require.Nil(t, applied)
}

func TestBeginRefusesBadInput(t *testing.T) {
	db := newDB(t, "u1")
	for name, change := range map[string]Change{
		"not a UUID":   addMilk("milk-1"),
		"other form":   addMilk("{" + id1 + "}"),
		"no tool":      {ExtID: "listus", RequestID: id1},
		"no extension": {Tool: "list_items_add", RequestID: id1},
		"content":      {ExtID: "listus", Tool: "list_items_add", RequestID: id1, Content: func() {}},
	} {
		t.Run(name, func(t *testing.T) {
			applied, err := try(db, "u1", change)
			require.Error(t, err)
			require.Nil(t, applied)
		})
	}
}

type failingTx struct {
	dal.ReadwriteTransaction
	err error
}

func (tx failingTx) Get(context.Context, record.Record) error { return tx.err }
func (tx failingTx) Insert(context.Context, record.Record, ...dal.InsertOption) error {
	return tx.err
}

func TestStorageErrorsAreReported(t *testing.T) {
	db := newDB(t, "u1")
	failure := errors.New("storage is down")
	ctx := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return db, nil }), "u1")
	err := dal4spaceus.RunSpaceWorkerWithUserContext(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			failing := failingTx{ReadwriteTransaction: tx, err: failure}
			_, _, err := Begin(ctx, failing, params, addMilk(id1))
			require.ErrorIs(t, err, failure)
			pending, _, err := Begin(ctx, tx, params, addMilk(id1))
			require.NoError(t, err)
			require.ErrorIs(t, pending.Save(ctx, failing), failure)
			pending.dbo.UserID = ""
			require.ErrorContains(t, pending.Save(ctx, tx), "userID")
			return nil
		})
	require.NoError(t, err)
}

func TestReceiptValidate(t *testing.T) {
	now := time.Now()
	valid := ReceiptDbo{UserID: "u", Tool: "t", ContentHash: "h", CreatedAt: now, ExpireAt: now.Add(KeepFor)}
	require.NoError(t, valid.Validate())
	noTime, expired := valid, valid
	noTime.CreatedAt, expired.ExpireAt = time.Time{}, now
	require.ErrorContains(t, noTime.Validate(), "createdAt")
	require.ErrorContains(t, expired.Validate(), "expireAt")
}
