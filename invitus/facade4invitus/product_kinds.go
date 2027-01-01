package facade4invitus

import (
	"context"
	"slices"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ProductKinds are the target types of one product. Through them the product
// reaches its own invites, also those without a PIN, which every generic
// function hides. It works in process only. Any other invite, also one of
// another product, is not found here. Room codes have roomcode4invitus, and their
// length is refused here.
//
// An invite that is stored with a PIN needs it, whatever the rule for new ones
// says (dbo4invitus.CodeRuleOf).
type ProductKinds []string

// Get reads an invite for the product itself, for example inside a transaction.
// It does not check the PIN and has no limit, so a code that a person typed or
// opened goes through Open first.
func (k ProductKinds) Get(ctx context.Context, getter dal.ReadSession, id string) (InviteEntry, error) {
	if !dbo4invitus.IsMassInviteCode(id) {
		return noInvite(id)
	}
	invite := NewInviteEntry(id)
	if err := getter.Get(ctx, invite.Record); err != nil && !dalrecord.IsNotFound(err) {
		return invite, HideCode(err, id)
	} else if err != nil || !slices.Contains(k, invite.Data.TargetType) {
		return noInvite(id)
	}
	return invite, nil
}

// Open is OpenInvite for the product's own invites. An invite without a PIN is
// opened with an empty one.
func (k ProductKinds) Open(ctx context.Context, getter dal.ReadSession, id, pin string) (InviteEntry, error) {
	return openInvite(ctx, getter, k.Get, id, pin, func(dbo4invitus.InviteDbo) bool { return true })
}

// Claim is ClaimInvite for the product's own invites.
func (k ProductKinds) Claim(ctx facade.ContextWithUser, r ClaimInviteRequest) (invite InviteEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return invite, err
	}
	return service.claimInvite(ctx, k.Get, r)
}

// SetStatus is SetInviteStatus for the product's own invites.
func (k ProductKinds) SetStatus(ctx context.Context, id string, currentStatus, newStatus dbo4invitus.InviteStatus) (invite InviteEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return invite, err
	}
	return service.setInviteStatus(ctx, k.Get, id, currentStatus, newStatus)
}

// List is ListInvitesByTargetID for the product's own invites.
func (k ProductKinds) List(ctx context.Context, targetType, targetID string, limit int) ([]InviteEntry, error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return service.listInvitesByTargetID(ctx, targetType, targetID, limit, func(invite InviteEntry) bool {
		return slices.Contains(k, invite.Data.TargetType) && HideRoomCode(invite) == nil
	})
}
