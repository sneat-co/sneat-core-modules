// Package referral4invitus is the shared referral mechanism of the
// Videoroomius products (backstage spec videoroomius-referrals): a referral
// code is a PIN-less Invitus invite of target type "referral", and at a
// product's first registration the last valid presented code is credited.
//
// Nothing here is active by default. A host turns it on by building a Config
// and installing NewRegistrationHook with facade4auth.SetRegistrationReferralHook.
// The credit is written only through Config.Store, which has no implementation
// yet: the record's field shape at users/{userID}/ext/invitus/products/{productID}
// waits for the owner's approval.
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
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
)

const (
	// MinIDKeyLength is the shortest accepted key for stable referral IDs.
	MinIDKeyLength = 32
	// referralIDBytes is the MAC length kept in an ID: a reserved mass invite
	// ID is "mi_" + 24 bytes in URL-safe base64.
	referralIDBytes = 24
)

var productIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// Program is one product taking part in the referral mechanism.
type Program struct {
	ProductID string // e.g. "askstage"; the first referral TargetID
	AppID     string // registration catalog app whose first registration credits a code
}

// Validate checks the product ID format and that the app is in the catalog.
func (p Program) Validate() error {
	if !productIDPattern.MatchString(p.ProductID) {
		return fmt.Errorf("program productID must be 1-32 characters of [a-z0-9_-]")
	}
	if _, ok := const4userus.LookupRegistrationApp(p.AppID); !ok {
		return fmt.Errorf("program %s: unknown registration app", p.ProductID)
	}
	return nil
}

// Store writes a credited referral. It has no implementation until the
// owner approves the record's fields; a nil Store writes nothing.
type Store interface {
	WriteAttributionTx(ctx context.Context, tx dal.ReadwriteTransaction, userID string, attribution Attribution) error
}

// Config is the referral mechanism's host configuration.
type Config struct {
	IDKey    []byte    // secret for stable referral IDs, at least MinIDKeyLength bytes
	Programs []Program // at least one; product and app each at most once
	Store    Store     // nil: the credit is computed but not written
	Now      func() time.Time
}

// Validate checks the key length and the programs.
func (c Config) Validate() error {
	if len(c.IDKey) < MinIDKeyLength {
		return fmt.Errorf("referral ID key must be at least %d bytes", MinIDKeyLength)
	}
	if len(c.Programs) == 0 {
		return errors.New("at least one referral program is required")
	}
	products, apps := map[string]bool{}, map[string]bool{}
	for _, p := range c.Programs {
		if err := p.Validate(); err != nil {
			return err
		}
		if products[p.ProductID] || apps[p.AppID] {
			return fmt.Errorf("program %s: product or app is configured twice", p.ProductID)
		}
		products[p.ProductID], apps[p.AppID] = true, true
	}
	return nil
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

// Attribution is the credit computed at registration: the last valid code,
// plus every code the person presented.
type Attribution struct {
	ProductID  string
	ReferrerID string
	Code       string
	Source     string
	At         time.Time
	Codes      dto4userus.ReferralCodes
}

// Hook has the shape of facade4auth.RegistrationReferralHook.
type Hook = func(ctx context.Context, tx dal.ReadSession, userID, appID string, codes dto4userus.ReferralCodes) (func(context.Context, dal.ReadwriteTransaction) error, error)

// NewRegistrationHook returns the hook a host installs with
// facade4auth.SetRegistrationReferralHook. It only reads; the writer it
// returns writes through cfg.Store, and is nil when there is nothing to write.
func NewRegistrationHook(cfg Config) (Hook, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	programs := make(map[string]Program, len(cfg.Programs))
	for _, p := range cfg.Programs {
		programs[p.AppID] = p
	}
	return func(ctx context.Context, tx dal.ReadSession, userID, appID string, codes dto4userus.ReferralCodes) (func(context.Context, dal.ReadwriteTransaction) error, error) {
		program, ok := programs[appID]
		if !ok || codes.Validate() != nil {
			return nil, nil // not a referral product, or codes no valid client sends
		}
		attribution, err := Credit(ctx, tx, cfg.IDKey, program.ProductID, userID, codes, cfg.Now())
		if err != nil || attribution == nil || cfg.Store == nil {
			return nil, err
		}
		store := cfg.Store
		return func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return store.WriteAttributionTx(ctx, tx, userID, *attribution)
		}, nil
	}, nil
}

// Credit reads each presented code (one read per code) and returns the
// attribution to the last valid one, by time and then by list order, or nil
// when none is valid. Invalid codes are skipped, never an error; an error is a
// failed read.
func Credit(ctx context.Context, tx dal.ReadSession, key []byte, productID, userID string, codes dto4userus.ReferralCodes, now time.Time) (*Attribution, error) {
	var best *Attribution
	for _, code := range codes {
		invite := facade4invitus.NewMassInviteEntry(code.Code)
		if err := tx.Get(ctx, invite.Record); err != nil {
			if record.IsNotFound(err) {
				continue
			}
			return nil, fmt.Errorf("failed to read referral code: %w", err)
		}
		referrerID, ok := validReferral(*invite.Data, key, code.Code, productID, userID, now)
		if !ok || (best != nil && code.At.Before(best.At)) {
			continue
		}
		best = &Attribution{ProductID: productID, ReferrerID: referrerID, Code: code.Code, Source: code.Source, At: code.At}
	}
	if best != nil {
		best.Codes = append(dto4userus.ReferralCodes(nil), codes...)
	}
	return best, nil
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
