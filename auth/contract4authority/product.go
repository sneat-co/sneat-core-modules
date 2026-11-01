// Copyright 2026 Sneat.app

package contract4authority

import (
	"context"

	"github.com/dal-go/dalgo/dal"
)

// Binding is a persisted source reference, never caller-supplied authority.
type Binding struct {
	AuthorityID string
	BindingID   string
	Revision    int64
}

// BindingAdmission retains the sealed native event during browser consent.
type BindingAdmission interface {
	Admission
	BindingID() string
	Revision() int64
}

// ProductAuthority is a trusted composition port. Current persisted binding
// verification does not create a native actor or confer Space membership.
type ProductAuthority interface {
	AuthorityRealm() string
	FirebaseProject() string
	AuthenticateBrowserAuthority(context.Context, string) (context.Context, context.CancelFunc, error)
	VerifyProductBinding(context.Context, dal.ReadSession, Binding) error
}
