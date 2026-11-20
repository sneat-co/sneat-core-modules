package discount4invitus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// AskStage free-show codes (storage F1, approved 2026-11-20). The platform
// admin creates them; the product (AskStage) claims one inside its own
// transaction, where it also writes the grant and the first purchase. As
// with the admin readers, nothing here checks who calls: the host authorizes
// the admin, and the product checks the claimant against the target.

// FreeShowsLife is how long a free-show code can be claimed.
const FreeShowsLife = 60 * 24 * time.Hour

// Refusals of a free-show code. Each wraps facade.ErrBadRequest or
// facade.ErrForbidden.
var (
	ErrFreeShowsNotFound = fmt.Errorf("%w: no such free-show code", facade.ErrBadRequest)
	ErrFreeShowsClaimed  = fmt.Errorf("%w: this free-show code is already claimed", facade.ErrForbidden)
	ErrFreeShowsClosed   = fmt.Errorf("%w: this free-show code is revoked or expired", facade.ErrForbidden)
	ErrBadFreeShows      = fmt.Errorf("%w: a free-show code grants 1 to 5 shows at a band 0 to 5 to an email or a channel", facade.ErrBadRequest)
)

// newFreeShowsID returns a random 10-character free-show code ID (50 bits).
func (s *Service) newFreeShowsID() (string, error) {
	var b [7]byte
	if _, err := io.ReadFull(s.random, b[:]); err != nil {
		return "", fmt.Errorf("failed to generate a free-show code: %w", err)
	}
	return idEncoding.EncodeToString(b[:])[:dbo4invitus.FreeShowsIDLength], nil
}

// CreateFreeShows creates a free-show code of productID by adminUserID:
// units shows (1..5) at band ("0".."5") for target, claimable for
// FreeShowsLife.
func (s *Service) CreateFreeShows(ctx context.Context, productID, adminUserID string, target dbo4invitus.FreeShowsTarget, units int, band string, remote func() dbmodels.RemoteClientInfo) (facade4invitus.InviteEntry, error) {
	if _, err := productTypes(productID); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	if adminUserID == "" {
		return facade4invitus.InviteEntry{}, ErrClaimMismatch
	}
	if _, ok := dbo4invitus.ParseFreeShowsTarget(target.String()); !ok || units < 1 || units > dbo4invitus.MaxGrantUnits || !dbo4invitus.IsGrantBand(band) {
		return facade4invitus.InviteEntry{}, ErrBadFreeShows
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	invite := newDiscountInvite(adminUserID, dbo4invitus.TargetTypeAskStageFreeShows, []string{adminUserID, target.String()}, now, remote)
	invite.Limit, invite.Expires, invite.GrantUnits, invite.GrantBand = 1, now.Add(FreeShowsLife), units, band
	if err := invite.Validate(); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	for range maxCodeIDAttempts {
		id, err := s.newFreeShowsID()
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

// AdminListFreeShows returns the newest limit free-show codes (targetType,
// createdAt DESC: the invites index of AdminListDiscounts).
func (s *Service) AdminListFreeShows(ctx context.Context, productID string, limit int) ([]facade4invitus.InviteEntry, error) {
	if _, err := productTypes(productID); err != nil {
		return nil, err
	}
	if err := checkAdminLimit(limit); err != nil {
		return nil, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	q := dal.From(facade4invitus.NewInvitesRef()).NewQuery().
		WhereField("targetType", dal.Equal, dbo4invitus.TargetTypeAskStageFreeShows).
		OrderBy(dal.DescendingField("createdAt")).
		Limit(limit).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(facade4invitus.NewInviteKeyWithoutID(), new(dbo4invitus.InviteDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
	if err != nil {
		return nil, err
	}
	out := make([]facade4invitus.InviteEntry, len(records))
	for i, r := range records {
		out[i] = facade4invitus.NewInviteEntryWithDbo(r.Key().ID.(string), r.Data().(*dbo4invitus.InviteDbo))
	}
	return out, nil
}

// ReadFreeShowsTx reads a claimable free-show code in the caller's
// transaction: it exists, is a free-show code, is pending and not expired.
func (s *Service) ReadFreeShowsTx(ctx context.Context, tx dal.ReadSession, id string) (facade4invitus.InviteEntry, error) {
	if !dbo4invitus.IsFreeShowsID(id) {
		return facade4invitus.InviteEntry{}, ErrFreeShowsNotFound
	}
	entry := facade4invitus.NewMassInviteEntry(id)
	if err := tx.Get(ctx, entry.Record); err != nil {
		if record.IsNotFound(err) {
			return facade4invitus.InviteEntry{}, ErrFreeShowsNotFound
		}
		return facade4invitus.InviteEntry{}, err
	}
	invite := entry.Data
	if invite.TargetType != dbo4invitus.TargetTypeAskStageFreeShows {
		return facade4invitus.InviteEntry{}, ErrFreeShowsNotFound
	}
	// A stored code that breaks its own rules (no target, a bad status) is
	// never claimable: callers can then trust TargetIDs[1] to parse.
	if err := invite.Validate(); err != nil {
		return facade4invitus.InviteEntry{}, fmt.Errorf("invitus: stored free-show code %s is invalid: %w", id, err) // a server fault
	}
	switch {
	case invite.Status == dbo4invitus.InviteStatusAccepted:
		return facade4invitus.InviteEntry{}, ErrFreeShowsClaimed
	case invite.Status != dbo4invitus.InviteStatusPending || !s.now().Before(invite.Expires):
		return facade4invitus.InviteEntry{}, ErrFreeShowsClosed
	}
	return entry, nil
}

// AcceptFreeShowsTx records the one claim of a code ReadFreeShowsTx read in
// the same transaction: accepted by userID at at.
func (s *Service) AcceptFreeShowsTx(ctx context.Context, tx dal.ReadwriteTransaction, entry facade4invitus.InviteEntry, userID string, at time.Time) error {
	if userID == "" || entry.Record == nil || entry.Data == nil || entry.Data.TargetType != dbo4invitus.TargetTypeAskStageFreeShows {
		return ErrClaimMismatch
	}
	switch entry.Data.Status {
	case dbo4invitus.InviteStatusPending:
		if !at.Before(entry.Data.Expires) {
			return ErrFreeShowsClosed
		}
	case dbo4invitus.InviteStatusAccepted:
		return ErrFreeShowsClaimed
	default:
		return ErrFreeShowsClosed
	}
	accepted := *entry.Data // validate a copy: a refused claim changes nothing
	accepted.Status, accepted.Claimed = dbo4invitus.InviteStatusAccepted, at.UTC().Truncate(time.Microsecond)
	accepted.AcceptedByUserIDs, accepted.AcceptedCount = []string{userID}, 1
	if err := accepted.Validate(); err != nil {
		return err
	}
	*entry.Data = accepted
	return tx.Set(ctx, entry.Record)
}

// AdminRevokeFreeShows revokes an unclaimed free-show code. A claimed one
// can not be revoked (its grant is the Space's); revoking again is a no-op.
func (s *Service) AdminRevokeFreeShows(ctx context.Context, productID, id string) error {
	if _, err := productTypes(productID); err != nil {
		return err
	}
	if !dbo4invitus.IsFreeShowsID(id) {
		return ErrFreeShowsNotFound
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := facade4invitus.NewMassInviteEntry(id)
		if err := tx.Get(ctx, entry.Record); err != nil {
			if record.IsNotFound(err) {
				return ErrFreeShowsNotFound
			}
			return err
		}
		invite := entry.Data
		switch {
		case invite.TargetType != dbo4invitus.TargetTypeAskStageFreeShows:
			return ErrFreeShowsNotFound
		case invite.Status == dbo4invitus.InviteStatusRevoked:
			return nil
		case invite.Status == dbo4invitus.InviteStatusAccepted:
			return ErrFreeShowsClaimed
		}
		invite.Status, invite.Revoked = dbo4invitus.InviteStatusRevoked, s.now().UTC().Truncate(time.Microsecond)
		if err := invite.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, entry.Record)
	})
}
