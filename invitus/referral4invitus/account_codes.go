package referral4invitus

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// AccountCodes records the authenticated person's device hints before the first
// product fix point. The caller owns identity verification and the server clock.
type AccountCodes func(context.Context, dal.ReadSession, string, string, ReferralCodes, time.Time) (Writer, error)

func NewAccountCodes(cfg Config, eligible FixPointEligibility) (AccountCodes, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Store == nil || eligible == nil {
		return nil, errors.New("account referrals require a store and eligibility")
	}
	return func(ctx context.Context, tx dal.ReadSession, product, uid string, codes ReferralCodes, now time.Time) (Writer, error) {
		if uid == "" || !cfg.hasProduct(product) || now.IsZero() {
			return nil, errors.New("invalid referral account or product")
		}
		if err := codes.Validate(); err != nil {
			return nil, err
		}
		if len(codes) == 0 {
			return nil, nil
		}
		r, err := cfg.Store.ReadTx(ctx, tx, uid, product)
		if err != nil || !r.FixedAt.IsZero() {
			return nil, err
		}
		if err = r.Validate(); err != nil {
			return nil, err
		}
		ok, err := eligible(ctx, tx, product, uid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("referral registration eligibility is unconfirmed")
		}
		incoming, err := presentedCodes(ctx, tx, cfg.IDKey, product, uid, codes, now)
		if err != nil {
			return nil, err
		}
		list, changed := mergeAccountCodes(r.Candidates, incoming, now)
		if !changed {
			return nil, nil
		}
		r.Candidates = list
		return writer(cfg.Store, uid, product, r), nil
	}, nil
}

// An already full bounded history cannot distinguish a new code from one
// evicted earlier. It can still win attribution, but cannot start a new year.
func mergeAccountCodes(stored, incoming []Candidate, now time.Time) ([]Candidate, bool) {
	list := slices.Clone(stored)
	changed := false
	at := now.UTC().Truncate(time.Microsecond)
	for _, c := range incoming {
		i := slices.IndexFunc(list, func(x Candidate) bool { return x.Kind == CandidateReferral && x.Code == c.Code })
		if i >= 0 {
			if !c.At.After(list[i].At) {
				continue
			}
			c.RecordedAt = list[i].RecordedAt
			list = slices.Delete(list, i, i+1)
		} else if len(list) < MaxCandidates {
			c.RecordedAt = &at
		}
		list = withCandidates(list, c)
		changed = true
	}
	return list, changed
}

// FixedCodeRecording returns only a positively server-dated winning public
// code. Reading the private store in the caller's transaction binds it to
// the account and product. A historical observation without this field gives
// no commercial start date.
func (cfg Config) FixedCodeRecording(ctx context.Context, tx dal.ReadSession, product, uid string) (Candidate, time.Time, error) {
	if cfg.Store == nil || tx == nil || uid == "" || !cfg.hasProduct(product) {
		return Candidate{}, time.Time{}, errors.New("unconfigured referral association")
	}
	r, err := cfg.Store.ReadTx(ctx, tx, uid, product)
	if err != nil {
		return Candidate{}, time.Time{}, err
	}
	if err = r.Validate(); err != nil {
		return Candidate{}, time.Time{}, err
	}
	c := r.Fixed
	if c == nil || c.Kind != CandidateReferral || c.ReferrerID == uid || !cfg.ownsCode(product, c) ||
		c.RecordedAt == nil || c.RecordedAt.IsZero() || c.RecordedAt.After(r.FixedAt) {
		return Candidate{}, time.Time{}, nil
	}
	for _, original := range r.Candidates {
		if original.Kind == c.Kind && original.ReferrerID == c.ReferrerID && original.Code == c.Code && original.RecordedAt != nil && original.RecordedAt.Equal(*c.RecordedAt) {
			return *c, r.FixedAt, nil
		}
	}
	return Candidate{}, time.Time{}, nil
}

// ownsCode reports whether c's code is its referrer's: the keyed referral ID,
// or a public code or discount voucher/code ID, which only resolveCodes ever stores, after
// reading the invite naming that referrer.
func (cfg Config) ownsCode(product string, c *Candidate) bool {
	return c.Code == InviteID(cfg.IDKey, product, c.ReferrerID) || dbo4invitus.IsPublicCode(c.Code) || dbo4invitus.IsDiscountProduct(product) && dbo4invitus.IsDiscountInviteID(c.Code)
}

// NewAccountFixPoint pairs account registration with the original product's
// first-ever creation transaction. Last eligible link wins, including when
// its first observation is unknown.
func NewAccountFixPoint(cfg Config, eligible FixPointEligibility) (FixPoint, error) {
	if cfg.Store == nil || eligible == nil {
		return nil, errors.New("account fix point requires a store and eligibility")
	}
	return newFixPoint(cfg, eligible, true)
}

func (cfg Config) stillEligibleCodes(ctx context.Context, tx dal.ReadSession, product, uid string, list []Candidate, now time.Time) ([]Candidate, error) {
	kept := list[:0]
	for _, c := range list {
		if c.Kind == CandidateReferral {
			code := ReferralCode{Code: c.Code, Source: c.Source, At: c.At}
			current, err := resolveCodes(ctx, tx, cfg.IDKey, product, uid, ReferralCodes{code}, now)
			if err != nil {
				return nil, err
			}
			if len(current) != 1 || current[0].ReferrerID != c.ReferrerID {
				continue
			}
		}
		kept = append(kept, c)
	}
	return kept, nil
}
