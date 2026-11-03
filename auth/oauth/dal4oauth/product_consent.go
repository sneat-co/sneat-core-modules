package dal4oauth

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
)

// ProductConsentRequired exposes the immutable ordinary-product store mode.
// Legacy and reserved-authority stores retain their separate protocols.
func (s *Store) ProductConsentRequired() bool {
	return s != nil && s.productConsentRequired && s.authority == nil
}
func (s *Store) checkProductConsent(ctx context.Context, userID, issuer, project string) error {
	if !s.ProductConsentRequired() {
		return nil
	}
	return facade4oauth.ValidateProductConsentContext(ctx, userID, issuer, project, s.now())
}

// Once a source is loaded, missing selectors must never turn exact scope
// validation back into the pre-read transaction-entry check.
func (s *Store) checkProductConsentSource(ctx context.Context, userID, issuer, project string) error {
	if s.ProductConsentRequired() && (issuer == "" || project == "") {
		return facade4oauth.ErrInvalidGrant
	}
	return s.checkProductConsent(ctx, userID, issuer, project)
}

func (s *Store) productConsentTransaction(ctx context.Context, userID, issuer, project string, work dal.RWTxWorker) error {
	if err := s.checkProductConsent(ctx, userID, issuer, project); err != nil {
		return err
	}
	err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := s.checkProductConsent(ctx, userID, issuer, project); err != nil {
			return err
		}
		if err := work(ctx, tx); err != nil {
			return err
		}
		return s.checkProductConsent(ctx, userID, issuer, project)
	})
	if err != nil {
		return err
	}
	// A deadline crossed after commit is not a known-success response or proof
	// that a completed native commit was rolled back.
	return s.checkProductConsent(ctx, userID, issuer, project)
}
