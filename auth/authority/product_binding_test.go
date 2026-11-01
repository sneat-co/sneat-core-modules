// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/stretchr/testify/require"
)

func TestAuthorityProductBindingDoesNotInventFreshNativeProof(t *testing.T) {
	s, db, n := fixture(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	expected := contract4authority.Binding{AuthorityID: a.AuthorityID(), BindingID: a.BindingID(), Revision: a.Revision()}
	require.NoError(t, s.VerifyProductBinding(context.Background(), db, expected))
	require.Equal(t, s.config.AuthorityRealm, s.AuthorityRealm())
	require.Equal(t, s.config.FirebaseProject, s.FirebaseProject())
	ctx, cleanup, err := s.AuthenticateBrowserAuthority(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	admission, ok := contract4authority.FromContext(ctx)
	require.True(t, ok)
	require.Equal(t, a.AuthorityID(), admission.AuthorityID())
	cleanup()

	// Binding liveness is not the enrollment event's native freshness. An
	// active one-hour product reader must check its own credential separately.
	later := n.AuthTime.Add(6 * time.Minute)
	s.config.Now = func() time.Time { return later }
	require.NoError(t, s.VerifyProductBinding(context.Background(), db, expected))
	_, _, err = s.AuthenticateBrowserAuthority(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)

	b := loadBinding(t, s, db, n.Subject)
	b.Status = "revoked"
	put(t, db, authKey("authorityBindings", s.bindingID(n.Subject)), &b)
	require.Equal(t, ErrDenied, s.VerifyProductBinding(context.Background(), db, expected))
}

func TestAuthorityProductBindingMalformedCurrentAndUnavailableProof(t *testing.T) {
	s, db, _ := fixture(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	valid := contract4authority.Binding{AuthorityID: a.AuthorityID(), BindingID: a.BindingID(), Revision: a.Revision()}
	for _, invalid := range []contract4authority.Binding{
		{}, {AuthorityID: "legacy-user", BindingID: valid.BindingID, Revision: 1},
		{AuthorityID: valid.AuthorityID, BindingID: "caller-selected", Revision: 1},
		{AuthorityID: valid.AuthorityID, BindingID: valid.BindingID, Revision: 0},
		{AuthorityID: valid.AuthorityID, BindingID: valid.BindingID, Revision: 2},
	} {
		require.Equal(t, ErrDenied, s.VerifyProductBinding(context.Background(), db, invalid))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Equal(t, ErrDenied, s.VerifyProductBinding(ctx, db, valid))
	require.Equal(t, ErrDenied, s.VerifyProductBinding(context.Background(), nil, valid))
	var absent *Service
	require.Empty(t, absent.AuthorityRealm())
	require.Empty(t, absent.FirebaseProject())
	require.Equal(t, ErrDenied, absent.VerifyProductBinding(context.Background(), db, valid))
	_, _, err = absent.AuthenticateBrowserAuthority(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)

	failed := observedReader{ReadSession: db, before: func(record.Record) error { return errFixtureFailure }}
	require.Equal(t, ErrUnavailable, s.VerifyProductBinding(context.Background(), failed, valid))
	put(t, db, authKey("authorityPrincipals", a.AuthorityID()), &reverseClaim{Version: 1, Key: "untrusted"})
	require.Equal(t, ErrDenied, s.VerifyProductBinding(context.Background(), db, valid))
}
