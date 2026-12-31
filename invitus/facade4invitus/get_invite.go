package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// HideRoomCode is for every reader that loads an invite by an ID it was given.
// It answers for a room code (dbo4invitus.TargetTypeHextlersRoom) as
// if there were no such invite. A room code is short, and only its product
// limits wrong guesses, so no generic path may confirm that one exists.
func HideRoomCode(invite InviteEntry) error {
	if dbo4invitus.RoomCodeTargetProduct(invite.Data.TargetType) == "" {
		return nil
	}
	return dal.NewErrNotFoundByKey(invite.Key, nil)
}

// GetInviteByID returns an invitation record by ContactID. It never finds a
// room code: see HideRoomCode.
func GetInviteByID(ctx context.Context, getter dal.ReadSession, id string) (inviteDto *dbo4invitus.InviteDbo, inviteRecord dalrecord.Record, err error) {
	invite := NewInviteEntry(id)
	if err = getter.Get(ctx, invite.Record); err == nil {
		if err = HideRoomCode(invite); err != nil {
			return new(dbo4invitus.InviteDbo), dalrecord.NewRecordWithData(invite.Key, new(dbo4invitus.InviteDbo)), err
		}
	}
	return invite.Data, invite.Record, err
}

// GetPersonalInviteByID returns an invitation record by ContactID
func GetPersonalInviteByID(ctx context.Context, getter dal.ReadSession, id string) (invite InviteEntry, err error) {
	invite = NewInviteEntry(id)
	if err = getter.Get(ctx, invite.Record); err == nil {
		if err = HideRoomCode(invite); err != nil {
			invite = NewInviteEntry(id)
		}
	}
	return invite, err
}

func GetInviteByInlineQueryID(ctx context.Context, getter dal.ReadSession, inlineQueryID string) (invite InviteEntry, err error) {
	q := dal.From(dal.NewCollectionRef(InvitesCollection, "", invitesParentKey())).NewQuery().
		WhereField("inlineQueryID", dal.Equal, inlineQueryID).
		Limit(1).
		SelectIntoRecord(func() dalrecord.Record {
			return NewInviteEntryWithDbo("", new(dbo4invitus.InviteDbo)).Record
		})
	var records []dalrecord.Record
	if records, err = dal.ExecuteQueryAndReadAllToRecords(ctx, q, getter); err != nil {
		return
	}
	if len(records) == 0 {
		err = dalrecord.ErrRecordNotFound
		return
	}
	r := records[0]
	key := r.Key()
	invite = InviteEntry{
		WithID: dalrecord.WithID[string]{
			ID:     key.ID.(string),
			Key:    key,
			Record: r,
		},
		Data: r.Data().(*dbo4invitus.InviteDbo),
	}
	return
}
