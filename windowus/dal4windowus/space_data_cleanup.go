package dal4windowus

import (
	"context"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
)

// SpaceDataCleanupParticipant refuses a Space deletion while any window,
// grant or subject record exists under spaces/{id}/ext/windows. Window grants
// carry authority that must be revoked through windowus itself, so Core never
// deletes them blindly.
func SpaceDataCleanupParticipant() contract4spaceus.SpaceDataCleanupParticipant {
	return contract4spaceus.RefuseWhileDataExists(hasSpaceWindowData)
}

func hasSpaceWindowData(ctx context.Context, tx dal.ReadwriteTransaction, request contract4spaceus.SpaceDataCleanupRequest) (bool, error) {
	parent := dbo4spaceus.NewSpaceModuleKey(request.SpaceID, const4windowus.ExtensionID)
	ext := dalrecord.NewRecordWithData(parent, &map[string]any{})
	if err := tx.Get(ctx, ext); err != nil && !dalrecord.IsNotFound(err) {
		return false, err
	} else if err == nil && ext.Exists() {
		return true, nil
	}
	for _, collection := range []string{const4windowus.WindowsCollection, const4windowus.GrantsCollection, const4windowus.SubjectsCollection} {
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
