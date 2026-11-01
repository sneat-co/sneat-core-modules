// Copyright 2026 Sneat.app

package authority

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

var _ contract4authority.ProductAuthority = (*Service)(nil)
var _ contract4authority.BindingAdmission = VerifiedAuthority{}

func (s *Service) AuthorityRealm() string {
	if s == nil {
		return ""
	}
	return s.config.AuthorityRealm
}

func (s *Service) FirebaseProject() string {
	if s == nil {
		return ""
	}
	return s.config.FirebaseProject
}

// AuthenticateBrowserAuthority resolves existing enrollment only. Native proof
// remains fresh; product credentials cannot create this admission context.
func (s *Service) AuthenticateBrowserAuthority(ctx context.Context, bearer string) (context.Context, context.CancelFunc, error) {
	actor, err := s.Resolve(ctx, bearer)
	if err != nil {
		return nil, nil, err
	}
	return s.DomainContext(ctx, actor)
}

// VerifyProductBinding checks current persisted authority on the caller's read
// session. It deliberately does not pretend the enrollment event is fresh.
// Credential expiry, source binding and domain access are independent checks.
func (s *Service) VerifyProductBinding(ctx context.Context, reader dal.ReadSession, expected contract4authority.Binding) error {
	if s == nil || ctx == nil || ctx.Err() != nil || nilPort(reader) || !randomID(expected.AuthorityID, "da1_") || !randomID(expected.BindingID, "ab1_") || expected.Revision <= 0 {
		return ErrDenied
	}
	var claim reverseClaim
	if err := reader.Get(ctx, newRecord(authKey("authorityPrincipals", expected.AuthorityID), &claim)); err != nil {
		return readError(err)
	}
	if claim.Version != 1 || !sneatauth.ValidProductDelegationDigest(claim.Key) {
		return ErrDenied
	}
	b, err := s.loadBindingInSession(ctx, reader, claim.Key)
	if err != nil {
		return err
	}
	if ctx.Err() != nil || b.AuthorityID != expected.AuthorityID || b.BindingID != expected.BindingID || b.Revision != expected.Revision {
		return ErrDenied
	}
	return nil
}
