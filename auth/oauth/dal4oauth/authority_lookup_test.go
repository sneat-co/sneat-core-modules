// Copyright 2026 Sneat.app

package dal4oauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func ownedSourceID(value byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{value}, 32))
}

// Sources are seeded as already natively approved to isolate joined lookup
// fault controls. Actual native admission is covered by authority's HTTP test.
func boundLookupFixture(t *testing.T, web bool) (*Store, dal.DB, string, sneatauth.ProductDelegation) {
	return boundSourceFixture(t, web, true)
}

func boundSourceFixture(t *testing.T, web, issue bool) (*Store, dal.DB, string, sneatauth.ProductDelegation) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	now := time.Now().Truncate(time.Microsecond).UTC()
	store, err := NewAuthorityProductStore(db, ownedAuthorityPort{}, func() time.Time { return now })
	require.NoError(t, err)
	id := ownedSourceID(61)
	candidate := facade4oauth.ProductIssuance{Digest: strings.Repeat("a", 64), Issuer: store.authorityRealm, FirebaseProject: store.authorityProject, IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	if web {
		code := dbo4oauth.AuthorizationCode{AuthorityBindingVersion: 1, AuthorityBindingID: "owned-binding", AuthorityBindingRevision: 1,
			CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: store.authorityRealm, FirebaseProject: store.authorityProject,
			ClientID: const4oauth.ClientIDDataTugAuthorityWeb, Audience: const4oauth.ClientIDDataTugAuthorityWeb, Product: "datatug", UserID: "owned-authority", Scopes: []string{"openid"},
			RedirectURI: "https://datatug.app/auth/callback", CodeChallenge: "owned-pkce-challenge", CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute)}
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, newRecord(authorizationCodeKey(id), &code))
		}))
		if !issue {
			return store, db, id, productPrincipal(candidate, "web:"+id, code.UserID, code.ClientID, code.Audience, code.Product, code.Scopes)
		}
		value, err := store.ExchangeProductCode(context.Background(), id, code.ClientID, code.RedirectURI, code.CodeChallenge, candidate)
		require.NoError(t, err)
		return store, db, id, value
	}
	device := dbo4oauth.DeviceAuthorization{AuthorityBindingVersion: 1, AuthorityBindingID: "owned-binding", AuthorityBindingRevision: 1,
		CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: store.authorityRealm, FirebaseProject: store.authorityProject,
		ClientID: const4oauth.ClientIDDataTugAuthorityCLI, Audience: const4oauth.ClientIDDataTugAuthorityCLI, Product: "datatug", UserID: "owned-authority", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusApproved, PollIntervalSeconds: 5, CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), DecidedAt: &now}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, newRecord(deviceKey(id), &device))
	}))
	if !issue {
		return store, db, id, productPrincipal(candidate, id, device.UserID, device.ClientID, device.Audience, device.Product, device.Scopes)
	}
	value, outcome, err := store.ExchangeProductDevice(context.Background(), id, device.ClientID, candidate)
	require.NoError(t, err)
	require.Equal(t, facade4oauth.DeviceExchangeReady, outcome)
	return store, db, id, value
}

func TestAuthorityLookupJoinsExactSourceAndFailsClosed(t *testing.T) {
	for _, web := range []bool{false, true} {
		for _, failure := range []string{"missing credential", "digest mismatch", "expired", "malformed source ID", "missing source", "source consumed digest", "source tuple", "source old version", "binding unavailable"} {
			t.Run(strings.Join([]string{map[bool]string{false: "device", true: "code"}[web], failure}, "/"), func(t *testing.T) {
				store, db, id, value := boundLookupFixture(t, web)
				_, err := store.GetProductDelegation(context.Background(), value.Digest)
				require.NoError(t, err)
				keyDigest := value.Digest
				switch failure {
				case "missing credential":
					keyDigest = strings.Repeat("b", 64)
				case "digest mismatch":
					value.Digest = strings.Repeat("b", 64)
				case "expired":
					store.now = func() time.Time { return value.ExpiresAt }
				case "malformed source ID":
					value.SourceID = "not-a-source-key"
				case "missing source":
					value.SourceID = ownedSourceID(62)
					if web {
						value.SourceID = "web:" + value.SourceID
					}
				case "binding unavailable":
					store.authority = ownedAuthorityPort{fail: facade4oauth.ErrInvalidGrant}
				default:
					require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						if web {
							code, err := get[dbo4oauth.AuthorizationCode](ctx, tx, authorizationCodeKey(id))
							if err != nil {
								return err
							}
							switch failure {
							case "source consumed digest":
								code.CredentialDigest = strings.Repeat("c", 64)
							case "source tuple":
								code.UserID = "different-user"
							case "source old version":
								code.AuthorityBindingVersion = 0
							}
							return tx.Set(ctx, newRecord(authorizationCodeKey(id), &code))
						}
						device, err := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(id))
						if err != nil {
							return err
						}
						switch failure {
						case "source consumed digest":
							device.CredentialDigest = strings.Repeat("c", 64)
						case "source tuple":
							device.UserID = "different-user"
						case "source old version":
							device.AuthorityBindingVersion = 0
						}
						return tx.Set(ctx, newRecord(deviceKey(id), &device))
					}))
				}
				if failure != "missing credential" {
					require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						return tx.Set(ctx, newRecord(productKey(keyDigest), &value))
					}))
				}
				result, err := store.GetProductDelegation(context.Background(), keyDigest)
				require.Error(t, err)
				require.Empty(t, result.UserID)
			})
		}
	}
	store, db, _, value := boundLookupFixture(t, false)
	ordinary, err := NewStore(db)
	require.NoError(t, err)
	_, err = ordinary.GetProductDelegation(context.Background(), value.Digest)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	_, err = ordinary.GetProductDelegationInSession(context.Background(), db, value.Digest)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	_, err = store.GetProductDelegationInSession(context.Background(), nil, value.Digest)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	require.True(t, store.credentialMode(value))
	value.Audience = const4oauth.ClientIDDataTugCLI
	require.False(t, store.credentialMode(value))
	// A mode-mismatched logout is unknown/no-op and cannot alter the other
	// mode's live credential, even with its secret bearer in hand.
	require.NoError(t, ordinary.RevokeProductDelegation(context.Background(), value.Digest, store.authorityRealm, store.authorityProject, ""))
	current, err := get[sneatauth.ProductDelegation](context.Background(), db, productKey(value.Digest))
	require.NoError(t, err)
	require.Nil(t, current.RevokedAt)
}

func TestAuthorityExchangeRejectsOldBindingAndInconsistentConsentBeforeInsert(t *testing.T) {
	for _, web := range []bool{false, true} {
		for _, failure := range []string{"old version", "binding unavailable", "issued before source", "missing decision time"} {
			if web && failure == "missing decision time" {
				continue
			}
			t.Run(map[bool]string{false: "device", true: "code"}[web]+"/"+failure, func(t *testing.T) {
				store, db, id, old := boundLookupFixture(t, web)
				candidate := facade4oauth.ProductIssuance{Digest: strings.Repeat("b", 64), Issuer: store.authorityRealm, FirebaseProject: store.authorityProject, IssuedAt: store.now(), ExpiresAt: store.now().Add(time.Hour)}
				if failure == "binding unavailable" {
					store.authority = ownedAuthorityPort{fail: errProductStoreFailure}
				}
				if web {
					code, err := get[dbo4oauth.AuthorizationCode](context.Background(), db, authorizationCodeKey(id))
					require.NoError(t, err)
					code.ConsumedAt, code.CredentialDigest = nil, ""
					if failure == "old version" {
						code.AuthorityBindingVersion = 0
					}
					if failure == "issued before source" {
						candidate.IssuedAt = code.CreatedAt.Add(-time.Second)
						candidate.ExpiresAt = candidate.IssuedAt.Add(time.Hour)
					}
					require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						return tx.Set(ctx, newRecord(authorizationCodeKey(id), &code))
					}))
					value, err := store.ExchangeProductCode(context.Background(), id, code.ClientID, code.RedirectURI, code.CodeChallenge, candidate)
					require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
					require.Empty(t, value.UserID)
					current, err := get[dbo4oauth.AuthorizationCode](context.Background(), db, authorizationCodeKey(id))
					require.NoError(t, err)
					require.Equal(t, code, current)
				} else {
					device, err := get[dbo4oauth.DeviceAuthorization](context.Background(), db, deviceKey(id))
					require.NoError(t, err)
					device.Status, device.ConsumedAt, device.CredentialDigest = dbo4oauth.StatusApproved, nil, ""
					if failure == "old version" {
						device.AuthorityBindingVersion = 0
					}
					if failure == "missing decision time" {
						device.DecidedAt = nil
					}
					if failure == "issued before source" {
						candidate.IssuedAt = device.CreatedAt.Add(-time.Second)
						candidate.ExpiresAt = candidate.IssuedAt.Add(time.Hour)
					}
					require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						return tx.Set(ctx, newRecord(deviceKey(id), &device))
					}))
					value, outcome, err := store.ExchangeProductDevice(context.Background(), id, device.ClientID, candidate)
					require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
					require.Equal(t, facade4oauth.DeviceExchangeInvalid, outcome)
					require.Empty(t, value.UserID)
					current, err := get[dbo4oauth.DeviceAuthorization](context.Background(), db, deviceKey(id))
					require.NoError(t, err)
					require.Equal(t, device, current)
				}
				exists, err := db.Exists(context.Background(), productKey(candidate.Digest))
				require.NoError(t, err)
				require.False(t, exists)
				exists, err = db.Exists(context.Background(), productKey(old.Digest))
				require.NoError(t, err)
				require.True(t, exists)
			})
		}
	}
}
