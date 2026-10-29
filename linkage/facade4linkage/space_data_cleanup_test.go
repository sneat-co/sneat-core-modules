package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func linkageCleanupRequest(spaceID coretypes.SpaceID) contract4spaceus.SpaceDataCleanupRequest {
	return contract4spaceus.SpaceDataCleanupRequest{SpaceID: spaceID, ModuleID: "linkage", ActorUserID: "u1"}
}

func applySpaceLink(t *testing.T, db dal.DB, action dto4linkage.SpaceLinkAction) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		record, err := loadSpaceLinkageRecord(ctx, tx, "s1")
		if err != nil {
			return err
		}
		return record.apply(ctx, tx, time.Now(), "u1", action, dbo4linkage.RelationshipRoleParent, dbo4linkage.RelationshipRoleChild, "s2")
	}))
}

func prepareLinkageCleanup(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) (cleanup contract4spaceus.SpaceDataCleanup, err error) {
	t.Helper()
	txErr := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if cleanup, err = SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(ctx, tx, linkageCleanupRequest(spaceID)); err != nil {
			return err
		}
		if cleanup.IsEmpty() {
			return cleanup.DeleteSpaceData(ctx, tx)
		}
		return nil
	})
	if err == nil {
		err = txErr
	}
	return cleanup, err
}

func linkageExists(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) bool {
	t.Helper()
	rec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(spaceID, "linkage"), new(dbo4linkage.WithRelatedAndIDs))
	err := db.Get(context.Background(), rec)
	if dalrecord.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return rec.Exists()
}

func TestSpaceLinkageCleanup(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()

	// No linkage record: empty, nothing to delete.
	cleanup, err := prepareLinkageCleanup(t, db, "s1")
	require.NoError(t, err)
	assert.True(t, cleanup.IsEmpty())

	// A live link to another Space refuses the deletion.
	applySpaceLink(t, db, dto4linkage.SpaceLinkActionAdd)
	cleanup, err = prepareLinkageCleanup(t, db, "s1")
	require.NoError(t, err)
	assert.False(t, cleanup.IsEmpty())
	assert.True(t, linkageExists(t, db, "s1"))

	// Once the link is removed, the leftover record is deleted with the Space.
	applySpaceLink(t, db, dto4linkage.SpaceLinkActionRemove)
	require.True(t, linkageExists(t, db, "s1"))
	cleanup, err = prepareLinkageCleanup(t, db, "s1")
	require.NoError(t, err)
	assert.True(t, cleanup.IsEmpty())
	assert.False(t, linkageExists(t, db, "s1"))
}

func TestSpaceLinkageCleanupIsEmptyWithStrayRelatedID(t *testing.T) {
	cleanup := spaceLinkageCleanup{record: spaceLinkageRecord{exists: true, data: &dbo4linkage.WithRelatedAndIDs{
		WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID, "s2:x"}},
	}}}
	assert.False(t, cleanup.IsEmpty())
}

type failingLinkageGetTx struct{ dal.ReadwriteTransaction }

var errLinkageRead = errors.New("read failed")

func (failingLinkageGetTx) Get(context.Context, dalrecord.Record) error { return errLinkageRead }

func TestSpaceLinkageCleanupReadError(t *testing.T) {
	_, err := SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(context.Background(), failingLinkageGetTx{}, linkageCleanupRequest("s1"))
	require.ErrorIs(t, err, errLinkageRead)
}
