// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dal-go/dalgo/dal"
)

// ErrAdmissionAuthority is a safe refusal: no callback error or scope is exposed.
var ErrAdmissionAuthority = errors.New("aicloud: current admission authority unavailable")

// AdmissionAuthority checks current payer/project authority in the owning admission
// transaction, before replay or counters. It must re-read mutable permission and
// paid-through evidence; prior resolution and accounting time are not authority.
// Implementations receive only reads and must not perform external side effects.
type AdmissionAuthority interface {
	AuthorizeAIAdmission(context.Context, dal.ReadTransaction, AdmissionAuthorityInput) error
}

// AdmissionAuthorityInput contains copied identities, never client project hints.
// ScopeID is resolved by trusted server composition. ObservedAt is the fresh,
// unrounded UTC clock in this transaction attempt, independent of AdmitRequest.Now.
type AdmissionAuthorityInput struct {
	Product, UserID, AccountID, CallID, QuestionKey, ScopeID string
	Kind                                                     CallKind
	ObservedAt                                               time.Time
}

// AdmissionAuthorityStore is an optional hard prerequisite, including observe/off
// modes. Wrappers must forward this marker; they must not hide required authority.
type AdmissionAuthorityStore interface {
	RequiresAdmissionAuthority() bool
}

// RequiresAdmissionAuthority distinguishes opted-in stores from legacy callers.
func RequiresAdmissionAuthority(store QuestionStore) bool {
	required, ok := store.(AdmissionAuthorityStore)
	return ok && required.RequiresAdmissionAuthority()
}

// ValidAdmissionIdentity accepts nonempty opaque server identities without
// whitespace/control characters. It does not infer payer or project permissions.
func ValidAdmissionIdentity(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}
