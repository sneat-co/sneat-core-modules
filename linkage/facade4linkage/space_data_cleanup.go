package facade4linkage

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
)

// SpaceDataCleanupParticipant cleans the Space's linkage record
// (spaces/{id}/ext/linkage). Space links are mirrored on both endpoints, so a
// record that still holds any relationship means another Space points at this
// one: the deletion is refused until those links are removed. A record with
// no relationships left is deleted with the Space.
func SpaceDataCleanupParticipant() contract4spaceus.SpaceDataCleanupParticipant {
	return spaceLinkageCleanupParticipant{}
}

type spaceLinkageCleanupParticipant struct{}

func (spaceLinkageCleanupParticipant) PrepareSpaceDataCleanup(ctx context.Context, tx dal.ReadwriteTransaction, request contract4spaceus.SpaceDataCleanupRequest) (contract4spaceus.SpaceDataCleanup, error) {
	linkage, err := loadSpaceLinkageRecord(ctx, tx, request.SpaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to load Space Linkage record: %w", err)
	}
	return spaceLinkageCleanup{record: linkage}, nil
}

type spaceLinkageCleanup struct {
	record spaceLinkageRecord
}

func (c spaceLinkageCleanup) IsEmpty() bool {
	if !c.record.exists {
		return true
	}
	if len(c.record.data.Related) > 0 {
		return false
	}
	for _, id := range c.record.data.RelatedIDs {
		if id != dbo4linkage.NoRelatedID && id != dbo4linkage.AnyRelatedID {
			return false
		}
	}
	return true
}

func (c spaceLinkageCleanup) DeleteSpaceData(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if !c.record.exists {
		return nil
	}
	return tx.Delete(ctx, c.record.record.Key())
}
