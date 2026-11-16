// Package referral4invitus is the shared referral mechanism of the
// Videoroomius products (backstage spec videoroomius-referrals). A referral
// code is a PIN-less Invitus invite of target type "referral". Candidates
// collect per (person, product): the codes the browser presents and, server
// side, join invites accepted while new to the product. At the product's fix
// point (AskStage: the person's first "New show") the last valid candidate is
// fixed for good.
//
// Nothing here is active by default: a host builds a Config and wires the
// functions below into the product's port and facade4invitus's hook. Records
// are written only through Config.Store, which has no implementation yet: the
// record at users/{userID}/ext/invitus/products/{productID} waits for the
// owner to approve its fields. A nil Store reads and writes nothing.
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
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
)

const (
	// MinIDKeyLength is the shortest accepted key for stable referral IDs.
	MinIDKeyLength = 32
	// referralIDBytes is the MAC length kept in an ID: a reserved mass invite
	// ID is "mi_" + 24 bytes in URL-safe base64.
	referralIDBytes = 24
)

var productIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// Store reads and writes a person's Record for one product. It has no
// implementation until the owner approves the record's fields.
type Store interface {
	ReadTx(ctx context.Context, tx dal.ReadSession, userID, productID string) (Record, error)
	WriteTx(ctx context.Context, tx dal.ReadwriteTransaction, userID, productID string, r Record) error
}

// Writer stages a record write in the caller's transaction.
type Writer = func(ctx context.Context, tx dal.ReadwriteTransaction) error

// Config is the referral mechanism's host configuration.
type Config struct {
	IDKey    []byte   // secret for stable referral IDs, at least MinIDKeyLength bytes
	Products []string // product IDs taking part, e.g. "askstage"
	Store    Store    // nil: nothing is read or written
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

// FixPoint is called by a product at its fix point, for example AskStage's
// create_show when it makes a new show. It reads only, and returns the writer
// that fixes the last valid candidate, or nil when there is nothing to write.
type FixPoint = func(ctx context.Context, tx dal.ReadSession, productID, userID string, codes ReferralCodes, now time.Time) (Writer, error)

// NewFixPoint builds the product fix point over cfg. The first call for a
// person closes the record for good (FixedAt), with the last valid candidate
// or none: a later fix point never attributes.
//
// Cost with a Store: 1 read of the person's record; at the first fix point
// also 1 read per presented code (at most 10) and 1 write. After that, later
// calls read the record only.
func NewFixPoint(cfg Config) (FixPoint, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx dal.ReadSession, productID, userID string, codes ReferralCodes, now time.Time) (Writer, error) {
		if cfg.Store == nil || !cfg.hasProduct(productID) {
			return nil, nil
		}
		if codes.Validate() != nil {
			codes = nil // codes no valid client sends count for nothing
		}
		rec, err := cfg.Store.ReadTx(ctx, tx, userID, productID)
		if err != nil || !rec.FixedAt.IsZero() {
			return nil, err // fixed once, for good
		}
		presented, err := resolveCodes(ctx, tx, cfg.IDKey, productID, userID, codes, now)
		if err != nil {
			return nil, err
		}
		all := withCandidates(rec.Candidates, presented...)
		return writer(cfg.Store, userID, productID, Record{FixedAt: now, Fixed: lastValid(all), Candidates: all}), nil
	}, nil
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

// resolveCodes reads each presented code (one read per code) and returns the
// valid ones as candidates. Invalid codes are skipped, never an error; an
// error is a failed read.
func resolveCodes(ctx context.Context, tx dal.ReadSession, key []byte, productID, userID string, codes ReferralCodes, now time.Time) ([]Candidate, error) {
	var out []Candidate
	for _, code := range codes {
		invite := facade4invitus.NewMassInviteEntry(code.Code)
		if err := tx.Get(ctx, invite.Record); err != nil {
			if record.IsNotFound(err) {
				continue
			}
			return nil, fmt.Errorf("failed to read referral code: %w", err)
		}
		if referrerID, ok := validReferral(*invite.Data, key, code.Code, productID, userID, now); ok {
			out = append(out, Candidate{Kind: CandidateReferral, Code: code.Code, ReferrerID: referrerID, Source: code.Source, At: code.At})
		}
	}
	return out, nil
}

// validReferral reports the referrer of a live referral invite of this
// product whose ID is the stable ID of its own targets, unless it is the
// user's own code.
func validReferral(invite dbo4invitus.InviteDbo, key []byte, code, productID, userID string, now time.Time) (string, bool) {
	if invite.Type != dbo4invitus.InviteTypeMass || invite.TargetType != dbo4invitus.TargetTypeReferral ||
		len(invite.TargetIDs) != dbo4invitus.ReferralTargetIDsCount || invite.TargetIDs[0] != productID {
		return "", false
	}
	referrerID := invite.TargetIDs[1]
	if referrerID == userID || !hmac.Equal([]byte(InviteID(key, productID, referrerID)), []byte(code)) {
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
