package facade4invitus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// HextlersHostingClaims is wired only by the trusted TEST host. VerifyOwner
// checks registration and current Personal Space on the same transaction.
// ReadSnapshot must read a point record and supply authoritative store times.
type HextlersHostingClaims struct {
	Environment  string
	VerifyOwner  func(context.Context, dal.ReadTransaction, string, string) error
	ReadSnapshot contract4invitus.HextlersClaimSnapshot
}

var _ contract4invitus.HextlersHostingClaims = HextlersHostingClaims{}

// PrepareReservation verifies a fresh authenticated claimant and freezes the
// original proposal. A pending attempt must resolve before new writes.
// specscore:implements https://specscore.org/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate#req:hextlers-claim-evidence
func (h HextlersHostingClaims) PrepareReservation(ctx context.Context, tx dal.ReadwriteTransaction, code string, id contract4invitus.HextlersClaimIdentity, hash string, window contract4invitus.HextlersClaimWindow) (contract4invitus.HextlersClaimWrite, error) {
	entry, _, readAt, err := h.read(ctx, tx, code, id.UID, id.Space)
	if err != nil {
		return nil, err
	}
	v := entry.Data
	if !matchesHextlersClaimIdentity(*v, id, readAt) || !v.Revoked.IsZero() || !readAt.Before(v.Expires) {
		return nil, contract4invitus.ErrHextlersClaimDenied
	}
	if v.HostClaim != nil {
		if v.HostClaim.UID != id.UID || v.HostClaim.Space != id.Space || v.IsClaimed() {
			return nil, contract4invitus.ErrHextlersClaimDenied
		}
		return nil, contract4invitus.ErrHextlersClaimUncertain
	}
	if window.SnapshotAt.After(readAt) {
		return nil, contract4invitus.ErrHextlersClaimUncertain
	}
	expectedHash, err := contract4invitus.HextlersClaimAttemptHash(hextlersInviteIssue(entry), id, window)
	if err != nil || hash != expectedHash {
		return nil, contract4invitus.ErrHextlersClaimDenied
	}

	v.HostClaim = &dbo4invitus.HextlersClaim{
		AttemptHash: hash, UID: id.UID, Space: id.Space,
		ObservedAt: id.ObservedAt.UTC(), IdentityUntil: id.IdentityUntil.UTC(),
		SnapshotAt: window.SnapshotAt.UTC(), PaidUntil: window.PaidUntil.UTC(), EarlierUntil: window.EarlierUntil.UTC(),
	}
	if err := v.Validate(); err != nil {
		return nil, contract4invitus.ErrHextlersClaimDenied
	}
	return stageHextlersClaimWrite(tx, entry), nil
}

func matchesHextlersClaimIdentity(v dbo4invitus.InviteDbo, id contract4invitus.HextlersClaimIdentity, readAt time.Time) bool {
	email, err := contract4invitus.NormalizeHextlersHostingInviteAddress(id.VerifiedEmail)
	if err != nil || !validClaimInstant(id.ObservedAt) || !validClaimInstant(id.IdentityUntil) ||
		id.ObservedAt.After(readAt) || !readAt.Before(id.IdentityUntil) {
		return false
	}
	target, err := contract4invitus.NormalizeHextlersHostingInviteAddress(v.Address)
	return err == nil && email == target
}

// Recover uses fresh verified identity to return only the original account's
// exact pending attempt or saved receipt, even after invitation expiry.
func (h HextlersHostingClaims) Recover(ctx context.Context, tx dal.ReadTransaction, code string, id contract4invitus.HextlersClaimIdentity) (contract4invitus.HextlersClaimState, error) {
	entry, updatedAt, readAt, err := h.read(ctx, tx, code, id.UID, id.Space)
	if err != nil {
		return contract4invitus.HextlersClaimState{}, err
	}
	claim := entry.Data.HostClaim
	if !matchesHextlersClaimIdentity(*entry.Data, id, readAt) || claim == nil || claim.UID != id.UID || claim.Space != id.Space {
		return contract4invitus.HextlersClaimState{}, contract4invitus.ErrHextlersClaimDenied
	}
	return hextlersClaimState(code, *entry.Data, updatedAt, readAt)
}

// Inspect binds internal recovery to the exact attempt and original account.
func (h HextlersHostingClaims) Inspect(ctx context.Context, tx dal.ReadTransaction, code string, ref contract4invitus.HextlersClaimRef) (contract4invitus.HextlersClaimState, error) {
	_, state, err := h.inspect(ctx, tx, code, ref)
	return state, err
}

func (h HextlersHostingClaims) inspect(ctx context.Context, tx dal.ReadTransaction, code string, ref contract4invitus.HextlersClaimRef) (InviteEntry, contract4invitus.HextlersClaimState, error) {
	entry, updatedAt, readAt, err := h.read(ctx, tx, code, ref.UID, ref.Space)
	if err != nil {
		return InviteEntry{}, contract4invitus.HextlersClaimState{}, err
	}
	claim := entry.Data.HostClaim
	if claim == nil || claim.AttemptHash != ref.AttemptHash || claim.UID != ref.UID || claim.Space != ref.Space {
		return InviteEntry{}, contract4invitus.HextlersClaimState{}, contract4invitus.ErrHextlersClaimDenied
	}
	state, err := hextlersClaimState(code, *entry.Data, updatedAt, readAt)
	return entry, state, err
}

func (h HextlersHostingClaims) read(ctx context.Context, tx dal.ReadTransaction, code, uid, space string) (InviteEntry, time.Time, time.Time, error) {
	if tx == nil || h.Environment != contract4invitus.HextlersHostingInviteEnvironment || h.VerifyOwner == nil || h.ReadSnapshot == nil ||
		!validHextlersHostingInviteCode(code) || uid == "" || space == "" || strings.TrimSpace(uid) != uid || strings.TrimSpace(space) != space {
		return InviteEntry{}, time.Time{}, time.Time{}, contract4invitus.ErrHextlersClaimDenied
	}
	if err := h.VerifyOwner(ctx, tx, uid, space); err != nil {
		return InviteEntry{}, time.Time{}, time.Time{}, contract4invitus.ErrHextlersClaimDenied
	}
	entry := NewInviteEntry(code)
	updatedAt, readAt, err := h.ReadSnapshot(ctx, tx, entry.Record)
	if err != nil {
		if record.IsNotFound(err) {
			return InviteEntry{}, time.Time{}, time.Time{}, contract4invitus.ErrHextlersClaimDenied
		}
		return InviteEntry{}, time.Time{}, time.Time{}, hextlersInviteStorageError{err}
	}
	if !validHextlersInviteEntry(entry) {
		return InviteEntry{}, time.Time{}, time.Time{}, contract4invitus.ErrHextlersClaimDenied
	}
	if !validClaimInstant(updatedAt) || !validClaimInstant(readAt) || updatedAt.Before(entry.Data.CreatedAt) || updatedAt.After(readAt) {
		return InviteEntry{}, time.Time{}, time.Time{}, contract4invitus.ErrHextlersClaimUncertain
	}
	return entry, updatedAt.UTC(), readAt.UTC(), nil
}

// Stored verification reconstructs the proposal strictly from the private
// invitation and reservation. The original verified email was checked before
// reservation and is equal to the canonical invite recipient.
func validHextlersInviteEntry(entry InviteEntry) bool {
	invite := entry.Data
	if invite.TargetType != dbo4invitus.TargetTypeHextlersHostDays || invite.Validate() != nil {
		return false
	}
	claim := invite.HostClaim
	if claim == nil {
		return true
	}
	identity := contract4invitus.HextlersClaimIdentity{
		UID: claim.UID, Space: claim.Space, VerifiedEmail: invite.Address,
		ObservedAt: claim.ObservedAt, IdentityUntil: claim.IdentityUntil,
	}
	window := contract4invitus.HextlersClaimWindow{SnapshotAt: claim.SnapshotAt, PaidUntil: claim.PaidUntil, EarlierUntil: claim.EarlierUntil}
	expected, err := contract4invitus.HextlersClaimAttemptHash(hextlersInviteIssue(entry), identity, window)
	return err == nil && claim.AttemptHash == expected
}

func validClaimInstant(at time.Time) bool {
	year := at.UTC().Year()
	return !at.IsZero() && year >= 1 && year <= 9999 && at.Nanosecond()%1000 == 0
}

func hextlersClaimState(code string, invite dbo4invitus.InviteDbo, updatedAt, readAt time.Time) (contract4invitus.HextlersClaimState, error) {
	claim := invite.HostClaim
	committedAt := updatedAt
	if invite.IsClaimed() {
		committedAt = invite.Claimed.UTC()
	}
	if committedAt.Before(claim.SnapshotAt) || committedAt.After(updatedAt) || committedAt.After(readAt) {
		return contract4invitus.HextlersClaimState{}, contract4invitus.ErrHextlersClaimUncertain
	}
	inviteRef := sha256.Sum256([]byte(code))
	return contract4invitus.HextlersClaimState{
		HextlersClaimReservation: contract4invitus.HextlersClaimReservation{
			HextlersClaimRef:    contract4invitus.HextlersClaimRef{AttemptHash: claim.AttemptHash, UID: claim.UID, Space: claim.Space},
			HextlersClaimWindow: contract4invitus.HextlersClaimWindow{SnapshotAt: claim.SnapshotAt.UTC(), PaidUntil: claim.PaidUntil.UTC(), EarlierUntil: claim.EarlierUntil.UTC()},
			ObservedAt:          claim.ObservedAt.UTC(), IdentityUntil: claim.IdentityUntil.UTC(),
		},
		Issuer: invite.FromUserID, InviteRef: hex.EncodeToString(inviteRef[:]), Recipient: invite.Address,
		Days: invite.GrantUnits, IssuedAt: invite.CreatedAt.UTC(), Expires: invite.Expires.UTC(),
		CommittedAt: committedAt, From: claim.From.UTC(), Until: claim.Until.UTC(),
	}, nil
}

// PrepareFinalize rereads exact in-transaction evidence. The returned dates
// may only take effect in the same commit as the companion coverage write.
func (h HextlersHostingClaims) PrepareFinalize(ctx context.Context, tx dal.ReadwriteTransaction, code string, expected contract4invitus.HextlersClaimState) (contract4invitus.HextlersClaimState, contract4invitus.HextlersClaimWrite, error) {
	entry, state, err := h.inspect(ctx, tx, code, expected.HextlersClaimRef)
	if err != nil {
		return contract4invitus.HextlersClaimState{}, nil, err
	}
	if !sameHextlersClaimState(state, expected) {
		return contract4invitus.HextlersClaimState{}, nil, contract4invitus.ErrHextlersClaimUncertain
	}
	if entry.Data.IsClaimed() {
		if !sameHextlersClaimDates(state, expected) {
			return contract4invitus.HextlersClaimState{}, nil, contract4invitus.ErrHextlersClaimUncertain
		}
		return state, nil, nil
	}
	if state, err = qualifyHextlersClaim(state); err != nil {
		return contract4invitus.HextlersClaimState{}, nil, err
	}
	if !sameHextlersClaimDates(state, expected) {
		return contract4invitus.HextlersClaimState{}, nil, contract4invitus.ErrHextlersClaimUncertain
	}
	entry.Data.Status, entry.Data.Claimed, entry.Data.ToUserID = dbo4invitus.InviteStatusAccepted, state.CommittedAt, state.UID
	entry.Data.HostClaim.From, entry.Data.HostClaim.Until = state.From, state.Until
	return state, stageHextlersClaimWrite(tx, entry), nil
}

// PrepareRelease can clear only an exact persisted late or overflowed
// attempt. A missing or mismatched attempt never acts as proof of absence.
func (h HextlersHostingClaims) PrepareRelease(ctx context.Context, tx dal.ReadwriteTransaction, code string, expected contract4invitus.HextlersClaimState) (contract4invitus.HextlersClaimWrite, error) {
	entry, state, err := h.inspect(ctx, tx, code, expected.HextlersClaimRef)
	if err != nil {
		return nil, err
	}
	if !sameHextlersClaimState(state, expected) || !sameHextlersClaimDates(state, expected) {
		return nil, contract4invitus.ErrHextlersClaimUncertain
	}
	if entry.Data.IsClaimed() {
		return nil, contract4invitus.ErrHextlersClaimDenied
	}
	if _, err = qualifyHextlersClaim(state); err != contract4invitus.ErrHextlersClaimLate && err != contract4invitus.ErrHextlersClaimRange {
		return nil, contract4invitus.ErrHextlersClaimUncertain
	}
	entry.Data.HostClaim = nil
	return stageHextlersClaimWrite(tx, entry), nil
}

func qualifyHextlersClaim(state contract4invitus.HextlersClaimState) (contract4invitus.HextlersClaimState, error) {
	if !state.CommittedAt.Before(dbo4invitus.HextlersClaimCutoff(state.Expires, state.IdentityUntil)) {
		return contract4invitus.HextlersClaimState{}, contract4invitus.ErrHextlersClaimLate
	}
	from, until, ok := dbo4invitus.HextlersClaimInterval(state.CommittedAt, state.PaidUntil, state.EarlierUntil, state.Days)
	if !ok {
		return contract4invitus.HextlersClaimState{}, contract4invitus.ErrHextlersClaimRange
	}
	state.From, state.Until = from, until
	return state, nil
}

func sameHextlersClaimState(saved, expected contract4invitus.HextlersClaimState) bool {
	return saved.HextlersClaimRef == expected.HextlersClaimRef && saved.Issuer == expected.Issuer && saved.Days == expected.Days &&
		saved.InviteRef == expected.InviteRef && saved.Recipient == expected.Recipient &&
		saved.IssuedAt.Equal(expected.IssuedAt) && saved.Expires.Equal(expected.Expires) && saved.CommittedAt.Equal(expected.CommittedAt) &&
		saved.ObservedAt.Equal(expected.ObservedAt) && saved.IdentityUntil.Equal(expected.IdentityUntil) && saved.SnapshotAt.Equal(expected.SnapshotAt) &&
		saved.PaidUntil.Equal(expected.PaidUntil) && saved.EarlierUntil.Equal(expected.EarlierUntil)
}

func sameHextlersClaimDates(saved, expected contract4invitus.HextlersClaimState) bool {
	return expected.From.IsZero() && expected.Until.IsZero() || saved.From.Equal(expected.From) && saved.Until.Equal(expected.Until)
}

func stageHextlersClaimWrite(tx dal.ReadwriteTransaction, entry InviteEntry) contract4invitus.HextlersClaimWrite {
	var used atomic.Bool
	return func(ctx context.Context) error {
		if !used.CompareAndSwap(false, true) {
			return contract4invitus.ErrHextlersClaimUncertain
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.Set(ctx, entry.Record); err != nil {
			return hextlersInviteStorageError{err}
		}
		return nil
	}
}
