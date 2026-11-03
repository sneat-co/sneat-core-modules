package dal4oauth

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

const productDelegationsCollection = "productDelegations"

// NewProductStore supplies the trusted clock for transaction-time validation.
// The production default remains NewStore's time.Now. No routes are installed.
func NewProductStore(db dal.DB, now func() time.Time) (*Store, error) {
	store, err := NewStore(db)
	if err != nil {
		return nil, err
	}
	if now == nil {
		return nil, errors.New("product OAuth clock is required")
	}
	store.now = now
	store.productConsentRequired = true
	return store, nil
}

func (s *Store) ExchangeProductDevice(ctx context.Context, id, client string, candidate facade4oauth.ProductIssuance) (principal sneatauth.ProductDelegation, outcome facade4oauth.DeviceExchangeOutcome, err error) {
	outcome = facade4oauth.DeviceExchangeInvalid
	if s.authority != nil && !validSourceID(id) {
		return principal, outcome, facade4oauth.ErrInvalidGrant
	}
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Reset callback outputs: a transaction retry must not retain a prior
		// callback's ready result after the source has changed.
		principal = sneatauth.ProductDelegation{}
		outcome = facade4oauth.DeviceExchangeInvalid
		authorization, getErr := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(id))
		if getErr != nil {
			return getErr
		}
		now := s.now().UTC()
		if guardErr := s.guardDevice(authorization, authorization.Status != dbo4oauth.StatusPending); guardErr != nil {
			return guardErr
		}
		if authorization.Validate() != nil || !productSourceMatches(authorization.CredentialFamily, authorization.CredentialIssuer, authorization.FirebaseProject, authorization.FirebaseTenant, candidate) ||
			authorization.ClientID != client || authorization.CredentialDigest != "" || authorization.ConsumedAt != nil || authorization.RevokedAt != nil {
			return facade4oauth.ErrInvalidGrant
		}
		if !now.Before(authorization.ExpiresAt) {
			outcome = facade4oauth.DeviceExchangeExpired
			return nil
		}
		switch authorization.Status {
		case dbo4oauth.StatusPending:
			outcome = facade4oauth.DeviceExchangePending
			if authorization.LastPollAt != nil && now.Before(authorization.LastPollAt.Add(time.Duration(authorization.PollIntervalSeconds)*time.Second)) {
				authorization.PollIntervalSeconds = min(60, authorization.PollIntervalSeconds+5)
				outcome = facade4oauth.DeviceExchangeSlowDown
			}
			authorization.LastPollAt = timePointer(now)
			return tx.Set(ctx, newRecord(deviceKey(id), &authorization))
		case dbo4oauth.StatusDenied:
			outcome = facade4oauth.DeviceExchangeDenied
			return nil
		case dbo4oauth.StatusApproved:
		default:
			return facade4oauth.ErrInvalidGrant
		}
		if bindingErr := s.verifySourceBinding(ctx, tx, deviceAuthority(authorization)); bindingErr != nil {
			return bindingErr
		}
		if s.authority != nil && (authorization.DecidedAt == nil || candidate.IssuedAt.Before(authorization.CreatedAt) || candidate.IssuedAt.Before(*authorization.DecidedAt)) {
			return facade4oauth.ErrInvalidGrant
		}
		value := productPrincipal(candidate, id, authorization.UserID, authorization.ClientID, authorization.Audience, authorization.Product, authorization.Scopes)
		if value.ActiveAt(now) != nil {
			return facade4oauth.ErrInvalidGrant
		}
		if insertErr := tx.Insert(ctx, newRecord(productKey(value.Digest), &value)); insertErr != nil {
			return insertErr
		}
		authorization.Status = dbo4oauth.StatusConsumed
		authorization.ConsumedAt = timePointer(now)
		authorization.CredentialDigest = value.Digest
		if setErr := tx.Set(ctx, newRecord(deviceKey(id), &authorization)); setErr != nil {
			return setErr
		}
		principal, outcome = value.Clone(), facade4oauth.DeviceExchangeReady
		return nil
	})
	if err != nil {
		principal = sneatauth.ProductDelegation{}
	}
	return
}

func (s *Store) ExchangeProductCode(ctx context.Context, id, client, redirect, challenge string, candidate facade4oauth.ProductIssuance) (principal sneatauth.ProductDelegation, err error) {
	if s.authority != nil && !validSourceID(id) {
		return principal, facade4oauth.ErrInvalidGrant
	}
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		principal = sneatauth.ProductDelegation{}
		code, getErr := get[dbo4oauth.AuthorizationCode](ctx, tx, authorizationCodeKey(id))
		if getErr != nil {
			return getErr
		}
		if bindingErr := s.verifySourceBinding(ctx, tx, codeAuthority(code)); bindingErr != nil {
			return bindingErr
		}
		if s.authority != nil && candidate.IssuedAt.Before(code.CreatedAt) {
			return facade4oauth.ErrInvalidGrant
		}
		now := s.now().UTC()
		if code.Validate() != nil || !productSourceMatches(code.CredentialFamily, code.CredentialIssuer, code.FirebaseProject, code.FirebaseTenant, candidate) ||
			code.ClientID != client || code.RedirectURI != redirect || !hmac.Equal([]byte(code.CodeChallenge), []byte(challenge)) ||
			code.ConsumedAt != nil || code.RevokedAt != nil || code.CredentialDigest != "" || !now.Before(code.ExpiresAt) {
			return facade4oauth.ErrInvalidGrant
		}
		value := productPrincipal(candidate, "web:"+id, code.UserID, code.ClientID, code.Audience, code.Product, code.Scopes)
		if value.ActiveAt(now) != nil {
			return facade4oauth.ErrInvalidGrant
		}
		if insertErr := tx.Insert(ctx, newRecord(productKey(value.Digest), &value)); insertErr != nil {
			return insertErr
		}
		code.ConsumedAt = timePointer(now)
		code.CredentialDigest = value.Digest
		if setErr := tx.Set(ctx, newRecord(authorizationCodeKey(id), &code)); setErr != nil {
			return setErr
		}
		principal = value.Clone()
		return nil
	})
	if err != nil {
		principal = sneatauth.ProductDelegation{}
	}
	return
}

func productSourceMatches(family sneatauth.CredentialFamily, issuer, project, tenant string, candidate facade4oauth.ProductIssuance) bool {
	return family == sneatauth.ProductDelegationFamily && issuer == candidate.Issuer && project == candidate.FirebaseProject && tenant == ""
}

func productPrincipal(candidate facade4oauth.ProductIssuance, source, user, client, audience, product string, scopes []string) sneatauth.ProductDelegation {
	return sneatauth.ProductDelegation{Family: sneatauth.ProductDelegationFamily, Digest: candidate.Digest,
		Issuer: candidate.Issuer, FirebaseProject: candidate.FirebaseProject, UserID: user, ClientID: client, Audience: audience,
		Product: product, Scopes: append([]string(nil), scopes...), SourceID: source, IssuedAt: candidate.IssuedAt, ExpiresAt: candidate.ExpiresAt}
}

// GetProductDelegation returns detached current state; callers must validate
// the configured realm and current expiry after I/O and apply a route policy.
func (s *Store) GetProductDelegation(ctx context.Context, digest string) (sneatauth.ProductDelegation, error) {
	if s == nil || ctx == nil || ctx.Err() != nil || !sneatauth.ValidProductDelegationDigest(digest) {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	if s.authority != nil {
		var value sneatauth.ProductDelegation
		err := s.db.RunReadonlyTransaction(ctx, func(ctx context.Context, reader dal.ReadTransaction) error {
			var err error
			value, err = s.GetProductDelegationInSession(ctx, reader, digest)
			return err
		})
		if err != nil {
			return sneatauth.ProductDelegation{}, err
		}
		return value, nil
	}
	value, err := get[sneatauth.ProductDelegation](ctx, s.db, productKey(digest))
	if err == nil && !s.credentialMode(value) {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	return value.Clone(), err
}

// RevokeProductDelegation is the deliberate inactive-token protocol exception.
// Unknown, expired and already revoked credentials succeed without conferring
// access. Store failures are never disguised as successful revocation.
func (s *Store) RevokeProductDelegation(ctx context.Context, digest, issuer, project, client string) error {
	if !sneatauth.ValidProductDelegationDigest(digest) || sneatauth.ValidateProductDelegationRealm(issuer, project, "") != nil || strings.TrimSpace(client) != client {
		return facade4oauth.ErrInvalidGrant
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		value, err := get[sneatauth.ProductDelegation](ctx, tx, productKey(digest))
		if errors.Is(err, facade4oauth.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Credentials outside this mode are unknown to this logout endpoint.
		// The inactive-token exception grants no access and must not mutate an
		// ordinary product's credential through the mapped protocol or vice versa.
		if !s.credentialMode(value) {
			return nil
		}
		if value.Validate() != nil || value.Digest != digest || value.Issuer != issuer || value.FirebaseProject != project ||
			(client != "" && value.ClientID != client) {
			return facade4oauth.ErrInvalidGrant
		}
		if value.RevokedAt != nil {
			return nil
		}
		now := s.now().UTC()
		if now.Before(value.IssuedAt) {
			return facade4oauth.ErrInvalidGrant
		}
		value.RevokedAt = timePointer(now)
		return tx.Set(ctx, newRecord(productKey(digest), &value))
	})
}

func productKey(digest string) *record.Key {
	return record.NewKeyWithParentAndID(authRootKey(), productDelegationsCollection, digest)
}
