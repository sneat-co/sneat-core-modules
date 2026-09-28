package facade4invitus

import (
	"context"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

func GetPendingInviteForTarget(ctx context.Context, userID, spaceID, targetType, targetID string) (invite InviteEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return invite, err
	}
	return service.GetPendingInviteForTarget(ctx, userID, spaceID, targetType, targetID)
}

func (s *Service) GetPendingInviteForTarget(ctx context.Context, userID, spaceID, targetType, targetID string) (invite InviteEntry, err error) {
	invitesCollection := dal.NewRootCollectionRef("invites", "i")
	var q = dal.From(invitesCollection).NewQuery().
		WhereField("fromUserID", dal.Equal, userID).
		WhereField("spaceID", dal.Equal, spaceID).
		WhereField("targetType", dal.Equal, targetType).
		WhereInArrayField("targetIDs", targetID).
		WhereField("status", dal.Equal, string(dbo4invitus.InviteStatusPending)).
		Limit(1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithIncompleteKey(InvitesCollection, reflect.String, new(dbo4invitus.InviteDbo))
		})
	var records []dalrecord.Record
	records, err = dal.ExecuteQueryAndReadAllToRecords(ctx, q, s.db)
	if len(records) == 1 {
		record := records[0]
		invite.ID = record.Key().ID.(string)
		invite = NewInviteEntryWithDbo(invite.ID, record.Data().(*dbo4invitus.InviteDbo))
	}
	return
}
