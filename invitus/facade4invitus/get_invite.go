package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// GetInviteByID returns an invitation record by ContactID
func GetInviteByID(ctx context.Context, getter dal.ReadSession, id string) (inviteDto *dbo4invitus.InviteDbo, inviteRecord dalrecord.Record, err error) {
	invite, err := GetPersonalInviteByID(ctx, getter, id)
	return invite.Data, invite.Record, err
}

// GetPersonalInviteByID returns an invitation record by ContactID
func GetPersonalInviteByID(ctx context.Context, getter dal.ReadSession, id string) (invite InviteEntry, err error) {
	if hasPrivateHostingInvitePrefix(id) {
		return InviteEntry{}, dalrecord.ErrRecordNotFound
	}
	invite = NewInviteEntry(id)
	if err = getter.Get(ctx, invite.Record); isPrivateHostingInvite(id, invite.Data) {
		return InviteEntry{}, dalrecord.ErrRecordNotFound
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
	id, data := key.ID.(string), r.Data().(*dbo4invitus.InviteDbo)
	if isPrivateHostingInvite(id, data) {
		return InviteEntry{}, dalrecord.ErrRecordNotFound
	}
	invite = InviteEntry{
		WithID: dalrecord.WithID[string]{
			ID:     id,
			Key:    key,
			Record: r,
		},
		Data: data,
	}
	return
}
