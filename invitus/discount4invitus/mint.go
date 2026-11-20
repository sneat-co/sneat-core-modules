package discount4invitus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// maxCodeIDAttempts bounds the retries after a discount code ID collision.
const maxCodeIDAttempts = 5

var errCodeIDTaken = errors.New("discount code ID taken")

func newDiscountInvite(uid, targetType string, targetIDs []string, now time.Time, remote func() dbmodels.RemoteClientInfo) dbo4invitus.InviteDbo {
	return dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type: dbo4invitus.InviteTypeMass, Channel: "link",
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: uid}},
		},
		FromUserID: uid,
		Status:     dbo4invitus.InviteStatusPending,
		TargetType: targetType,
		TargetIDs:  targetIDs,
		CreatedAt:  now,
		Created:    dbmodels.CreatedInfo{Client: remote()},
	}
}

func currentUserID(ctx facade.ContextWithUser) (string, error) {
	if user := ctx.User(); user != nil && user.GetUserID() != "" {
		return user.GetUserID(), nil
	}
	return "", fmt.Errorf("%w: user context is required", facade.ErrUnauthenticated)
}

// MintVoucher returns the signed-in person's voucher of productID for the
// current UTC month, creating it on the first call: limit 1, no PIN,
// spaceless, expiring at the end of the next UTC month. Minting again in the
// same month replays the same record, whatever its status: the caller
// inspects Status and DiscountClaim. Cost: 1 read, plus 1 write the first time.
func (s *Service) MintVoucher(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (facade4invitus.InviteEntry, error) {
	types, err := productTypes(productID)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	uid, err := currentUserID(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	month := VoucherMonth(now)
	id := s.VoucherID(productID, uid, month)
	invite := newDiscountInvite(uid, types.voucher, []string{uid, month}, now, remote)
	invite.Limit = 1
	invite.Expires = VoucherExpires(now)
	if err = invite.Validate(); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	var entry facade4invitus.InviteEntry
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry = facade4invitus.NewMassInviteEntry(id)
		if err := tx.Get(ctx, entry.Record); err == nil {
			if entry.Data.TargetType != types.voucher || entry.Data.FromUserID != uid || !slices.Equal(entry.Data.TargetIDs, invite.TargetIDs) {
				return facade4invitus.ErrReservedInviteConflict
			}
			return nil
		} else if !record.IsNotFound(err) {
			return err
		}
		entry = facade4invitus.NewMassInviteEntryWithDbo(id, &invite)
		return tx.Insert(ctx, entry.Record)
	})
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	return entry, nil
}

// CreateDiscountCode creates a new reusable public discount code of
// productID for the signed-in person, tagged with source (1-32 characters of
// [a-z0-9_-], for tracking only): a random 8-character ID, no limit, no PIN.
func (s *Service) CreateDiscountCode(ctx facade.ContextWithUser, productID, source string, remote func() dbmodels.RemoteClientInfo) (facade4invitus.InviteEntry, error) {
	types, err := productTypes(productID)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	if !dbo4invitus.DiscountSourcePattern.MatchString(source) {
		return facade4invitus.InviteEntry{}, validation.NewErrBadRequestFieldValue("source", "must be 1-32 characters of [a-z0-9_-]")
	}
	uid, err := currentUserID(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	invite := newDiscountInvite(uid, types.code, []string{uid, source}, s.now().UTC().Truncate(time.Microsecond), remote)
	if err = invite.Validate(); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	for range maxCodeIDAttempts {
		id, err := s.newCodeID()
		if err != nil {
			return facade4invitus.InviteEntry{}, err
		}
		entry := facade4invitus.NewMassInviteEntryWithDbo(id, &invite)
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			existing := facade4invitus.NewMassInviteEntry(id)
			if err := tx.Get(ctx, existing.Record); err == nil {
				return errCodeIDTaken
			} else if !record.IsNotFound(err) {
				return err
			}
			return tx.Insert(ctx, entry.Record)
		})
		if errors.Is(err, errCodeIDTaken) {
			continue
		}
		if err != nil {
			return facade4invitus.InviteEntry{}, err
		}
		return entry, nil
	}
	return facade4invitus.InviteEntry{}, ErrCodeIDExhausted
}

// RevokeDiscount revokes the signed-in person's voucher or discount code of
// productID. Only its creator may revoke it; a voucher that is used or held
// by a live checkout can not be revoked. Revoking again is a no-op.
func (s *Service) RevokeDiscount(ctx facade.ContextWithUser, productID, inviteID string) (facade4invitus.InviteEntry, error) {
	if _, err := productTypes(productID); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	uid, err := currentUserID(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	return s.revoke(ctx, productID, inviteID, uid, false)
}

// revoke revokes inviteID: asAdmin is the platform admin's revoke (no
// ownership check); otherwise ownerUID must be the invite's creator, and an
// empty ownerUID is refused (fail closed).
func (s *Service) revoke(ctx context.Context, productID, inviteID, ownerUID string, asAdmin bool) (facade4invitus.InviteEntry, error) {
	if !asAdmin && ownerUID == "" {
		return facade4invitus.InviteEntry{}, ErrNotDiscountOwner
	}
	types, err := productTypes(productID)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	if !dbo4invitus.IsDiscountInviteID(inviteID) {
		return facade4invitus.InviteEntry{}, ErrDiscountNotFound
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	var entry facade4invitus.InviteEntry
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry = facade4invitus.NewMassInviteEntry(inviteID) // fresh on every attempt
		if err := tx.Get(ctx, entry.Record); err != nil {
			if record.IsNotFound(err) {
				return ErrDiscountNotFound
			}
			return err
		}
		invite := entry.Data
		if invite.TargetType != types.voucher && invite.TargetType != types.code {
			return ErrWrongTargetType
		}
		if !asAdmin && invite.FromUserID != ownerUID {
			return ErrNotDiscountOwner
		}
		if invite.Status == dbo4invitus.InviteStatusRevoked {
			return nil
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		if invite.TargetType == types.voucher && (invite.Status == dbo4invitus.InviteStatusAccepted || invite.DiscountClaim.IsLive(now)) {
			return ErrDiscountInUse
		}
		invite.Status, invite.Revoked = dbo4invitus.InviteStatusRevoked, now
		return tx.Set(ctx, entry.Record)
	})
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	return entry, nil
}
