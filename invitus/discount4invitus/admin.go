package discount4invitus

import (
	"context"
	"reflect"
	"slices"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// The platform admin's reads and the one admin write of a product's
// discounts. They are in-process calls for a host that has already
// authorized the platform admin: nothing here checks who calls.

// MaxAdminListLimit caps the admin lists.
const MaxAdminListLimit = 200

// AdminDiscount is one voucher or discount code of a product.
type AdminDiscount struct {
	ID     string                `json:"id"`
	Invite dbo4invitus.InviteDbo `json:"invite"`
}

func checkAdminLimit(limit int) error {
	if limit < 1 || limit > MaxAdminListLimit {
		return ErrBadAdminLimit
	}
	return nil
}

// AdminListDiscounts returns the product's newest vouchers and discount
// codes, newest first: one query per target type on targetType ordered by
// createdAt descending (a composite index on invites: targetType ASC,
// createdAt DESC), at most limit rows of each, merged and cut to limit.
func (s *Service) AdminListDiscounts(ctx context.Context, productID string, limit int) ([]AdminDiscount, error) {
	types, err := productTypes(productID)
	if err != nil {
		return nil, err
	}
	if err = checkAdminLimit(limit); err != nil {
		return nil, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	var out []AdminDiscount
	for _, targetType := range []string{types.voucher, types.code} {
		q := dal.From(facade4invitus.NewInvitesRef()).NewQuery().
			WhereField("targetType", dal.Equal, targetType).
			OrderBy(dal.DescendingField("createdAt")).
			Limit(limit).
			SelectIntoRecord(func() record.Record {
				return record.NewRecordWithData(facade4invitus.NewInviteKeyWithoutID(), new(dbo4invitus.InviteDbo))
			})
		records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			out = append(out, AdminDiscount{ID: r.Key().ID.(string), Invite: *r.Data().(*dbo4invitus.InviteDbo)})
		}
	}
	slices.SortStableFunc(out, func(a, b AdminDiscount) int { return b.Invite.CreatedAt.Compare(a.Invite.CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// AdminCodeClaims returns up to limit claims of a discount code (D2c),
// newest reservation first.
func (s *Service) AdminCodeClaims(ctx context.Context, codeID string, limit int) ([]dbo4invitus.CodeClaim, error) {
	if !dbo4invitus.IsDiscountInviteID(codeID) {
		return nil, ErrDiscountNotFound
	}
	if err := checkAdminLimit(limit); err != nil {
		return nil, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	parent := facade4invitus.NewInviteKey(codeID)
	q := dal.From(dal.NewCollectionRef(dbo4invitus.CodeClaimsCollection, "", parent)).NewQuery().
		Limit(limit).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(record.NewIncompleteKey(dbo4invitus.CodeClaimsCollection, reflect.String, parent), new(dbo4invitus.CodeClaim))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
	if err != nil {
		return nil, err
	}
	out := make([]dbo4invitus.CodeClaim, len(records))
	for i, r := range records {
		out[i] = *r.Data().(*dbo4invitus.CodeClaim)
	}
	slices.SortStableFunc(out, func(a, b dbo4invitus.CodeClaim) int { return b.ReservedAt.Compare(a.ReservedAt) })
	return out, nil
}

// AdminRevokeDiscount revokes any voucher or discount code of productID, as
// the platform admin: no ownership check. A code is revoked even while
// claims are live (its live checkouts finish; no new claim is accepted); a
// voucher that is used or held by a live checkout can not be revoked.
// Revoking again is a no-op.
func (s *Service) AdminRevokeDiscount(ctx context.Context, productID, inviteID string) (facade4invitus.InviteEntry, error) {
	return s.revoke(ctx, productID, inviteID, "")
}

// AdminUserDiscount returns the person's product record (D3): their one
// discount claim and first purchase, zero when there is none.
func (s *Service) AdminUserDiscount(ctx context.Context, productID, userID string) (referral4invitus.Record, error) {
	if _, err := productTypes(productID); err != nil {
		return referral4invitus.Record{}, err
	}
	if userID == "" {
		return referral4invitus.Record{}, ErrClaimMismatch
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return referral4invitus.Record{}, err
	}
	var rec referral4invitus.Record
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		rec, err = s.store.ReadTx(ctx, tx, userID, productID)
		return err
	})
	return rec, err
}
