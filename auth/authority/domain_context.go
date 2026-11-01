// Copyright 2026 Sneat.app

package authority

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-go-core/facade"
)

var _ contract4authority.Admission = VerifiedAuthority{}

func (a VerifiedAuthority) InviteGate() string { return a.owner.InviteGate() }

func (a VerifiedAuthority) VerifyCurrent(ctx context.Context, reader dal.ReadSession) error {
	return a.owner.VerifyInSession(ctx, reader, a)
}

// DomainContext bounds the entire normal domain transaction to the original
// native event, token, and request lifetime. Its caller must defer cleanup.
// Domain mutations still recheck the binding inside their transaction; context
// construction alone does not authorize a mutation or any Space access.
// It deliberately preserves the host authentication token and native UID.
// Callers must use closed product routes; this context must never be used to
// admit product credentials to generic account-linking or token-minting routes.
func (s *Service) DomainContext(ctx context.Context, actor VerifiedAuthority) (facade.ContextWithUser, context.CancelFunc, error) {
	if s == nil || actor.owner != s || actor.original == nil || actor.original.Err() != nil || !s.validNative(ctx, actor.native) || !s.config.Now().Before(actor.ValidUntil()) {
		return nil, nil, ErrDenied
	}
	bounded, cancel := context.WithDeadline(ctx, actor.ValidUntil())
	stop := context.AfterFunc(actor.original, cancel)
	cleanup := func() { stop(); cancel() }
	admitted := contract4authority.WithAdmission(facade.WithSneatDB(bounded, s.config.DB), actor)
	return facade.NewContextWithUserID(admitted, actor.AuthorityID()), cleanup, nil
}
