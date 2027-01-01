// Package referral4invitus is the shared referral mechanism of the
// Videoroomius products (backstage spec videoroomius-referrals). A referral
// code is a PIN-less Invitus invite of target type "referral". Candidates
// collect per (person, product): the codes the browser presents and, server
// side, join invites accepted while new to the product. At the product's fix
// point (QnAStage: the person's first "New show") the last valid candidate is
// fixed for good.
//
// Nothing here is active by default: a host builds a Config and wires the
// functions below into the product's port and facade4invitus's hook. Records
// are written only through Config.Store: NewStore keeps them at
// users/{userID}/ext/invitus/products/{productID}, the layout the owner
// approved on 2026-11-16. A nil Store reads and writes nothing.
package referral4invitus

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
)

const (
	// MinIDKeyLength is the shortest accepted key for stable referral IDs.
	MinIDKeyLength = 32
	// referralIDBytes is the MAC length kept in an ID: a reserved mass invite
	// ID is "mi_" + 24 bytes in URL-safe base64.
	referralIDBytes = 24
)

var productIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// Store reads and writes a person's Record for one product; NewStore is the
// Firestore implementation.
type Store interface {
	ReadTx(ctx context.Context, tx dal.ReadSession, userID, productID string) (Record, error)
	WriteTx(ctx context.Context, tx dal.ReadwriteTransaction, userID, productID string, r Record) error
}

// Writer stages a record write in the caller's transaction.
type Writer = func(ctx context.Context, tx dal.ReadwriteTransaction) error

// Config is the referral mechanism's host configuration.
type Config struct {
	IDKey      []byte   // secret for stable referral IDs, at least MinIDKeyLength bytes
	Products   []string // product IDs taking part, e.g. "qnastage", "onedollarspot"
	Store      Store    // nil: nothing is read or written
	FirstTouch bool     // false (default): last valid candidate wins; true: earliest valid candidate wins
}

// Validate checks the key length and the product IDs.
func (c Config) Validate() error {
	if len(c.IDKey) < MinIDKeyLength {
		return fmt.Errorf("referral ID key must be at least %d bytes", MinIDKeyLength)
	}
	if len(c.Products) == 0 {
		return errors.New("at least one referral product is required")
	}
	seen := map[string]bool{}
	for _, p := range c.Products {
		if !productIDPattern.MatchString(p) || seen[p] {
			return fmt.Errorf("referral productID must be distinct, 1-32 characters of [a-z0-9_-]")
		}
		seen[p] = true
	}
	return nil
}

func (c Config) hasProduct(productID string) bool {
	for _, p := range c.Products {
		if p == productID {
			return true
		}
	}
	return false
}

// InviteID is the stable, reserved-format ID of the referral invite of
// (productID, referrerUserID): "mi_" + the first 24 bytes of an HMAC-SHA256
// over the length-prefixed fields. The same inputs always give the same code,
// and nobody without the key can make a valid one.
func InviteID(key []byte, productID, referrerUserID string) string {
	mac := hmac.New(sha256.New, key)
	for _, field := range []string{dbo4invitus.TargetTypeReferral, productID, referrerUserID} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(field)))
		mac.Write(size[:])
		mac.Write([]byte(field))
	}
	return "mi_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:referralIDBytes])
}

// FixPoint is called by a product at its fix point, for example QnAStage's
// create_show when it makes a new show. It reads only, and returns the writer
// that fixes the last valid candidate, or nil when there is nothing to write.
// In a transaction that also writes the person's record elsewhere (for
// example a discount4invitus settlement), run it with WithSharedRecord
// before any write (discount4invitus.FirstDiscountState.RunFixPoint does
// both), or the later of the two whole-record writes drops the other's change.
type FixPoint = func(ctx context.Context, tx dal.ReadSession, productID, userID string, codes ReferralCodes, now time.Time) (Writer, error)

// NewFixPoint builds a fix point for a product that already checks eligibility
// in its transaction. Use NewEligibleFixPoint to supply that check as a port.
func NewFixPoint(cfg Config) (FixPoint, error) {
	return newFixPoint(cfg, nil, false)
}

// FixPointEligibility reads product-owned facts in the caller's transaction.
// A true answer requires proof this is the account's first-ever fix point
// and the account has no prior qualifying purchase in the product. The
// product must account for prior events even if referral attribution failed
// or was off when they happened. A check that cannot prove eligibility
// returns false or an error.
type FixPointEligibility func(ctx context.Context, tx dal.ReadSession, productID, userID string) (bool, error)

// NewEligibleFixPoint requires an eligibility check. Before wiring a product,
// verify its check uses history that survives deletion and serializes with
// concurrent events. Neither a missing referral record nor a missing current
// show establishes eligibility.
func NewEligibleFixPoint(cfg Config, eligible FixPointEligibility) (FixPoint, error) {
	if eligible == nil {
		return nil, errors.New("referral fix point needs a product eligibility check")
	}
	return newFixPoint(cfg, eligible, false)
}

// newFixPoint closes the record for good at the first eligible call. It reads
// the person's record, at most MaxReferralCodes invites and at most
// MaxCandidates + MaxReferralCodes reverse referral records. An already
// closed record needs only its own read.
func newFixPoint(cfg Config, eligible FixPointEligibility, accountCodes bool) (FixPoint, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx dal.ReadSession, productID, userID string, codes ReferralCodes, now time.Time) (Writer, error) {
		if cfg.Store == nil || !cfg.hasProduct(productID) {
			return nil, nil
		}
		if err := codes.validateCount(); err != nil {
			return nil, err
		}
		shared := sharedRecordOf(ctx, userID, productID) // bound into the writer
		rec, err := readRecord(ctx, cfg.Store, tx, shared, userID, productID)
		if err != nil || !rec.FixedAt.IsZero() {
			return nil, err // fixed once, for good
		}
		if eligible != nil {
			ok, err := eligible(ctx, tx, productID, userID)
			if err != nil || !ok {
				return nil, err
			}
		}
		if err := rec.Validate(); err != nil {
			return nil, fmt.Errorf("invalid stored referral record: %w", err)
		}
		// The person is making their first show or order, and nobody stops that
		// because of old links. Codes past the limit are left out.
		presented, err := presentedCodes(ctx, tx, cfg.IDKey, productID, userID, codes, now)
		if limited := (*tries4invitus.LimitedError)(nil); errors.As(err, &limited) {
			err = nil
		}
		if err != nil {
			return nil, err
		}
		candidates := slices.Concat(rec.Candidates, presented)
		if accountCodes {
			candidates, _ = mergeAccountCodes(rec.Candidates, presented, now)
			candidates, err = cfg.stillEligibleCodes(ctx, tx, productID, userID, candidates, now)
			if err != nil {
				return nil, err
			}
		}
		all, err := withoutMutualReferrals(ctx, tx, cfg.Store, productID, userID, candidates)
		if err != nil {
			return nil, err
		}
		all = withCandidates(nil, all...)
		// Keep every other field of the record (the discount claim and
		// first purchase, D3): only the referral fields change.
		winner := lastValid(all)
		if cfg.FirstTouch {
			winner = firstValid(all)
		}
		return fixWriter(cfg.Store, shared, userID, productID, rec, now, winner, all), nil
	}, nil
}

// withoutMutualReferrals reads the reverse relation through the same
// transaction that will fix this one, so a serializable transaction cannot
// commit both directions. candidates is a bounded copy private to this fix.
func withoutMutualReferrals(ctx context.Context, tx dal.ReadSession, store Store, productID, userID string, candidates []Candidate) ([]Candidate, error) {
	allowed := make(map[string]bool, len(candidates))
	kept := candidates[:0]
	for _, candidate := range candidates {
		referrer := candidate.ReferrerID
		ok, checked := allowed[referrer]
		if !checked {
			reverse, err := store.ReadTx(ctx, tx, referrer, productID)
			if err != nil {
				return nil, fmt.Errorf("failed to read possible mutual referral: %w", err)
			}
			ok = reverse.Fixed == nil || reverse.Fixed.ReferrerID != userID
			allowed[referrer] = ok
		}
		if ok {
			kept = append(kept, candidate)
		}
	}
	return kept, nil
}

// JoinPorts are the product facts the join-invite hook needs. Both are
// required; a host implements them per product.
type JoinPorts struct {
	// ProductOf names the product a join invite belongs to; false: none.
	ProductOf func(invite dbo4invitus.InviteDbo) (productID string, ok bool)
	// IsNewToProduct reports whether userID is new to productID (owner,
	// 2026-11-16: a join invite counts only for a person new to the product).
	IsNewToProduct func(ctx context.Context, tx dal.ReadSession, productID, userID string) (bool, error)
}

// NewJoinInviteHook builds the facade4invitus.JoinInviteReferralHook: a join
// invite accepted by a person new to its product adds the inviter as a
// candidate, under the same last-valid rule. Cost with a Store: the product's
// "new" check, 1 read of the record and 1 write.
func NewJoinInviteHook(cfg Config, ports JoinPorts) (facade4invitus.JoinInviteReferralHook, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if ports.ProductOf == nil || ports.IsNewToProduct == nil {
		return nil, errors.New("join invite hook needs ProductOf and IsNewToProduct")
	}
	return func(ctx context.Context, tx dal.ReadSession, invite dbo4invitus.InviteDbo, userID string, now time.Time) (facade4invitus.JoinInviteReferralWriter, error) {
		referrerID := invite.FromUserID
		productID, ok := ports.ProductOf(invite)
		if cfg.Store == nil || !ok || !cfg.hasProduct(productID) || referrerID == "" || referrerID == userID {
			return nil, nil
		}
		isNew, err := ports.IsNewToProduct(ctx, tx, productID, userID)
		if err != nil || !isNew {
			return nil, err
		}
		rec, err := cfg.Store.ReadTx(ctx, tx, userID, productID)
		if err != nil || !rec.FixedAt.IsZero() {
			return nil, err
		}
		rec.Candidates = withCandidates(rec.Candidates, Candidate{Kind: CandidateJoin, ReferrerID: referrerID, Source: JoinSource, At: now})
		return writer(cfg.Store, userID, productID, rec), nil
	}, nil
}

func writer(store Store, userID, productID string, rec Record) Writer {
	return func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := rec.Validate(); err != nil {
			return err
		}
		return store.WriteTx(ctx, tx, userID, productID, rec)
	}
}

// codeTries limits wrong codes. It is a seam for tests.
var codeTries = tries4invitus.Shared

// presentedCodes is resolveCodes for what a person sends. Each different code is
// one try of their account. With a *tries4invitus.LimitedError it also returns
// the candidates that it could read.
func presentedCodes(ctx context.Context, tx dal.ReadSession, key []byte, productID, userID string, codes ReferralCodes, now time.Time) ([]Candidate, error) {
	ctx = tries4invitus.WithCaller(ctx, "user "+userID)
	return resolveCodes(ctx, limitedReads{tx}, key, productID, userID, codes, now)
}

// limitedReads counts a read that finds no referral code as a wrong try.
type limitedReads struct{ dal.ReadSession }

func (s limitedReads) Get(ctx context.Context, r record.Record) error {
	try, err := codeTries.Begin(ctx, r.Key().ID.(string), "")
	if err != nil {
		return err
	}
	outcome := tries4invitus.Right
	defer func() { try.End(outcome) }()
	if err = s.ReadSession.Get(ctx, r); record.IsNotFound(err) {
		outcome = tries4invitus.NoSuchCode
	} else if err == nil && !isReferralKind(r.Data().(*dbo4invitus.InviteDbo).TargetType) {
		outcome = tries4invitus.NoSuchCode
	}
	return err
}

func isReferralKind(targetType string) bool {
	return targetType == dbo4invitus.TargetTypeReferral || dbo4invitus.DiscountTargetProduct(targetType) != ""
}

// resolveCodes keeps one observation per well-formed code at or before the
// server time. A later observation wins for that code, and input order breaks
// equal-time ties. Invalid observations trigger no reads and affect no others,
// and neither does a read that the limit on wrong codes refuses.
func resolveCodes(ctx context.Context, tx dal.ReadSession, key []byte, productID, userID string, codes ReferralCodes, now time.Time) ([]Candidate, error) {
	selected := make(map[string]int, len(codes))
	for i, code := range codes {
		if code.Validate() != nil || code.At.After(now) {
			continue
		}
		if previous, ok := selected[code.Code]; !ok || !code.At.Before(codes[previous].At) {
			selected[code.Code] = i
		}
	}
	var out []Candidate
	var limited *tries4invitus.LimitedError
	for i, code := range codes {
		if index, ok := selected[code.Code]; !ok || index != i {
			continue
		}
		invite := facade4invitus.NewMassInviteEntry(code.Code)
		if err := tx.Get(ctx, invite.Record); err != nil {
			if record.IsNotFound(err) {
				continue
			}
			if errors.As(err, &limited) {
				continue
			}
			return nil, fmt.Errorf("failed to read referral code: %w", facade4invitus.HideCode(err, code.Code))
		}
		if referrerID, ok := validReferral(*invite.Data, key, code.Code, productID, userID, now); ok {
			out = append(out, Candidate{Kind: CandidateReferral, Code: code.Code, ReferrerID: referrerID, Source: code.Source, At: code.At})
		}
	}
	if limited != nil {
		return out, limited
	}
	return out, nil
}

// validReferral reports the referrer of a live referral invite of this
// product, unless it is the user's own code. A long ID must be the stable ID of
// its own targets. A public code is random, and the record under it proves it,
// because only this package writes referral invites.
func validReferral(invite dbo4invitus.InviteDbo, key []byte, code, productID, userID string, now time.Time) (string, bool) {
	if dbo4invitus.DiscountTargetProduct(invite.TargetType) != "" {
		return validDiscountReferral(invite, code, productID, userID, now)
	}
	if invite.Type != dbo4invitus.InviteTypeMass || invite.TargetType != dbo4invitus.TargetTypeReferral ||
		len(invite.TargetIDs) != dbo4invitus.ReferralTargetIDsCount || invite.TargetIDs[0] != productID {
		return "", false
	}
	referrerID := invite.TargetIDs[1]
	if referrerID == "" || referrerID != invite.FromUserID || referrerID == userID ||
		!dbo4invitus.IsPublicCode(code) && !hmac.Equal([]byte(InviteID(key, productID, referrerID)), []byte(code)) {
		return "", false
	}
	switch invite.Status {
	case dbo4invitus.InviteStatusRevoked, dbo4invitus.InviteStatusExpired:
		return "", false
	}
	if !invite.Expires.IsZero() && !now.Before(invite.Expires) {
		return "", false
	}
	return referrerID, true
}

// validDiscountReferral reports the inviter of a voucher, or the creator of
// a discount code, of this product presented as a referral code. Its ID was
// written in process only (the target types are product-owned), so the
// record's existence under that ID proves it. A revoked or expired one, a
// used voucher presented by anyone but its payer, or the person's own, is
// not a candidate.
func validDiscountReferral(invite dbo4invitus.InviteDbo, code, productID, userID string, now time.Time) (string, bool) {
	voucher := invite.TargetType == dbo4invitus.TargetTypeQnAStageVoucher
	if voucher && !dbo4invitus.IsVoucherID(code) || !voucher && !dbo4invitus.IsDiscountCodeID(code) ||
		invite.Type != dbo4invitus.InviteTypeMass || dbo4invitus.DiscountTargetProduct(invite.TargetType) != productID ||
		len(invite.TargetIDs) != dbo4invitus.DiscountTargetIDsCount {
		return "", false
	}
	referrerID := invite.TargetIDs[0]
	if referrerID == "" || referrerID != invite.FromUserID || referrerID == userID {
		return "", false
	}
	// Allowlist: a live code or voucher; or a used voucher, for its payer
	// only, who keeps it as a referral past its expiry: it was used in time.
	// A spent gift is never a public referral link.
	if voucher && invite.Status == dbo4invitus.InviteStatusAccepted {
		if slices.Contains(invite.AcceptedByUserIDs, userID) {
			return referrerID, true
		}
		return "", false
	}
	if !dbo4invitus.IsPendingLikeInviteStatus(invite.Status) || invite.DiscountExpired(now) {
		return "", false
	}
	return referrerID, true
}
