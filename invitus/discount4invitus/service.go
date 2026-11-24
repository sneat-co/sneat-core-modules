// Package discount4invitus implements first-purchase discounts on Invitus
// invites (QnAStage storage D1-D3, approved 2026-11-20):
//
//   - D1: a one-time gift voucher, a product-owned mass invite whose ID is
//     derived from (product, inviter, UTC month) and which keeps its one
//     claim on itself (InviteDbo.DiscountClaim);
//   - D2: a reusable public discount code, a product-owned mass invite with
//     counters (InviteDbo.ReservedCount, AcceptedCount) that only the
//     counting task (CountCodeClaims) writes: a checkout never writes it;
//   - D2c: one claim per payer of a code, ext/invitus/invites/{codeID}/claims/{payerUserID}
//     (dbo4invitus.CodeClaim), written by the checkout and counted later;
//   - D3: the person's one discount ever and first purchase, kept on the
//     referral record users/{uid}/ext/invitus/products/{productID}.
//
// The checkout API runs in the caller's read-write transaction, split into a
// read (ReadFirstDiscountTx) and writes (Reserve, Consume, Release,
// MarkFirstPurchase) because Firestore needs every read before any write.
package discount4invitus

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"io"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
)

// discountTypes are the voucher and code target types of a product.
type discountTypes struct{ voucher, code string }

// products maps each product taking part to its discount target types.
var products = map[string]discountTypes{
	dbo4invitus.QnAStageProductID: {voucher: dbo4invitus.TargetTypeQnAStageVoucher, code: dbo4invitus.TargetTypeQnAStageDiscountCode},
}

// Config is the host configuration of the discount service.
type Config struct {
	// IDKey is the secret for voucher IDs, at least
	// referral4invitus.MinIDKeyLength bytes.
	IDKey []byte
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Random is the entropy for discount code IDs; nil means crypto/rand.
	Random io.Reader
	// Store keeps the person's product record (D3); nil means
	// referral4invitus.NewStore().
	Store referral4invitus.Store
	// EnqueueCount enqueues the code counting task (CountCodeClaimsTask)
	// under an idempotency key, to run after delay; nil enqueues nothing.
	EnqueueCount EnqueueCodeCount
}

// Service mints, lists and claims first-purchase discounts.
type Service struct {
	idKey   []byte
	now     func() time.Time
	random  io.Reader
	store   referral4invitus.Store
	enqueue EnqueueCodeCount
}

// NewService validates cfg and fills its defaults.
func NewService(cfg Config) (*Service, error) {
	if len(cfg.IDKey) < referral4invitus.MinIDKeyLength {
		return nil, fmt.Errorf("discount ID key must be at least %d bytes", referral4invitus.MinIDKeyLength)
	}
	s := &Service{idKey: bytes.Clone(cfg.IDKey), now: cfg.Now, random: cfg.Random, store: cfg.Store, enqueue: cfg.EnqueueCount}
	if s.now == nil {
		s.now = time.Now
	}
	if s.random == nil {
		s.random = rand.Reader
	}
	if s.store == nil {
		s.store = referral4invitus.NewStore()
	}
	return s, nil
}

func productTypes(productID string) (discountTypes, error) {
	types, ok := products[productID]
	if !ok {
		return discountTypes{}, ErrUnknownProduct
	}
	return types, nil
}

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding) // [A-Z2-7], a subset of [A-Z2-9]

// VoucherID is the stable voucher ID of (productID, inviterUserID, month):
// the first 10 base32 characters of an HMAC-SHA256 over the length-prefixed
// fields, so minting again in the same UTC month replays the same voucher.
func (s *Service) VoucherID(productID, inviterUserID, month string) string {
	mac := hmac.New(sha256.New, s.idKey)
	for _, field := range []string{productID, inviterUserID, month} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(field)))
		mac.Write(size[:])
		mac.Write([]byte(field))
	}
	return idEncoding.EncodeToString(mac.Sum(nil)[:7])[:dbo4invitus.VoucherIDLength]
}

// newCodeID returns a random 8-character discount code ID (40 bits).
func (s *Service) newCodeID() (string, error) {
	var b [5]byte
	if _, err := io.ReadFull(s.random, b[:]); err != nil {
		return "", fmt.Errorf("failed to generate a discount code: %w", err)
	}
	return idEncoding.EncodeToString(b[:]), nil
}

// VoucherMonth is the UTC month "YYYY-MM" of t.
func VoucherMonth(t time.Time) string { return t.UTC().Format("2006-01") }

// VoucherExpires is the last whole second of the UTC month after t's, as
// stored (November 2026 → 2026-12-31T23:59:59Z, storage r3). The voucher is
// usable through that whole second: see InviteDbo.DiscountEnd.
func VoucherExpires(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month()+2, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second)
}
