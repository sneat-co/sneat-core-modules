// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A login that ends in ErrAccountEmailUnconfirmed must leave no link, user
// record, membership or sign-in code behind.
func TestLoginWithUnconfirmedAccountEmailChangesNothing(t *testing.T) {
	refusal := fmt.Errorf("host directory: %w", ErrAccountEmailUnconfirmed)
	for name, users := range map[string]*errorUsers{
		"existing account":             {findErr: refusal},
		"account created concurrently": {createErr: refusal},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.save(t, "uid-owner", "space_acme", "acme.test")
			f.activate(t, "uid-owner", "space_acme")
			if users.createErr != nil {
				f.users.byEmail = map[string]string{} // not there yet at the lookup
			}
			users.UserDirectory = f.users
			f.service.options.Users = users

			login, err := f.service.StartLogin(context.Background(), "alice@acme.test")
			require.NoError(t, err)
			result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, login.AuthorizationURL), "code")

			require.ErrorIs(t, err, ErrAccountEmailUnconfirmed)
			assert.Empty(t, result)
			assert.Zero(t, f.users.created)
			assert.Empty(t, f.store.identities)
			assert.Empty(t, f.sneatUsers.ensured)
			assert.Empty(t, f.memberships.members)
			assert.Empty(t, f.store.exchanges)
		})
	}
}
