package discount4invitus

import (
	"context"
	"slices"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// VoucherState is the state of a person's voucher of the current month.
type VoucherState string

const (
	VoucherNone    VoucherState = "none"    // not minted this month
	VoucherLeft    VoucherState = "left"    // minted, still usable
	VoucherUsed    VoucherState = "used"    // accepted, or held by a live checkout
	VoucherRevoked VoucherState = "revoked" // revoked, expired or otherwise unusable
)

// VoucherSummary is the current month's voucher.
type VoucherSummary struct {
	Month   string       `json:"month"`
	State   VoucherState `json:"state"`
	ID      string       `json:"id,omitempty"` // empty when State is none
	Expires time.Time    `json:"expires,omitempty"`
}

// DiscountCodeSummary is one of the person's discount codes.
type DiscountCodeSummary struct {
	ID            string                   `json:"id"`
	Source        string                   `json:"source"`
	Status        dbo4invitus.InviteStatus `json:"status"`
	ReservedCount int                      `json:"reservedCount"`
	AcceptedCount int                      `json:"acceptedCount"`
	CreatedAt     time.Time                `json:"createdAt"`
}

// AskStageDiscounts is what ListAskStageDiscounts returns.
type AskStageDiscounts struct {
	Voucher VoucherSummary        `json:"voucher"`
	Codes   []DiscountCodeSummary `json:"codes"`
}

// ListAskStageDiscounts returns userID's AskStage voucher of the current UTC
// month (1 read by its stable ID) and discount codes, newest first (1 query
// through facade4invitus.ListInvitesByTargetID, at most
// facade4invitus.MaxListInvitesByTargetIDLimit rows sharing userID).
func (s *Service) ListAskStageDiscounts(ctx context.Context, userID string) (AskStageDiscounts, error) {
	return s.listDiscounts(ctx, dbo4invitus.AskStageProductID, userID)
}

func (s *Service) listDiscounts(ctx context.Context, productID, userID string) (AskStageDiscounts, error) {
	types, err := productTypes(productID)
	if err != nil {
		return AskStageDiscounts{}, err
	}
	if userID == "" {
		return AskStageDiscounts{}, ErrClaimMismatch
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return AskStageDiscounts{}, err
	}
	now := s.now().UTC()
	out := AskStageDiscounts{Voucher: VoucherSummary{Month: VoucherMonth(now), State: VoucherNone}, Codes: []DiscountCodeSummary{}}
	id := s.VoucherID(productID, userID, out.Voucher.Month)
	voucher := facade4invitus.NewMassInviteEntry(id)
	if err = db.Get(ctx, voucher.Record); err != nil && !record.IsNotFound(err) {
		return AskStageDiscounts{}, err
	}
	if v := voucher.Data; err == nil && v.TargetType == types.voucher && v.FromUserID == userID {
		out.Voucher.ID, out.Voucher.Expires = id, v.Expires
		switch {
		case v.Status == dbo4invitus.InviteStatusAccepted || v.DiscountClaim.IsLive(now):
			out.Voucher.State = VoucherUsed
		case !dbo4invitus.IsPendingLikeInviteStatus(v.Status) || v.DiscountExpired(now):
			out.Voucher.State = VoucherRevoked // revoked, expired or otherwise unusable
		default:
			out.Voucher.State = VoucherLeft
		}
	}
	codes, err := facade4invitus.ListInvitesByTargetID(ctx, types.code, userID, facade4invitus.MaxListInvitesByTargetIDLimit)
	if err != nil {
		return AskStageDiscounts{}, err
	}
	for _, code := range codes {
		c := code.Data
		if c.FromUserID != userID || len(c.TargetIDs) != dbo4invitus.DiscountTargetIDsCount {
			continue
		}
		out.Codes = append(out.Codes, DiscountCodeSummary{
			ID: code.ID, Source: c.TargetIDs[1], Status: c.Status,
			ReservedCount: c.ReservedCount, AcceptedCount: c.AcceptedCount, CreatedAt: c.CreatedAt,
		})
	}
	slices.SortStableFunc(out.Codes, func(a, b DiscountCodeSummary) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}
