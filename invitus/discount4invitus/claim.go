package discount4invitus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// FirstDiscountState is what ReadFirstDiscountTx read in the caller's
// transaction. The write methods update it in place, so several of them may
// run on one state in one transaction (for example Consume then
// MarkFirstPurchase) without reading again.
type FirstDiscountState struct {
	ProductID   string
	PayerUserID string
	CodeID      string
	// Kind is dbo4invitus.DiscountKindVoucher or DiscountKindCode, or ""
	// when there is no code, no such invite, or the invite is of another type.
	Kind string
	// Invite is the voucher or code invite, nil when CodeID is empty or no
	// such invite exists. A checkout writes a voucher invite, never a code's.
	Invite *dbo4invitus.InviteDbo
	// User is the payer's product record (D3): DiscountClaim, FirstPurchaseAt.
	User referral4invitus.Record
	// CodeClaim is the payer's claim of a code (D2c), nil when none exists.
	CodeClaim *dbo4invitus.CodeClaim
	// countDue is set when a write changed CodeClaim: EnqueueCodeCount then
	// enqueues the counting task after the caller's transaction commits.
	countDue bool
	// referrerFixedToPayer is set when the invite creator's own referral
	// record has the payer fixed as their referrer.
	referrerFixedToPayer bool
	// written is set by this state's first write: a fix point can no longer
	// run (Firestore refuses a read after a write).
	written bool
	// peeked is set by PeekFirstDiscount: a state read outside the writing
	// transaction can not be written from.
	peeked bool
}

// MaxReservationHold is the longest a reserved claim may hold a discount.
const MaxReservationHold = 26 * time.Hour

// RunFixPoint runs a referral4invitus fix point for the payer in the same
// transaction as this state's writes, the only safe way to compose the two:
// it must run before any write (the fix point still reads invites and
// reverse records) and it shares this state's copy of the payer's record
// (D3), so neither whole-record write drops the other's change. It refuses
// with ErrFixPointAfterWrite once this state has written. The returned
// writer (nil when there is nothing to fix) may run before or after the
// settlement's writes, with any ctx.
func (st *FirstDiscountState) RunFixPoint(ctx context.Context, tx dal.ReadSession, fix referral4invitus.FixPoint, codes referral4invitus.ReferralCodes, now time.Time) (referral4invitus.Writer, error) {
	if st.peeked {
		return nil, ErrPeekedState
	}
	if st.written {
		return nil, ErrFixPointAfterWrite
	}
	return fix(referral4invitus.WithSharedRecord(ctx, st.PayerUserID, st.ProductID, &st.User), tx, st.ProductID, st.PayerUserID, codes, now)
}

// ReferrerUserID is the voucher's inviter or the code's creator, "" when
// there is no invite.
func (st *FirstDiscountState) ReferrerUserID() string {
	if st.Invite == nil {
		return ""
	}
	return st.Invite.FromUserID
}

// CodeClaimKey is the key of payerUserID's claim of discount code codeID.
func CodeClaimKey(codeID, payerUserID string) *record.Key {
	return record.NewKeyWithParentAndID(facade4invitus.NewInviteKey(codeID), dbo4invitus.CodeClaimsCollection, payerUserID)
}

// ReadFirstDiscountTx reads, in the caller's read-write transaction, the
// payer's product record and, when codeID is a discount ID, its invite, the
// creator's product record (for the mutual-referral check) and, for a code,
// the payer's claim of it. The writes below rely on these reads
// being in the same transaction, which is what serialises two checkouts of
// one voucher or one payer. It refuses nothing a checkout may still decide
// on: Check reports the refusal. Cost: 1 read, plus 2 for a voucher, 3 for a code.
func (s *Service) ReadFirstDiscountTx(ctx context.Context, tx dal.ReadwriteTransaction, productID, payerUserID, codeID string) (*FirstDiscountState, error) {
	return s.readState(ctx, tx, productID, payerUserID, codeID)
}

// PeekFirstDiscount reads the same state outside any transaction, for a
// quote: Check it, but every write method refuses it with ErrPeekedState.
func (s *Service) PeekFirstDiscount(ctx context.Context, productID, payerUserID, codeID string) (*FirstDiscountState, error) {
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.readState(ctx, db, productID, payerUserID, codeID)
	if err != nil {
		return nil, err
	}
	st.peeked = true
	return st, nil
}

func (s *Service) readState(ctx context.Context, tx dal.ReadSession, productID, payerUserID, codeID string) (*FirstDiscountState, error) {
	types, err := productTypes(productID)
	if err != nil {
		return nil, err
	}
	if payerUserID == "" {
		return nil, fmt.Errorf("%w: payerUserID is required", ErrClaimMismatch)
	}
	st := &FirstDiscountState{ProductID: productID, PayerUserID: payerUserID, CodeID: codeID}
	if st.User, err = s.store.ReadTx(ctx, tx, payerUserID, productID); err != nil {
		return nil, err
	}
	if !dbo4invitus.IsDiscountInviteID(codeID) {
		return st, nil
	}
	invite := facade4invitus.NewMassInviteEntry(codeID)
	if err = tx.Get(ctx, invite.Record); err != nil {
		if record.IsNotFound(err) {
			return st, nil
		}
		return nil, fmt.Errorf("failed to read discount invite: %w", err)
	}
	if invite.Data.TargetType == types.voucher || invite.Data.TargetType == types.code {
		if err = invite.Data.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidDiscountInvite, err)
		}
	}
	st.Invite = invite.Data
	switch invite.Data.TargetType {
	case types.voucher:
		st.Kind = dbo4invitus.DiscountKindVoucher
	case types.code:
		st.Kind = dbo4invitus.DiscountKindCode
		claim := new(dbo4invitus.CodeClaim)
		if err = tx.Get(ctx, record.NewRecordWithData(CodeClaimKey(codeID, payerUserID), claim)); err == nil {
			st.CodeClaim = claim
		} else if !record.IsNotFound(err) {
			return nil, fmt.Errorf("failed to read discount code claim: %w", err)
		}
	}
	// The referrer's own referral record, so FixReferrerFromDiscount can
	// refuse a mutual referral without reading after a write, as the
	// first-show fix point does (withoutMutualReferrals).
	if referrer := invite.Data.FromUserID; st.Kind != "" && referrer != "" && referrer != payerUserID {
		reverse, err := s.store.ReadTx(ctx, tx, referrer, productID)
		if err != nil {
			return nil, fmt.Errorf("failed to read the referrer's referral record: %w", err)
		}
		st.referrerFixedToPayer = reverse.Fixed != nil && reverse.Fixed.ReferrerID == payerUserID
	}
	return st, nil
}

// Check reports why the discount read can not be reserved at now, or nil.
func (st *FirstDiscountState) Check(now time.Time) error {
	if st.User.FirstPurchaseAt != nil {
		return ErrAlreadyPurchased
	}
	if st.User.DiscountClaim.IsLive(now) || claimOf(st.CodeClaim).IsLive(now) {
		return ErrUserDiscountUsed
	}
	if st.Invite == nil {
		return ErrDiscountNotFound
	}
	if st.Kind == "" {
		return ErrWrongTargetType
	}
	invite := st.Invite
	if invite.FromUserID == st.PayerUserID {
		return ErrSelfDiscount
	}
	switch invite.Status {
	case dbo4invitus.InviteStatusRevoked:
		return ErrDiscountRevoked
	case dbo4invitus.InviteStatusExpired:
		return ErrDiscountExpired
	}
	if invite.DiscountExpired(now) {
		return ErrDiscountExpired
	}
	if st.Kind == dbo4invitus.DiscountKindVoucher && (invite.Status == dbo4invitus.InviteStatusAccepted || invite.DiscountClaim.IsLive(now)) {
		return ErrVoucherUsed
	}
	if !dbo4invitus.IsPendingLikeInviteStatus(invite.Status) {
		return ErrDiscountRevoked
	}
	return nil
}

func sameCharge(stored *dbo4invitus.DiscountClaim, claim dbo4invitus.DiscountClaim) bool {
	return stored != nil && stored.ChargeRef == claim.ChargeRef && stored.Kind == claim.Kind && stored.CodeID == claim.CodeID &&
		stored.PayerUserID == claim.PayerUserID
}

// target is the claim stored on the voucher or the payer's code claim.
func (st *FirstDiscountState) target() *dbo4invitus.DiscountClaim {
	if st.Kind == dbo4invitus.DiscountKindVoucher {
		return st.Invite.DiscountClaim
	}
	return claimOf(st.CodeClaim)
}

// writable refuses a state read outside the writing transaction, or a claim
// of another discount than the one read.
func (st *FirstDiscountState) writable(claim dbo4invitus.DiscountClaim) error {
	if st.peeked {
		return ErrPeekedState
	}
	if claim.Kind != st.Kind || claim.CodeID != st.CodeID {
		return ErrClaimMismatch
	}
	return nil
}

// sameClaim compares two valid reserved claims field by field, times as
// instants at Firestore's microsecond precision. Both have no ConsumedAt or
// ReleasedAt (Validate enforces it for a reserved claim).
func sameClaim(a, b dbo4invitus.DiscountClaim) bool {
	norm := func(c dbo4invitus.DiscountClaim) dbo4invitus.DiscountClaim {
		c.ReservedAt = c.ReservedAt.UTC().Truncate(time.Microsecond)
		c.ExpiresAt = c.ExpiresAt.UTC().Truncate(time.Microsecond)
		return c
	}
	return norm(a) == norm(b)
}

func releasedCharge(stored *dbo4invitus.DiscountClaim, claim dbo4invitus.DiscountClaim) bool {
	return sameCharge(stored, claim) && stored.Status == dbo4invitus.DiscountClaimReleased
}

// claimOf is the claim object of a code claim, nil for none.
func claimOf(c *dbo4invitus.CodeClaim) *dbo4invitus.DiscountClaim {
	if c == nil {
		return nil
	}
	return &c.DiscountClaim
}

// ReserveFirstDiscount writes a reserved claim on the payer's record (D3)
// and on the voucher (D1) or the payer's code claim (D2c). Eligibility is
// checked at the service clock, not at claim.ReservedAt. claim.ExpiresAt must
// be after now, within MaxReservationHold, and not after the voucher's own
// expiry. It refuses with Check's errors, and with ErrClaimMismatch when the
// claim does not match the state. A retry of the same chargeRef is a no-op
// only while both copies of its claim are still live; an expired one is
// reserved again from scratch.
func (s *Service) ReserveFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim) error {
	if st.peeked {
		return ErrPeekedState
	}
	now := s.now()
	if st.Kind != "" && st.writable(claim) == nil && (releasedCharge(st.User.DiscountClaim, claim) || releasedCharge(st.target(), claim)) {
		return ErrClaimReleased // a released hold is final; a paid settlement consumes it directly
	}
	if stored := st.User.DiscountClaim; st.Kind != "" && st.writable(claim) == nil && sameCharge(stored, claim) &&
		stored.Status == dbo4invitus.DiscountClaimReserved && stored.IsLive(now) {
		if target := st.target(); sameCharge(target, claim) && target.Status == stored.Status {
			if claim.Validate() != nil || !sameClaim(*stored, claim) || !sameClaim(*target, claim) {
				return fmt.Errorf("%w: a retry must carry the reserved claim unchanged", ErrClaimMismatch)
			}
			return nil
		}
	}
	if err := st.Check(now); err != nil {
		return err
	}
	if st.writable(claim) != nil || claim.Status != dbo4invitus.DiscountClaimReserved ||
		claim.PayerUserID != st.PayerUserID || claim.ReferrerUserID != st.ReferrerUserID() {
		return ErrClaimMismatch
	}
	if !claim.ExpiresAt.After(now) || claim.ExpiresAt.After(now.Add(MaxReservationHold)) ||
		!st.Invite.Expires.IsZero() && claim.ExpiresAt.After(st.Invite.DiscountEnd()) {
		return fmt.Errorf("%w: expiresAt must be after now, within %v and not after the discount's expiry", ErrClaimMismatch, MaxReservationHold)
	}
	if err := claim.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrClaimMismatch, err)
	}
	userClaim := claim
	st.User.DiscountClaim = &userClaim
	if err := s.writeUser(ctx, tx, st); err != nil {
		return err
	}
	if st.Kind == dbo4invitus.DiscountKindVoucher {
		inviteClaim := claim
		st.Invite.DiscountClaim = &inviteClaim
		return writeInvite(ctx, tx, st)
	}
	codeClaim := &dbo4invitus.CodeClaim{DiscountClaim: claim}
	if st.CodeClaim != nil {
		codeClaim.CountedStatus = st.CodeClaim.CountedStatus // what the counters already include
	}
	st.CodeClaim = codeClaim
	return writeCodeClaim(ctx, tx, st)
}

// ConsumeFirstDiscount marks the charge's claim consumed at `at`, on the
// payer's record (which also sets firstPurchaseAt once) and on the voucher,
// which becomes accepted by the payer, or the payer's code claim. It is the
// one call for a verified paid settlement: a claim that is reserved (even
// past its expiresAt) or already released is consumed, as long as both copies
// still hold this charge of this payer; otherwise no other claim may be
// overwritten, so it refuses (ErrClaimNotFound when the payer's record holds
// another claim, ErrDiscountClaimTaken when the voucher or code claim does,
// ErrClaimConsumed when only one copy is consumed). Only claim's Kind,
// CodeID, PayerUserID and ChargeRef are used. Consuming again is a no-op.
func (s *Service) ConsumeFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim, at time.Time) error {
	if err := st.writable(claim); err != nil {
		return err
	}
	stored := st.User.DiscountClaim
	if !sameCharge(stored, claim) {
		return ErrClaimNotFound
	}
	// FirstPurchaseAt is deliberately not checked: a discount reserved
	// before another purchase settled was paid for at the discounted price,
	// so it is consumed (AskStage relies on this). One discount per user
	// still holds.
	voucher := st.Kind == dbo4invitus.DiscountKindVoucher
	target := st.target()
	if !sameCharge(target, claim) {
		return ErrDiscountClaimTaken // another payer's or another charge's
	}
	if stored.Status == dbo4invitus.DiscountClaimConsumed {
		if target.Status != dbo4invitus.DiscountClaimConsumed {
			return ErrClaimConsumed // the copies disagree: never consume twice
		}
		return nil
	}
	if target.Status == dbo4invitus.DiscountClaimConsumed {
		return ErrClaimConsumed
	}
	// A released hold (reserved or released here, the charge's own on both
	// copies, so no other claim holds the payer, voucher or code) is
	// consumed by a verified payment: the payer paid the discounted price.
	consume(stored, at)
	if st.User.FirstPurchaseAt == nil {
		st.User.FirstPurchaseAt = &at
	}
	if err := s.writeUser(ctx, tx, st); err != nil {
		return err
	}
	consume(target, at)
	if !voucher {
		return writeCodeClaim(ctx, tx, st)
	}
	invite := st.Invite
	// A verified payment wins over a revoke made after its hold expired.
	invite.Status, invite.Claimed, invite.Revoked = dbo4invitus.InviteStatusAccepted, at, time.Time{}
	if !slices.Contains(invite.AcceptedByUserIDs, st.PayerUserID) {
		invite.AcceptedByUserIDs = append(invite.AcceptedByUserIDs, st.PayerUserID)
	}
	invite.AcceptedCount = len(invite.AcceptedByUserIDs)
	return writeInvite(ctx, tx, st)
}

func consume(c *dbo4invitus.DiscountClaim, at time.Time) {
	c.Status, c.ConsumedAt, c.ReleasedAt = dbo4invitus.DiscountClaimConsumed, &at, nil
}

// ReleaseFirstDiscount releases the charge's reserved claim at `at` (an
// unpaid checkout expired or was cancelled) wherever it is still the
// charge's own: the payer's record, and the voucher or the payer's code
// claim. A newer claim of another charge is left alone. It refuses with
// ErrClaimConsumed for a paid claim. Releasing again is a no-op.
func (s *Service) ReleaseFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim, at time.Time) error {
	if err := st.writable(claim); err != nil {
		return err
	}
	userClaim := st.User.DiscountClaim
	target := st.target()
	ours := func(c *dbo4invitus.DiscountClaim) (bool, error) {
		if !sameCharge(c, claim) || c.Status == dbo4invitus.DiscountClaimReleased {
			return false, nil
		}
		if c.Status == dbo4invitus.DiscountClaimConsumed {
			return false, ErrClaimConsumed
		}
		return true, nil
	}
	releaseUser, err := ours(userClaim)
	if err != nil {
		return err
	}
	releaseTarget, err := ours(target)
	if err != nil {
		return err
	}
	if releaseUser {
		userClaim.Status, userClaim.ReleasedAt = dbo4invitus.DiscountClaimReleased, &at
		if err = s.writeUser(ctx, tx, st); err != nil {
			return err
		}
	}
	if !releaseTarget {
		return nil
	}
	target.Status, target.ReleasedAt = dbo4invitus.DiscountClaimReleased, &at
	if st.Kind == dbo4invitus.DiscountKindCode {
		return writeCodeClaim(ctx, tx, st)
	}
	return writeInvite(ctx, tx, st)
}

// FixReferrerFromDiscount fixes the payer's referrer from the discount used
// in their first paid purchase, when no referrer is fixed yet: for a buyer
// whose first purchase is a pack, whose first show was a demo (the fix point
// fixed none), or who never reached a fix point. It acts once the payer's
// claim of this charge is consumed (after ConsumeFirstDiscount in this
// transaction, or on a replayed settlement where Consume was a no-op), and
// is idempotent: a replay applies the same never-overwrite rule. It returns
// ErrClaimNotConsumed for a claim of this charge that is not consumed, and
// refuses a claim without a referrer (ErrClaimMismatch). A claim naming the
// payer (Validate refuses one) and an already fixed referrer are kept as
// they are (no-op). A
// mutual referral (the referrer has the payer fixed as theirs) is a no-op
// too, as the first-show fix point silently drops such a candidate. It
// writes only: the referral record is the payer's record (D3) already read,
// and the referrer's record was read with it.
func (s *Service) FixReferrerFromDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim, at time.Time) error {
	if err := st.writable(claim); err != nil {
		return err
	}
	stored := st.User.DiscountClaim
	if !sameCharge(stored, claim) || stored.Status != dbo4invitus.DiscountClaimConsumed {
		return ErrClaimNotConsumed
	}
	switch stored.ReferrerUserID {
	case "":
		return ErrClaimMismatch
	case st.PayerUserID:
		return nil // a self referral is dropped, never fixed
	}
	source := referral4invitus.DiscountSource
	if st.Kind == dbo4invitus.DiscountKindCode {
		source = st.Invite.TargetIDs[1]
	}
	if st.referrerFixedToPayer || !st.User.FixFromDiscount(stored.ReferrerUserID, stored.CodeID, source, at) {
		return nil
	}
	return s.writeUser(ctx, tx, st)
}

// MarkFirstPurchase sets the payer's firstPurchaseAt once, when the first
// eligible purchase settles without a discount (ConsumeFirstDiscount already
// sets it for a discounted one). It writes only, so it may follow Consume on
// the same state; on a state already marked it is a no-op.
func (s *Service) MarkFirstPurchase(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, at time.Time) error {
	if st.peeked {
		return ErrPeekedState
	}
	if st.User.FirstPurchaseAt != nil {
		return nil
	}
	st.User.FirstPurchaseAt = &at
	return s.writeUser(ctx, tx, st)
}

func (s *Service) writeUser(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
	st.written = true
	return s.store.WriteTx(ctx, tx, st.PayerUserID, st.ProductID, st.User)
}

func writeInvite(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
	st.written = true
	if err := st.Invite.Validate(); err != nil {
		return fmt.Errorf("invalid discount invite: %w", err)
	}
	return tx.Set(ctx, facade4invitus.NewMassInviteEntryWithDbo(st.CodeID, st.Invite).Record)
}

// writeCodeClaim stores the payer's code claim as not yet counted: a create
// and every status change set counted false, and mark the count due.
func writeCodeClaim(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
	st.written = true
	c := st.CodeClaim
	c.Counted = false
	if err := c.Validate(); err != nil {
		return fmt.Errorf("invalid discount code claim: %w", err)
	}
	if err := tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(st.CodeID, st.PayerUserID), c)); err != nil {
		return err
	}
	st.countDue = true
	return nil
}
