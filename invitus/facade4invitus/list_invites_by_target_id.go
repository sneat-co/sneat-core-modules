package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/strongo/validation"
)

// MaxListInvitesByTargetIDLimit caps ListInvitesByTargetID's limit.
const MaxListInvitesByTargetIDLimit = 100

// ListInvitesByTargetID returns up to limit invites whose TargetIDs contain
// targetID and whose TargetType is targetType, in any status.
//
// The query filters on `targetIDs array-contains targetID` ONLY, so Firestore
// serves it from its automatic single-field index and no composite index is
// needed; TargetType is checked in memory. Because of that, rows of other
// target types sharing targetID count against limit: fewer than limit rows
// does not prove there are no more matches.
func ListInvitesByTargetID(ctx context.Context, targetType, targetID string, limit int) ([]InviteEntry, error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return service.ListInvitesByTargetID(ctx, targetType, targetID, limit)
}

func (s *Service) ListInvitesByTargetID(ctx context.Context, targetType, targetID string, limit int) ([]InviteEntry, error) {
	if targetType == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("targetType")
	}
	if targetID == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("targetID")
	}
	if limit < 1 || limit > MaxListInvitesByTargetIDLimit {
		return nil, validation.NewErrBadRequestFieldValue("limit", "must be between 1 and 100")
	}
	if targetType == dbo4invitus.TargetTypeHextlersHostDays {
		return []InviteEntry{}, nil
	}
	q := dal.From(NewInvitesRef()).NewQuery().
		WhereInArrayField("targetIDs", targetID).
		Limit(limit).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(NewInviteKeyWithoutID(), new(dbo4invitus.InviteDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, s.db)
	if err != nil {
		return nil, err
	}
	invites := make([]InviteEntry, 0, len(records))
	for _, record := range records {
		id, data := record.Key().ID.(string), record.Data().(*dbo4invitus.InviteDbo)
		if isPrivateHostingInvite(id, data) || data.TargetType != targetType {
			continue
		}
		invites = append(invites, NewInviteEntryWithDbo(id, data))
	}
	return invites, nil
}
