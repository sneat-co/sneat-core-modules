// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

func issueBoundCandidate(store *Store, id string, template sneatauth.ProductDelegation, digest string) (sneatauth.ProductDelegation, error) {
	candidate := facade4oauth.ProductIssuance{Digest: digest, Issuer: template.Issuer, FirebaseProject: template.FirebaseProject, IssuedAt: template.IssuedAt, ExpiresAt: template.ExpiresAt}
	if strings.HasPrefix(template.SourceID, "web:") {
		return store.ExchangeProductCode(context.Background(), id, template.ClientID, "https://datatug.app/auth/callback", "owned-pkce-challenge", candidate)
	}
	value, _, err := store.ExchangeProductDevice(context.Background(), id, template.ClientID, candidate)
	return value, err
}

func TestAuthorityAtomicRetryAndResponseLossDoNotIssueTwice(t *testing.T) {
	for _, web := range []bool{false, true} {
		for _, failure := range []string{"retry unchanged", "binding changed on retry", "commit before error"} {
			t.Run(map[bool]string{false: "device", true: "code"}[web]+"/"+failure, func(t *testing.T) {
				store, raw, id, template := boundSourceFixture(t, web, false)
				fault := &productDBFault{DB: raw}
				store.db = fault
				switch failure {
				case "retry unchanged":
					fault.retry = true
				case "binding changed on retry":
					fault.retry = true
					fault.afterRollback = func() { store.authority = ownedAuthorityPort{fail: errProductStoreFailure} }
				case "commit before error":
					fault.afterCommit = true
				}
				value, err := issueBoundCandidate(store, id, template, template.Digest)
				if failure == "retry unchanged" {
					require.NoError(t, err)
					require.Equal(t, template.UserID, value.UserID)
				} else {
					require.Error(t, err)
					require.Empty(t, value.UserID)
				}
				exists, lookupErr := raw.Exists(context.Background(), productKey(template.Digest))
				require.NoError(t, lookupErr)
				require.Equal(t, failure != "binding changed on retry", exists)
				if web {
					source, e := get[dbo4oauth.AuthorizationCode](context.Background(), raw, authorizationCodeKey(id))
					require.NoError(t, e)
					require.Equal(t, exists, source.ConsumedAt != nil)
					if exists {
						require.Equal(t, template.Digest, source.CredentialDigest)
					}
				} else {
					source, e := get[dbo4oauth.DeviceAuthorization](context.Background(), raw, deviceKey(id))
					require.NoError(t, e)
					require.Equal(t, exists, source.Status == dbo4oauth.StatusConsumed)
					if exists {
						require.Equal(t, template.Digest, source.CredentialDigest)
					}
				}
				fault.afterCommit = false
				store.authority = ownedAuthorityPort{}
				second := strings.Repeat("b", 64)
				if exists {
					value, err = issueBoundCandidate(store, id, template, second)
					require.Error(t, err)
					require.Empty(t, value.UserID)
					exists, lookupErr = raw.Exists(context.Background(), productKey(second))
					require.NoError(t, lookupErr)
					require.False(t, exists)
				}
			})
		}
	}
}

func TestAuthorityAtomicConcurrentExchangeHasOneWinner(t *testing.T) {
	for _, web := range []bool{false, true} {
		t.Run(map[bool]string{false: "device", true: "code"}[web], func(t *testing.T) {
			store, raw, id, template := boundSourceFixture(t, web, false)
			type result struct {
				value sneatauth.ProductDelegation
				err   error
			}
			results := make(chan result, 2)
			var wg sync.WaitGroup
			for _, digest := range []string{strings.Repeat("b", 64), strings.Repeat("c", 64)} {
				wg.Add(1)
				go func(d string) {
					defer wg.Done()
					v, e := issueBoundCandidate(store, id, template, d)
					results <- result{v, e}
				}(digest)
			}
			wg.Wait()
			close(results)
			winners := 0
			for r := range results {
				if r.err == nil {
					winners++
					require.Equal(t, template.UserID, r.value.UserID)
				} else {
					require.Empty(t, r.value.UserID)
				}
			}
			require.Equal(t, 1, winners)
			stored := 0
			for _, digest := range []string{strings.Repeat("b", 64), strings.Repeat("c", 64)} {
				exists, e := raw.Exists(context.Background(), productKey(digest))
				require.NoError(t, e)
				if exists {
					stored++
				}
			}
			require.Equal(t, 1, stored)
		})
	}
}
