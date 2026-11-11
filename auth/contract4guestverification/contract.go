// Copyright 2026 Sneat Co.
// Package contract4guestverification defines server-only, account-free verification
// contracts. Evidence and authenticated facts must never be decoded from public JSON.
package contract4guestverification

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
)

var (
	ErrInvalid     = errors.New("guest_verification_invalid")
	ErrDenied      = errors.New("guest_verification_unavailable_or_unauthorized")
	ErrConflict    = errors.New("guest_verification_conflict")
	ErrUnavailable = errors.New("guest_verification_unavailable")
	ErrRate        = errors.New("guest_verification_rate_limited")
	ErrOrder       = errors.New("guest_verification_transaction_order")
)

type Channel string

const (
	Email Channel = "email"
	Phone Channel = "phone"
)

type Purpose string

const (
	EstablishIdentity   Purpose = "establish_identity"
	LinkIdentityChannel Purpose = "link_identity_channel"
	VerifyContact       Purpose = "verify_contact"
)

// Binding is returned only by the installed owning authenticator, after checking
// genuine credential/physical-request custody and current target/policy in tx.
// Evidence is opaque to this library and is never itself interpreted as identity.
type Binding struct {
	Scope, Target, Custody, Session, Visitor, UID, Network  string
	SessionGeneration, CustodyGeneration, ContactGeneration int64
	Until, ContactUntil                                     time.Time
	// IdentityAllowed is current establish/link remediation permission, checked
	// again for pending resend/consume/replay. It does not define whether a genuine
	// proof exists. Channel flags are independent of the contact-required channel.
	IdentityAllowed, EmailAllowed, PhoneAllowed bool
}
type Authenticator interface {
	Authenticate(context.Context, dal.ReadSession, any) (Binding, error)
}
type Operator interface {
	Authorize(context.Context, dal.ReadSession, any) error
}

// Floor is independent deployment evidence. A local configuration flag cannot
// replace deployed privacy exclusions or compatible readers/writers/cleanup.
type Floor struct {
	Version                                                           int
	Generation                                                        int64
	Readers, Writers, Privacy, Lifecycle, Cleanup, CompatibleReplicas bool
	EmailQualified, PhoneQualified                                    bool
	ActiveKey                                                         string
}
type FloorReader interface {
	Current(context.Context, dal.ReadSession, string) (Floor, error)
}

type Begin struct {
	RequestID                 string
	Channel                   Channel
	Purpose                   Purpose
	Contact                   string
	ContactHandle             string
	ExpectedContactGeneration int64
}
type Resend struct{ RequestID, Challenge string }
type Confirm struct{ RequestID, Challenge, Code string }
type ChallengeResult struct {
	Challenge          string `json:"challengeHandle"`
	Outcome            string `json:"outcome"`
	ExpiresInSeconds   int64  `json:"expiresInSeconds"`
	ResendAfterSeconds int64  `json:"resendAfterSeconds"`
}
type Confirmation struct {
	Outcome  string              `json:"outcome"`
	ProofID  string              `json:"proofID,omitempty"`
	Replayed bool                `json:"replayed"`
	Current  ConfirmationCurrent `json:"current"`
}

// Original Outcome/ProofID is a semantic receipt. Only Current describes current
// proof availability; a replay carries no prepared linkage/consent authority.
type ConfirmationCurrent struct {
	ContactHandle          string `json:"contactHandle,omitempty"`
	ContactValueGeneration int64  `json:"contactValueGeneration"`
	ContactGeneration      int64  `json:"contactGeneration"`
	ProofCurrent           bool   `json:"proofCurrent"`
}

// Proof is restricted authority output, not a public response or posted fact.
// Signed contact proofs do not allocate a guest subject.
type Proof struct {
	Version                                         int
	Issuer, Realm, Scope, Subject, Custody, Session string
	IdentityGeneration, SessionGeneration           int64
	Channel                                         Channel
	ContactHandle, ID                               string
	Generation, ContactValueGeneration              int64
	VerifiedAt, ExpiresAt, SessionUntil             time.Time
}
type ContactValue struct {
	Handle     string
	Channel    Channel
	Generation int64
	ExpiresAt  time.Time
}
type Collect struct {
	RequestID              string
	Channel                Channel
	Contact, ReplaceHandle string
	ExpectedGeneration     int64
	ExpiresAt              time.Time
}

// ContactValueResult is private current-custodian data with no raw address.
type ContactValueResult struct {
	OperationGeneration int64
	Current             ContactValue
}

type Delivery struct {
	Destination, Code, Challenge string
	ExpiresAt                    time.Time
}

// PhoneCodeDelivery must be backed by a separately qualified real provider before
// Floor.PhoneQualified can be true. Sending is never proof consumption.
type PhoneCodeDelivery interface {
	Send(context.Context, Delivery) error
}
type Outcome string

const (
	Sent           Outcome = "sent"
	DeliveryFailed Outcome = "delivery_failed"
)

type Observer interface {
	Observe(context.Context, Outcome)
}

// ContractFloor is intentionally finite; all descendant data is server-private.
const ContractFloor = 1

// PreparedPlan is an opaque owning preparation, never a proof supplied by JSON.
// Implementations must reject foreign plans even when their marker version matches.
type PreparedPlan interface{ VerificationPlanVersion() int }
type Attempt interface {
	Transaction() dal.ReadwriteTransaction
	PrepareBegin(context.Context, any, Begin) (PreparedPlan, ChallengeResult, error)
	PrepareResend(context.Context, any, Resend) (PreparedPlan, ChallengeResult, error)
	PrepareConsume(context.Context, any, Confirm) (PreparedPlan, Confirmation, error)
	PrepareCollect(context.Context, any, Collect) (PreparedPlan, ContactValueResult, error)
	Apply(context.Context, PreparedPlan) error
	PreparedProof(PreparedPlan) (Proof, error)
	CurrentIdentity(context.Context, any) (Proof, error)
	CurrentContactProof(context.Context, any, string, string) (Proof, error)
	CurrentContact(context.Context, any, string) (ContactValue, error)
}

// SignedOwnContactAttempt is the optional signed maintenance view of an
// active Attempt. It verifies current request evidence, the applicable floor,
// and the exact open scope and signed session independently of contact/proof
// projection. Call AuthorizeSignedOwnContact before an own read or withdrawal,
// including when no value is present; write selects the writer floor.
// A missing stored session is valid before a signed owner begins a ceremony.
// Mount this view only for a dedicated scope whose qualified writer floor
// excludes old sweepers and whose prior signed session revocations cannot
// have been lost to legacy cleanup. An audited fresh scope or fenced namespace
// can meet this prerequisite. This view cannot reconstruct deleted revocations.
//
// The projection methods disclose only own contact metadata and return zero
// values on errors. A proof expiry is display-only. Callers must use the existing exact CurrentContactProof checks
// before reporting verification=current or granting protected policy authority.
// Expiry alone cannot authorize an OTP ceremony. Projection denial is not
// evidence of any particular proof lifecycle state.
type SignedOwnContactAttempt interface {
	AuthorizeSignedOwnContact(ctx context.Context, evidence any, write bool) error
	CurrentSignedOwnContact(ctx context.Context, evidence any, handle string) (ContactValue, error)
	CurrentSignedOwnContactProofExpiry(ctx context.Context, evidence any, handle, proofID string) (time.Time, error)
}

// SignedContactProofLink is the exact private linkage held by the product.
// It is never decoded from a browser request.
type SignedContactProofLink struct {
	Channel                                 Channel
	ContactHandle, ProofID                  string
	ContactValueGeneration, ProofGeneration int64
}

type SignedContactTerminalStatus string

const (
	SignedContactStatusUnknown SignedContactTerminalStatus = "unknown"
	SignedContactStatusExpired SignedContactTerminalStatus = "expired"
	SignedContactStatusRevoked SignedContactTerminalStatus = "revoked"
)

// SignedContactStatusTrim is a trusted maintenance input. The operator must
// read the current AppRef, policy/retirement generation and exact product
// linkage in the same transaction. Retire requires a closed auth scope and a
// zero deadline. Shortening requires an open scope and the exact nonzero
// effective deadline. Neither branch extends retention. This operation
// trims only the terminal marker. The owner separately coordinates redaction
// of the collected value and fences effective retention before enabling it.
type SignedContactStatusTrim struct {
	Scope, Custody        string
	Link                  SignedContactProofLink
	EffectiveContactUntil time.Time
	Retire                bool
}

// SignedContactStatusAttempt is an optional, same-transaction signed-only
// contract. The product supplies the current effective contact deadline from
// its authoritative policy and current contact row. Attach is valid only on a
// newly prepared signed VerifyContact confirmation, before Apply. Ordinary
// Confirm and replay do not create terminal status evidence.
//
// Status is a private terminal projection. It cannot return current or
// authorize any protected action. Unknown conveys no proof fact. Mount only
// after compatible writers, exact replacement/retirement/shortening cleanup
// and the owning read/write floor have been independently established.
type SignedContactStatusAttempt interface {
	PrepareSignedContactStatus(ctx context.Context, evidence any, preparedConsume PreparedPlan, effectiveContactUntil time.Time) error
	ReadSignedContactTerminalStatus(ctx context.Context, evidence any, link SignedContactProofLink, effectiveContactUntil time.Time) (SignedContactTerminalStatus, error)
	PrepareTrimSignedContactStatus(ctx context.Context, operator any, trim SignedContactStatusTrim) (PreparedPlan, error)
}

// SignedContactValueTrim applies to the exact current signed contact slot,
// whether or not it has a linked proof. The owning operator must read the
// current AppRef, exact linkage, and effective policy or retirement in the
// same transaction before preparing this plan. Retire requires a closed
// scope and a zero deadline. Shortening requires an open scope and a nonzero
// effective deadline. This is an internal maintenance contract.
type SignedContactValueTrim struct {
	Scope, Custody         string
	Channel                Channel
	ContactHandle          string
	ContactValueGeneration int64
	EffectiveContactUntil  time.Time
	Retire                 bool
}

// SignedContactValueRetentionAttempt atomically trims the collected value
// and its current terminal status marker. A future cutoff retains ciphertext
// until due. A due cutoff or retirement redacts it while retaining the slot
// generation and immutable ContactValue.ExpiresAt used by operation replay.
// Mount only after all readers, writers, and sweepers enforce the effective
// cutoff and the product has fenced later policy changes. Older challenge
// ciphertext follows the separate bounded challenge sweep.
type SignedContactValueRetentionAttempt interface {
	PrepareTrimSignedContactValue(ctx context.Context, operator any, trim SignedContactValueTrim) (PreparedPlan, error)
}

// SignedContactResendWitness is private producer authority for the exact
// channel and contact in a fresh, prepared signed Resend. The product must
// compare both generations and the exact handle against its same-attempt row
// before supplying the effective retention deadline.
type SignedContactResendWitness struct {
	Channel                                   Channel
	ContactHandle                             string
	ContactValueGeneration, ContactGeneration int64
}

// SignedContactResendAttempt lets the owner enforce its retention deadline
// before the shared value envelope has been shortened. Both methods require
// the exact live unapplied signed Resend plan. An exact historical replay
// returns a zero witness and has no delivery. Inspecting a fresh witness
// requires a successful limit before Apply. Repeated limits only shorten.
type SignedContactResendAttempt interface {
	PreparedSignedContactResend(prepared PreparedPlan) (SignedContactResendWitness, error)
	LimitPreparedSignedContactResend(prepared PreparedPlan, effectiveContactUntil time.Time) error
}

type Work func(context.Context, Attempt) error

// Producer is the contract-only consumer seam. The application composes its real
// implementation; extensions need no imports of auth/guestverification internals.
type Producer interface {
	Run(context.Context, Work) error
	Begin(context.Context, any, Begin) (ChallengeResult, error)
	Resend(context.Context, any, Resend) (ChallengeResult, error)
	Confirm(context.Context, any, Confirm) (Confirmation, error)
}
