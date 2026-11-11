package facade4spaceus

import (
	"context"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
)

// SpaceDataCleanupParticipant refuses blind Space deletion while any native
// history lineage/resource/grant/tombstone anchor or system child creation
// receipt exists under spaces/{id}/ext/spaceus.
func SpaceDataCleanupParticipant() contract4spaceus.SpaceDataCleanupParticipant {
	return contract4spaceus.RefuseWhileDataExists(hasSpaceusExtensionData)
}

func hasSpaceusExtensionData(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.SpaceDataCleanupRequest,
) (bool, error) {
	parent := dbo4spaceus.NewSpaceModuleKey(request.SpaceID, const4spaceus.ExtensionID)
	ext := dalrecord.NewRecordWithData(parent, &map[string]any{})
	if err := tx.Get(ctx, ext); err != nil && !dalrecord.IsNotFound(err) {
		return false, err
	} else if err == nil && ext.Exists() {
		return true, nil
	}
	for _, collection := range []string{dbo4spaceus.HistoryLineagesCollection, "systemChildReceipts"} {
		query := dal.From(dal.NewCollectionRef(collection, "", parent)).NewQuery().Limit(1).SelectKeysOnly(reflect.String)
		records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
		if err != nil {
			return false, err
		}
		if len(records) > 0 {
			return true, nil
		}
	}
	return false, nil
}
