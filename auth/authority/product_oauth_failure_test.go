// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

func ownedBundleCredential(t *testing.T) (*Service, dal.DB, NativeIdentity, VerifiedAuthority, *ProductOAuth, string, *time.Time) {
	t.Helper()
	s, db, native := fixture(t)
	now := native.AuthTime
	s.config.Now = func() time.Time { return now }
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	p, err := s.NewProductOAuth(ownedOAuthConfig())
	require.NoError(t, err)
	token := ownedDeviceToken(t, p)
	return s, db, native, a, p, token.AccessToken, &now
}

func TestAuthorityProductBundleRefusesMissingOrMixedComposition(t *testing.T) {
	var absent *Service
	_, err := absent.NewProductOAuth(ownedOAuthConfig())
	require.Equal(t, ErrDenied, err)
	_, err = (&Service{}).NewProductOAuth(ownedOAuthConfig())
	require.Equal(t, ErrDenied, err)
	s, _, _ := fixture(t)
	for _, mutate := range []func(*ProductOAuthConfig){
		func(c *ProductOAuthConfig) { c.Pepper = nil },
		func(c *ProductOAuthConfig) { c.Lifetime = 2 * time.Hour },
		func(c *ProductOAuthConfig) { c.Web.ProjectID = "different-project" },
		func(c *ProductOAuthConfig) { c.Web.APIKey = "" },
	} {
		c := ownedOAuthConfig()
		mutate(&c)
		_, err = s.NewProductOAuth(c)
		require.Equal(t, ErrDenied, err)
	}
	for _, p := range []*ProductOAuth{nil, {}} {
		w := httptest.NewRecorder()
		p.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://auth.example/", nil))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Empty(t, w.Body.String())
		_, err = p.Lookup(context.Background(), "invalid")
		require.Equal(t, ErrDenied, err)
		require.Equal(t, ErrDenied, p.Read(context.Background(), "invalid", func(context.Context, dal.ReadSession, ReadAuthority) error {
			t.Fatal("unavailable bundle called reader")
			return nil
		}))
	}
}

func TestAuthorityProductReadCancellationErrorsAndOriginalExpiry(t *testing.T) {
	_, _, _, _, p, bearer, now := ownedBundleCredential(t)
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	require.NoError(t, err)
	principal, err := p.Lookup(context.Background(), digest)
	require.NoError(t, err)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, ctx := range []context.Context{nil, canceled} {
		_, err = p.Lookup(ctx, digest)
		require.Equal(t, ErrDenied, err)
		require.Equal(t, ErrDenied, p.Read(ctx, bearer, func(context.Context, dal.ReadSession, ReadAuthority) error {
			t.Fatal("invalid request called reader")
			return nil
		}))
	}
	require.Equal(t, ErrDenied, p.Read(context.Background(), bearer, nil))
	require.Equal(t, ErrDenied, p.Read(context.Background(), "malformed", func(context.Context, dal.ReadSession, ReadAuthority) error {
		t.Fatal("invalid bearer called reader")
		return nil
	}))
	for _, failure := range []error{facade.ErrForbidden, errors.New("owned-private-read-cause")} {
		err = p.Read(context.Background(), bearer, func(context.Context, dal.ReadSession, ReadAuthority) error { return failure })
		require.Error(t, err)
		require.NotContains(t, err.Error(), "owned-private-read-cause")
	}
	ctx, cancelRead := context.WithCancel(context.Background())
	err = p.Read(ctx, bearer, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) error {
		cancelRead()
		require.Empty(t, read.AuthorityID())
		return nil // An uncooperative reader's nil cannot override cancellation.
	})
	require.Equal(t, ErrDenied, err)
	deadline, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	entered := false
	err = p.Read(deadline, bearer, func(ctx context.Context, _ dal.ReadSession, read ReadAuthority) error {
		entered = true
		d, ok := ctx.Deadline()
		require.True(t, ok)
		require.Equal(t, d, read.ValidUntil())
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("whole read did not retain original request deadline")
		}
		require.Empty(t, read.AuthorityID())
		return nil
	})
	require.Equal(t, ErrDenied, err)
	require.True(t, entered, "deadline refusal must exercise the active callback")
	err = p.Read(context.Background(), bearer, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) error {
		*now = principal.ExpiresAt
		require.Empty(t, read.AuthorityID())
		return nil
	})
	require.Equal(t, ErrDenied, err)
	_, err = p.Lookup(context.Background(), digest)
	require.Equal(t, ErrDenied, err)
}

func TestAuthorityNativeUIDCannotBecomeProductAuthorityUID(t *testing.T) {
	s, _, native := fixture(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	native.FirebaseUID = a.AuthorityID()
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return native, nil })
	_, err = s.Resolve(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
}

type authorityReadProbe struct {
	dal.DB
	calls, failAt int
	after         func(int)
	getHook       func(record.Record)
}

func (d *authorityReadProbe) RunReadonlyTransaction(ctx context.Context, fn dal.ROTxWorker, opts ...dal.TransactionOption) error {
	d.calls++
	n := d.calls
	if n == d.failAt {
		return errFixtureFailure
	}
	err := d.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		if d.getHook != nil {
			return fn(ctx, authorityProbeTx{ReadTransaction: tx, hook: d.getHook})
		}
		return fn(ctx, tx)
	}, opts...)
	if d.after != nil {
		d.after(n)
	}
	return err
}

type authorityProbeTx struct {
	dal.ReadTransaction
	hook func(record.Record)
}

func (t authorityProbeTx) Get(ctx context.Context, r record.Record) error {
	t.hook(r)
	return t.ReadTransaction.Get(ctx, r)
}

func TestAuthorityNamespaceRetainsLifetimeAcrossMetadataIO(t *testing.T) {
	s, raw, native := fixture(t)
	now := native.AuthTime
	s.config.Now = func() time.Time { return now }
	contributor(t)
	original, cancelOriginal := context.WithCancel(context.Background())
	defer cancelOriginal()
	a, err := s.Enroll(original, "owned.fixture.token")
	require.NoError(t, err)
	created, err := s.CreateSpace(context.Background(), a, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned namespace expiry fixture", RequestID: "owned-realm-io"})
	require.NoError(t, err)
	observed := observedReader{ReadSession: raw, before: func(r record.Record) error {
		if r.Key().Collection() == "spaces" {
			cancelOriginal()
		}
		return nil
	}}
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), observed, a, created.Space.ID))
	probe := &authorityReadProbe{DB: raw}
	s.config.DB = probe
	p, err := s.NewProductOAuth(ownedOAuthConfig())
	require.NoError(t, err)
	token := ownedDeviceToken(t, p)
	digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
	require.NoError(t, err)
	value, err := p.Lookup(context.Background(), digest)
	require.NoError(t, err)
	observedSpace := false
	probe.getHook = func(r record.Record) {
		if r.Key().Collection() == "spaces" {
			observedSpace = true
			now = value.ExpiresAt
		}
	}
	err = p.Read(context.Background(), token.AccessToken, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) error {
		require.Equal(t, ErrDenied, read.VerifySpaceRealm(created.Space.ID))
		return nil
	})
	require.True(t, observedSpace)
	require.Equal(t, ErrDenied, err)
}

func TestAuthorityReadRechecksAfterSnapshotAndCannotExtendLifetime(t *testing.T) {
	for _, scenario := range []string{"initial unavailable", "read unavailable", "initial binding revoke", "initial lifetime change", "initial expiry", "post binding revoke", "post lifetime change", "post unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			s, raw, native := fixture(t)
			now := native.AuthTime
			s.config.Now = func() time.Time { return now }
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.NoError(t, err)
			probe := &authorityReadProbe{DB: raw}
			s.config.DB = probe
			config := ownedOAuthConfig()
			config.Lifetime = 10 * time.Minute
			p, err := s.NewProductOAuth(config)
			require.NoError(t, err)
			token := ownedDeviceToken(t, p)
			digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
			require.NoError(t, err)
			var original sneatauth.ProductDelegation
			require.NoError(t, raw.Get(context.Background(), newRecord(authKey("productDelegations", digest), &original)))
			probe.calls = 0
			switch scenario {
			case "initial unavailable":
				probe.failAt = 1
			case "read unavailable":
				probe.failAt = 2
			case "post unavailable":
				probe.failAt = 3
			default:
				at := 1
				if strings.HasPrefix(scenario, "post ") {
					at = 2
				}
				probe.after = func(call int) {
					if call != at {
						return
					}
					if scenario == "initial expiry" {
						now = original.ExpiresAt
					} else if strings.Contains(scenario, "binding") {
						b := loadBinding(t, s, raw, native.Subject)
						b.Status = "revoked"
						put(t, raw, authKey("authorityBindings", s.bindingID(native.Subject)), &b)
					} else {
						changed := original.Clone()
						changed.ExpiresAt = original.ExpiresAt.Add(time.Minute)
						put(t, raw, authKey("productDelegations", digest), &changed)
					}
				}
			}
			called := false
			err = p.Read(context.Background(), token.AccessToken, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) error {
				called = true
				require.Equal(t, a.AuthorityID(), read.AuthorityID())
				require.Equal(t, original.ExpiresAt, read.ValidUntil())
				return nil
			})
			require.Error(t, err)
			require.NotContains(t, err.Error(), errFixtureFailure.Error())
			require.Equal(t, strings.HasPrefix(scenario, "post "), called)
		})
	}
}

type unnotifiedDeadline struct {
	context.Context
	until time.Time
}

func (d unnotifiedDeadline) Deadline() (time.Time, bool) { return d.until, true }

func TestAuthorityReadObservesDeadlineEvenBeforeCancellationNotification(t *testing.T) {
	_, _, native, _, p, bearer, now := ownedBundleCredential(t)
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	require.NoError(t, err)
	ctx := unnotifiedDeadline{Context: context.Background(), until: native.AuthTime.Add(-time.Second)}
	_, err = p.Lookup(ctx, digest)
	require.Equal(t, ErrDenied, err)
	err = p.Read(ctx, bearer, func(context.Context, dal.ReadSession, ReadAuthority) error {
		t.Fatal("past deadline reached callback")
		return nil
	})
	require.Equal(t, ErrDenied, err)
	*now = native.AuthTime
	_, err = p.Lookup(context.Background(), strings.Repeat("b", 64))
	require.Equal(t, ErrDenied, err)
}
