package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// HideRoomCode is for every reader that loads an invite by itself. It returns
// a not-found error for a room code (dbo4invitus.TargetTypeHextlersRoom). A
// room code is short, and only its product limits wrong guesses, so no generic
// path may confirm that one exists. The text of a real not-found error depends
// on the database, so the reader must answer both with its own fixed text, or
// read through GetPersonalInviteByID, which makes them equal.
func HideRoomCode(invite InviteEntry) error {
	if dbo4invitus.RoomCodeTargetProduct(invite.Data.TargetType) == "" {
		return nil
	}
	return dal.NewErrNotFoundByKey(invite.Key, nil)
}

// GetInviteByID is GetPersonalInviteByID for callers that want the parts.
func GetInviteByID(ctx context.Context, getter dal.ReadSession, id string) (inviteDto *dbo4invitus.InviteDbo, inviteRecord dalrecord.Record, err error) {
	invite, err := GetPersonalInviteByID(ctx, getter, id)
	return invite.Data, invite.Record, err
}

// GetPersonalInviteByID reads an invite of any type. A room code and a missing
// invite give the same error text and the same empty record, whatever the
// database says about the missing one: see HideRoomCode.
func GetPersonalInviteByID(ctx context.Context, getter dal.ReadSession, id string) (invite InviteEntry, err error) {
	invite = NewInviteEntry(id)
	if err = getter.Get(ctx, invite.Record); err == nil {
		err = HideRoomCode(invite)
	}
	if dalrecord.IsNotFound(err) {
		return noInvite(id)
	}
	return invite, HideCode(err, id)
}

// noInvite is the answer for an invite that the caller may not know about.
func noInvite(id string) (InviteEntry, error) {
	invite := NewInviteEntry(id)
	err := HideCode(dal.NewErrNotFoundByKey(invite.Key, nil), id)
	invite.Record.SetError(err)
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
	found := InviteEntry{
		WithID: dalrecord.WithID[string]{
			ID:     key.ID.(string),
			Key:    key,
			Record: r,
		},
		Data: r.Data().(*dbo4invitus.InviteDbo),
	}
	if HideRoomCode(found) != nil {
		return invite, dalrecord.ErrRecordNotFound
	}
	return found, nil
}
