package referral4invitus

import (
	"errors"
	"fmt"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// Candidate kinds.
const (
	// CandidateReferral is a public referral code the person presented.
	CandidateReferral = "referral"
	// CandidateJoin is a join invite the person accepted while new to the
	// product; the server adds it at claim time. Its invite ID is a bearer
	// token, so it is NOT kept: only the inviter and the time.
	CandidateJoin = "join"
	// JoinSource is the source tag of a join candidate.
	JoinSource = "invite"
	// MaxCandidates bounds the stored list: the browser's 10 codes plus join
	// invites, oldest dropped first, far under the 1 MB record limit.
	MaxCandidates = 20
)

// Candidate is one link that could make ReferrerID the person's referrer.
type Candidate struct {
	Kind       string    `json:"kind" firestore:"kind"`
	Code       string    `json:"code,omitempty" firestore:"code,omitempty"`
	ReferrerID string    `json:"referrerID" firestore:"referrerID"`
	Source     string    `json:"source,omitempty" firestore:"source,omitempty"`
	At         time.Time `json:"at" firestore:"at"`
	// RecordedAt is the first server observation of this validated public code on this account.
	// Legacy device timestamps cannot establish it.
	RecordedAt *time.Time `json:"recordedAt,omitempty" firestore:"recordedAt,omitempty"`
}

// Validate checks one candidate.
func (c Candidate) Validate() error {
	switch c.Kind {
	case CandidateReferral:
		if err := (ReferralCode{Code: c.Code, Source: c.Source, At: c.At}).Validate(); err != nil {
			return err
		}
	case CandidateJoin:
		if c.Code != "" {
			return errors.New("a join candidate keeps no invite ID")
		}
		if c.At.IsZero() || !validSource(c.Source) {
			return errors.New("a join candidate needs a time and a valid source")
		}
	default:
		return fmt.Errorf("unknown candidate kind")
	}
	if c.ReferrerID == "" {
		return errors.New("candidate referrerID is required")
	}
	return nil
}

// Record is a person's referral state for one product: the candidates
// collected so far and, once the product's fix point is reached (FixedAt),
// the one fixed for good, or none when no candidate was valid then.
type Record struct {
	FixedAt    time.Time   `json:"fixedAt,omitempty" firestore:"fixedAt,omitempty"`
	Fixed      *Candidate  `json:"fixed,omitempty" firestore:"fixed,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty" firestore:"candidates,omitempty"`

	// DiscountClaim is the person's one first-purchase discount ever (D3).
	DiscountClaim *dbo4invitus.DiscountClaim `json:"discountClaim,omitempty" firestore:"discountClaim,omitempty"`
	// FirstPurchaseAt is set once, when the first eligible purchase settles.
	FirstPurchaseAt *time.Time `json:"firstPurchaseAt,omitempty" firestore:"firstPurchaseAt,omitempty"`
}

// Validate enforces the bounded list and valid entries.
func (r Record) Validate() error {
	if len(r.Candidates) > MaxCandidates {
		return fmt.Errorf("at most %d candidates", MaxCandidates)
	}
	for i, c := range r.Candidates {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("candidates[%d]: %w", i, err)
		}
	}
	if r.Fixed != nil {
		if r.FixedAt.IsZero() {
			return errors.New("fixed needs fixedAt")
		}
		if err := r.Fixed.Validate(); err != nil {
			return fmt.Errorf("fixed: %w", err)
		}
	}
	if r.DiscountClaim != nil {
		if err := r.DiscountClaim.Validate(); err != nil {
			return fmt.Errorf("discountClaim: %w", err)
		}
	}
	if r.FirstPurchaseAt != nil && r.FirstPurchaseAt.IsZero() {
		return errors.New("firstPurchaseAt must not be zero")
	}
	return nil
}

// DiscountSource is the source tag of a referral fixed from a voucher.
const DiscountSource = "voucher"

// FixFromDiscount fixes referrerID as the person's referrer at `at`, from the
// discount (voucher or code) used in their first paid purchase, and records
// it as a referral candidate with the discount's ID and source. It reports
// false, changing nothing, when a referrer is already fixed: a real referrer
// is never overwritten. A fix point that fixed none (FixedAt set, Fixed nil),
// or no fix yet, is replaced.
func (r *Record) FixFromDiscount(referrerID, code, source string, at time.Time) bool {
	if r.Fixed != nil {
		return false
	}
	recorded := at
	c := Candidate{Kind: CandidateReferral, Code: code, ReferrerID: referrerID, Source: source, At: at, RecordedAt: &recorded}
	r.Candidates = withCandidates(r.Candidates, c)
	fixed := c
	r.FixedAt, r.Fixed = at, &fixed
	return true
}

// withCandidates appends and keeps the newest MaxCandidates by position.
func withCandidates(list []Candidate, more ...Candidate) []Candidate {
	out := append(append([]Candidate(nil), list...), more...)
	if len(out) > MaxCandidates {
		out = out[len(out)-MaxCandidates:]
	}
	return out
}

// lastValid is the candidate with the latest time; on a tie the later one.
func lastValid(list []Candidate) *Candidate {
	var best *Candidate
	for i := range list {
		if best == nil || !list[i].At.Before(best.At) {
			best = &list[i]
		}
	}
	if best == nil {
		return nil
	}
	fixed := *best
	return &fixed
}

// firstValid is the candidate with the earliest time; on a tie the earlier one.
func firstValid(list []Candidate) *Candidate {
	var best *Candidate
	for i := range list {
		if best == nil || list[i].At.Before(best.At) {
			best = &list[i]
		}
	}
	if best == nil {
		return nil
	}
	fixed := *best
	return &fixed
}
