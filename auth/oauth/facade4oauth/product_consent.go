package facade4oauth

import (
	"context"
	"strings"
	"time"
)

type productConsentKey struct{}
type productConsent struct {
	userID, issuer, project string
	until                   time.Time
}

// AuthenticateBrowserContext preserves the original ordinary-product consent
// deadline through its writes. Legacy callers keep their existing context.
func (s *Service) AuthenticateBrowserContext(ctx context.Context, bearer string) (context.Context, string, context.CancelFunc, error) {
	identity, err := s.verifier.VerifyIDToken(ctx, bearer)
	if err != nil || strings.TrimSpace(identity.UserID) == "" {
		return nil, "", nil, ErrInvalidGrant
	}
	if s.product == nil || s.product.authorityRealm != "" {
		return ctx, identity.UserID, func() {}, nil
	}
	until := identity.ConsentValidUntil
	if ctx == nil || ctx.Err() != nil || until.IsZero() || !s.config.Now().Before(until) {
		return nil, "", nil, ErrInvalidGrant
	}
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	bounded, cancel := context.WithDeadline(ctx, until)
	bound := productConsent{userID: identity.UserID, issuer: s.product.issuer, project: s.product.project, until: until}
	return context.WithValue(bounded, productConsentKey{}, bound), identity.UserID, cancel, nil
}

// ValidateProductConsentContext accepts only this package's sealed browser
// context. Empty expected issuer/project are used for transaction entry before
// the source is loaded; every source write also checks its exact issuer/project.
func ValidateProductConsentContext(ctx context.Context, userID, issuer, project string, now time.Time) error {
	if ctx == nil || ctx.Err() != nil {
		return ErrInvalidGrant
	}
	bound, ok := ctx.Value(productConsentKey{}).(productConsent)
	deadline, bounded := ctx.Deadline()
	if !ok || !bounded || bound.userID == "" || userID != bound.userID || bound.issuer == "" || bound.project == "" ||
		(issuer != "" && issuer != bound.issuer) || (project != "" && project != bound.project) || bound.until.IsZero() ||
		!now.Before(bound.until) || deadline.After(bound.until) {
		return ErrInvalidGrant
	}
	return nil
}

func (s *Service) validateOrdinaryConsent(ctx context.Context, userID string) error {
	if s.product == nil || s.product.authorityRealm != "" {
		return nil
	}
	return ValidateProductConsentContext(ctx, userID, s.product.issuer, s.product.project, s.config.Now())
}
