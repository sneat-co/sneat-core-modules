// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
)

// SpaceDataCleanupParticipant refuses a Space deletion while the Space has an
// SSO configuration (spaces/{id}/ext/sso). Global ext/sso domain and host
// routes point at a configured Space, so they must be released through SSO
// itself first; Core never deletes them blindly.
func SpaceDataCleanupParticipant() contract4spaceus.SpaceDataCleanupParticipant {
	return contract4spaceus.RefuseWhileDataExists(hasSpaceSSOConfig)
}

func hasSpaceSSOConfig(ctx context.Context, tx dal.ReadwriteTransaction, request contract4spaceus.SpaceDataCleanupRequest) (bool, error) {
	rec := record.NewRecordWithData(configKey(string(request.SpaceID)), &map[string]any{})
	if err := tx.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return rec.Exists(), nil
}
