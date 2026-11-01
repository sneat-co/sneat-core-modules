// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// GetProductDelegationInSession is used only by the owning bound bundle's
// shared-snapshot Read. It performs no independent transaction or SDK I/O.
func (s *Store) GetProductDelegationInSession(ctx context.Context, reader dal.ReadSession, digest string) (sneatauth.ProductDelegation, error) {
	if s == nil || s.authority == nil || ctx == nil || ctx.Err() != nil || nilAuthorityPort(reader) || !sneatauth.ValidProductDelegationDigest(digest) {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	value, err := get[sneatauth.ProductDelegation](ctx, reader, productKey(digest))
	if err != nil {
		return sneatauth.ProductDelegation{}, err
	}
	if value.Digest != digest || value.ActiveAt(s.now()) != nil {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	id, web := strings.CutPrefix(value.SourceID, "web:")
	if !validSourceID(id) {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	var source authoritySource
	if web {
		code, loadErr := get[dbo4oauth.AuthorizationCode](ctx, reader, authorizationCodeKey(id))
		if loadErr != nil {
			return sneatauth.ProductDelegation{}, loadErr
		}
		if code.Validate() != nil || !sourceConsumed(code.CreatedAt, code.ExpiresAt, code.ConsumedAt, code.RevokedAt, code.CredentialDigest, value) {
			return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
		}
		source = codeAuthority(code)
	} else {
		device, loadErr := get[dbo4oauth.DeviceAuthorization](ctx, reader, deviceKey(id))
		if loadErr != nil {
			return sneatauth.ProductDelegation{}, loadErr
		}
		if device.Validate() != nil || device.Status != dbo4oauth.StatusConsumed || device.DecidedAt == nil || device.ConsumedAt == nil ||
			device.DecidedAt.Before(device.CreatedAt) || device.ConsumedAt.Before(*device.DecidedAt) || value.IssuedAt.Before(*device.DecidedAt) ||
			!sourceConsumed(device.CreatedAt, device.ExpiresAt, device.ConsumedAt, device.RevokedAt, device.CredentialDigest, value) {
			return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
		}
		source = deviceAuthority(device)
	}
	if source.family != value.Family || source.issuer != value.Issuer || source.project != value.FirebaseProject || source.tenant != value.FirebaseTenant ||
		source.user != value.UserID || source.client != value.ClientID || source.audience != value.Audience || source.product != value.Product || !slices.Equal(source.scopes, value.Scopes) {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	if err = s.verifySourceBinding(ctx, reader, source); err != nil || ctx.Err() != nil || value.ActiveAt(s.now()) != nil {
		return sneatauth.ProductDelegation{}, facade4oauth.ErrInvalidGrant
	}
	return value.Clone(), nil
}

func validSourceID(value string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(decoded) == 32 && base64.RawURLEncoding.EncodeToString(decoded) == value
}

func sourceConsumed(created, expires time.Time, consumed, revoked *time.Time, digest string, value sneatauth.ProductDelegation) bool {
	return consumed != nil && revoked == nil && digest == value.Digest && !value.IssuedAt.Before(created) && !consumed.Before(value.IssuedAt) && consumed.Before(expires)
}
