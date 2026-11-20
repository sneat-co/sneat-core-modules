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

// ReadFirstDiscountTx reads, in the caller's transaction, the payer's product
// record and, when codeID is a discount ID, its invite and, for a code, the
// payer's claim of it. It refuses nothing a checkout may still decide on:
// Check reports the refusal. Cost: 1 read, plus 1 for a voucher, 2 for a code.
func (s *Service) ReadFirstDiscountTx(ctx context.Context, tx dal.ReadSession, productID, payerUserID, codeID string) (*FirstDiscountState, error) {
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
	return st, nil
}

// Check reports why the discount read can not be reserved at now, or nil.
func (st *FirstDiscountState) Check(now time.Time) error {
	if st.User.FirstPurchaseAt != nil {
		return ErrAlreadyPurchased
	}
	if st.User.DiscountClaim.IsLive(now) {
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
	if !invite.Expires.IsZero() && !now.Before(invite.Expires) {
		return ErrDiscountExpired
	}
	if st.Kind == dbo4invitus.DiscountKindVoucher && (invite.Status != dbo4invitus.InviteStatusPending || invite.DiscountClaim.IsLive(now)) {
		return ErrVoucherUsed
	}
	if !dbo4invitus.IsPendingLikeInviteStatus(invite.Status) {
		return ErrDiscountRevoked
	}
	return nil
}

func sameCharge(stored *dbo4invitus.DiscountClaim, claim dbo4invitus.DiscountClaim) bool {
	return stored != nil && stored.ChargeRef == claim.ChargeRef && stored.Kind == claim.Kind && stored.CodeID == claim.CodeID
}

// claimOf is the claim object of a code claim, nil for none.
func claimOf(c *dbo4invitus.CodeClaim) *dbo4invitus.DiscountClaim {
	if c == nil {
		return nil
	}
	return &c.DiscountClaim
}

// ReserveFirstDiscount writes a reserved claim, at claim.ReservedAt, on the
// payer's record (D3) and on the voucher (D1) or the payer's code claim (D2c).
// It refuses with Check's errors, and with ErrClaimMismatch when the claim
// does not match the state. A retry of the same chargeRef whose claim is
// already reserved or consumed is a no-op.
func (s *Service) ReserveFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim) error {
	if stored := st.User.DiscountClaim; sameCharge(stored, claim) && stored.Status != dbo4invitus.DiscountClaimReleased {
		return nil
	}
	if err := st.Check(claim.ReservedAt); err != nil {
		return err
	}
	if claim.Status != dbo4invitus.DiscountClaimReserved || claim.Kind != st.Kind || claim.CodeID != st.CodeID ||
		claim.PayerUserID != st.PayerUserID || claim.ReferrerUserID != st.ReferrerUserID() {
		return ErrClaimMismatch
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

// ConsumeFirstDiscount marks the charge's reserved claim consumed at `at`,
// on the payer's record (which also sets firstPurchaseAt once) and on the
// voucher, which becomes accepted by the payer, or the payer's code claim.
// A reserved claim past its expiresAt is still consumed: the payment was
// verified. Only claim's Kind, CodeID and ChargeRef are used. Consuming again
// is a no-op.
func (s *Service) ConsumeFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim, at time.Time) error {
	if claim.Kind != st.Kind || claim.CodeID != st.CodeID {
		return ErrClaimMismatch
	}
	stored := st.User.DiscountClaim
	if !sameCharge(stored, claim) {
		return ErrClaimNotFound
	}
	if stored.Status == dbo4invitus.DiscountClaimReleased {
		return ErrClaimReleased
	}
	voucher := st.Kind == dbo4invitus.DiscountKindVoucher
	target := claimOf(st.CodeClaim)
	if voucher {
		target = st.Invite.DiscountClaim
	}
	if !sameCharge(target, claim) {
		return ErrDiscountClaimTaken
	}
	if stored.Status == dbo4invitus.DiscountClaimConsumed {
		return nil
	}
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
	invite.Status, invite.Claimed = dbo4invitus.InviteStatusAccepted, at
	if !slices.Contains(invite.AcceptedByUserIDs, st.PayerUserID) {
		invite.AcceptedByUserIDs = append(invite.AcceptedByUserIDs, st.PayerUserID)
	}
	invite.AcceptedCount = len(invite.AcceptedByUserIDs)
	return writeInvite(ctx, tx, st)
}

func consume(c *dbo4invitus.DiscountClaim, at time.Time) {
	c.Status, c.ConsumedAt = dbo4invitus.DiscountClaimConsumed, &at
}

// ReleaseFirstDiscount releases the charge's reserved claim at `at` (an
// unpaid checkout expired or was cancelled) wherever it is still the
// charge's own: the payer's record, and the voucher or the payer's code
// claim. A newer claim of another charge is left alone. It refuses with
// ErrClaimConsumed for a paid claim. Releasing again is a no-op.
func (s *Service) ReleaseFirstDiscount(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, claim dbo4invitus.DiscountClaim, at time.Time) error {
	if claim.Kind != st.Kind || claim.CodeID != st.CodeID {
		return ErrClaimMismatch
	}
	userClaim := st.User.DiscountClaim
	target := claimOf(st.CodeClaim)
	if st.Kind == dbo4invitus.DiscountKindVoucher {
		target = st.Invite.DiscountClaim
	}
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

// MarkFirstPurchase sets the payer's firstPurchaseAt once, when the first
// eligible purchase settles without a discount (ConsumeFirstDiscount already
// sets it for a discounted one). It writes only, so it may follow Consume on
// the same state; on a state already marked it is a no-op.
func (s *Service) MarkFirstPurchase(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, at time.Time) error {
	if st.User.FirstPurchaseAt != nil {
		return nil
	}
	st.User.FirstPurchaseAt = &at
	return s.writeUser(ctx, tx, st)
}

func (s *Service) writeUser(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
	return s.store.WriteTx(ctx, tx, st.PayerUserID, st.ProductID, st.User)
}

func writeInvite(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
	if err := st.Invite.Validate(); err != nil {
		return fmt.Errorf("invalid discount invite: %w", err)
	}
	return tx.Set(ctx, facade4invitus.NewMassInviteEntryWithDbo(st.CodeID, st.Invite).Record)
}

// writeCodeClaim stores the payer's code claim as not yet counted: a create
// and every status change set counted false, and mark the count due.
func writeCodeClaim(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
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
