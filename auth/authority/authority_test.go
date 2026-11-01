// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

// These fixtures test the trusted port contract, never external signatures.
type verifierFunc func(context.Context, string) (NativeIdentity, error)

func (f verifierFunc) VerifyNativeIdentity(ctx context.Context, bearer string) (NativeIdentity, error) {
	return f(ctx, bearer)
}

func fixture(t *testing.T) (*Service, dal.DB, NativeIdentity) {
	t.Helper()
	db, err := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	require.NoError(t, err)
	now := time.Now().Truncate(time.Microsecond).UTC()
	n := NativeIdentity{FirebaseProject: "owned-fixture", FirebaseUID: "legacy-authentication-user", Provider: "google.com", Subject: "owned-native-subject", AuthTime: now, IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	s, err := New(Config{AuthorityRealm: "https://auth.example/product-delegation/v1", FirebaseProject: n.FirebaseProject,
		DB: db, Verifier: verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil }), Entropy: rand.Reader, Now: func() time.Time { return now }})
	require.NoError(t, err)
	return s, db, n
}

func loadBinding(t *testing.T, s *Service, db dal.DB, subject string) binding {
	t.Helper()
	var b binding
	require.NoError(t, db.Get(context.Background(), newRecord(authKey("authorityBindings", s.bindingID(subject)), &b)))
	return b
}

func put(t *testing.T, db dal.DB, key *record.Key, v any) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, newRecord(key, v)) }))
}

func TestAuthorityEnrollHasZeroLegacyInheritance(t *testing.T) {
	s, db, n := fixture(t)
	legacy := minimalUser(n.FirebaseUID, s.config.Now())
	legacy.Data.Email = "untrusted@example.test"
	legacy.Data.Emails = map[string]*with.CommunicationChannelProps{legacy.Data.Email: {Type: "primary", CreatedFields: legacy.Data.CreatedFields}}
	// Existing legacy profile data must not become new authority.
	put(t, db, legacy.Key, legacy.Data)
	s.config.DB = forbiddenLegacyDB{DB: db, forbidden: legacy.Key.String()}
	actor, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	require.NotEqual(t, n.FirebaseUID, actor.AuthorityID())
	require.Equal(t, n.FirebaseUID, actor.NativeUID())
	require.True(t, randomID(actor.AuthorityID(), "da1_"))
	require.True(t, randomID(actor.BindingID(), "ab1_"))
	require.EqualValues(t, 1, actor.Revision())
	require.Equal(t, n.AuthTime.Add(5*time.Minute), actor.ValidUntil())
	u := dbo4userus.NewUserEntry(actor.AuthorityID())
	require.NoError(t, db.Get(context.Background(), u.Record))
	require.NoError(t, u.Data.Validate())
	require.Empty(t, u.Data.Email)
	require.Empty(t, u.Data.Spaces)
	require.Empty(t, u.Data.SpaceIDs)
	require.Empty(t, u.Data.DefaultSpaceID)
	require.Empty(t, u.Data.MergedIntoUserID)
	require.Equal(t, minimalUser(actor.AuthorityID(), s.config.Now()).Data, u.Data)
	read, err := s.Resolve(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	require.Equal(t, actor.bound, read.bound)
	require.NoError(t, s.VerifyInSession(context.Background(), db, actor))
	again, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	require.Equal(t, actor.bound, again.bound)
}

type forbiddenLegacyDB struct {
	dal.DB
	forbidden string
}
type forbiddenLegacyTx struct {
	dal.ReadwriteTransaction
	forbidden string
}

func (d forbiddenLegacyDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, forbiddenLegacyTx{tx, d.forbidden})
	}, opts...)
}
func (t forbiddenLegacyTx) Get(ctx context.Context, rec record.Record) error {
	if rec.Key().String() == t.forbidden {
		panic("enrollment attempted legacy authority read")
	}
	return t.ReadwriteTransaction.Get(ctx, rec)
}

func TestAuthorityIndependentSubjectsNeverUseSharedNativeUIDAsAuthority(t *testing.T) {
	s, _, n := fixture(t)
	s.config.Verifier = verifierFunc(func(_ context.Context, bearer string) (NativeIdentity, error) {
		v := n
		v.Subject = bearer
		return v, nil
	})
	a, err := s.Enroll(context.Background(), "first.fixture.subject")
	require.NoError(t, err)
	b, err := s.Enroll(context.Background(), "second.fixture.subject")
	require.NoError(t, err)
	require.NotEqual(t, a.AuthorityID(), b.AuthorityID())
	require.Equal(t, a.NativeUID(), b.NativeUID())
}

func TestAuthorityConcurrentEnrollmentCreatesOnePrincipal(t *testing.T) {
	s, _, _ := fixture(t)
	const callers = 8
	var wg sync.WaitGroup
	ids := make(chan string, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			if err != nil {
				ids <- "refused"
				return
			}
			ids <- a.AuthorityID()
		}()
	}
	wg.Wait()
	close(ids)
	var expected string
	for id := range ids {
		require.NotEqual(t, "refused", id)
		if expected == "" {
			expected = id
		}
		require.Equal(t, expected, id)
	}
}

func TestAuthorityNativeRefusalsAndNoReadBootstrap(t *testing.T) {
	s, db, n := fixture(t)
	for _, bearer := range []string{"", "pd1_opaque", "PD2_opaque", " owned.fixture.token", "not-a-jwt", strings.Repeat("x", 16385)} {
		_, err := s.Enroll(context.Background(), bearer)
		require.ErrorIs(t, err, ErrDenied)
	}
	_, err := s.Resolve(context.Background(), "owned.fixture.token")
	require.ErrorIs(t, err, ErrDenied)
	for name, change := range map[string]func(*NativeIdentity){
		"project": func(v *NativeIdentity) { v.FirebaseProject = "other-project" }, "tenant": func(v *NativeIdentity) { v.FirebaseTenant = "tenant" },
		"uid": func(v *NativeIdentity) { v.FirebaseUID = "" }, "subject": func(v *NativeIdentity) { v.Subject = "wrong subject" },
		"invalid-utf8": func(v *NativeIdentity) { v.Subject = string([]byte{255}) }, "oversized": func(v *NativeIdentity) { v.Subject = strings.Repeat("a", 257) },
		"custom": func(v *NativeIdentity) { v.Provider = "custom" }, "password": func(v *NativeIdentity) { v.Provider = "password" },
		"anonymous": func(v *NativeIdentity) { v.Provider = "anonymous" }, "zero-auth": func(v *NativeIdentity) { v.AuthTime = time.Time{} },
		"future": func(v *NativeIdentity) { v.IssuedAt = v.IssuedAt.Add(time.Second) }, "pre-auth": func(v *NativeIdentity) { v.IssuedAt = v.AuthTime.Add(-time.Second) },
		"expired": func(v *NativeIdentity) { v.ExpiresAt = v.IssuedAt }, "too-long": func(v *NativeIdentity) { v.ExpiresAt = v.IssuedAt.Add(time.Hour + time.Second) },
		"stale": func(v *NativeIdentity) { v.AuthTime = v.AuthTime.Add(-5 * time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			v := n
			change(&v)
			s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return v, nil })
			_, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.ErrorIs(t, err, ErrDenied)
		})
	}
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) {
		return n, errors.New("fixture-sensitive-failure")
	})
	_, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	var b binding
	require.True(t, record.IsNotFound(db.Get(context.Background(), newRecord(authKey("authorityBindings", s.bindingID(n.Subject)), &b))))
}

func TestAuthorityContextAndOriginalDeadlineCannotBeRenewed(t *testing.T) {
	s, db, n := fixture(t)
	var err error
	for _, absentContext := range []context.Context{nil} {
		_, err = s.Enroll(absentContext, "owned.fixture.token")
		require.ErrorIs(t, err, ErrDenied)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.Resolve(canceled, "owned.fixture.token")
	require.ErrorIs(t, err, ErrDenied)
	ctx, cancel := context.WithCancel(context.Background())
	a, err := s.Enroll(ctx, "owned.fixture.token")
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, s.VerifyInSession(context.Background(), db, a), ErrDenied)
	deadline := s.config.Now().Add(time.Minute)
	ctx, cancel = context.WithDeadline(context.Background(), deadline)
	defer cancel()
	a, err = s.Resolve(ctx, "owned.fixture.token")
	require.NoError(t, err)
	require.Equal(t, deadline, a.ValidUntil())
	require.ErrorIs(t, s.VerifyInSession(context.Background(), db, VerifiedAuthority{}), ErrDenied)
	other, _, _ := fixture(t)
	require.ErrorIs(t, other.VerifyInSession(context.Background(), db, a), ErrDenied)
	require.ErrorIs(t, s.VerifyInSession(context.Background(), nil, a), ErrDenied)
	s.config.Now = func() time.Time { return n.AuthTime.Add(5 * time.Minute) }
	require.ErrorIs(t, s.VerifyInSession(context.Background(), db, a), ErrDenied)
	var zero VerifiedAuthority
	require.True(t, zero.ValidUntil().IsZero())
	var absent *Service
	require.Empty(t, absent.InviteGate())
	_, err = absent.Enroll(context.Background(), "owned.fixture.token")
	require.ErrorIs(t, err, ErrDenied)
}

func TestAuthorityInviteGateMatchesReviewedVectorsAndSeparatesRealms(t *testing.T) {
	s, _, _ := fixture(t)
	for _, vector := range [][3]string{
		{"https://localhost:19443/product-delegation/v1", "demo-datatug-access", "da1.25emviu7pvq5hgyeusedah363mnsbrfvlllhcux5yx4wmndbj5yq"},
		{"https://localhost:19444/product-delegation/v1", "demo-datatug-access", "da1.omlzq2qk6aqlrj3v5t3tjwqkr7ryslsec6gsznuq64vpyc36cgca"},
		{"https://localhost:19443/product-delegation/v1", "demo-other-access", "da1.22rrjixx5su4xhtb334mdz3l2xz5svy3j4uiuygjt2nuj5kemanq"},
	} {
		s.config.AuthorityRealm, s.config.FirebaseProject = vector[0], vector[1]
		require.Equal(t, vector[2], s.InviteGate())
		require.Len(t, s.InviteGate(), 56)
	}
	require.NotEqual(t, tupleDigest("domain", "ab", "c"), tupleDigest("domain", "a", "bc"))
}

type badReader struct{}

func (badReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestAuthorityConstructorEntropyAndIDFailures(t *testing.T) {
	s, _, n := fixture(t)
	for _, change := range []func(*Config){func(c *Config) { c.AuthorityRealm = "http://unsafe" }, func(c *Config) { c.FirebaseProject = "NonCanonical" }, func(c *Config) { c.DB = nil }, func(c *Config) { c.Verifier = nil }, func(c *Config) { var f verifierFunc; c.Verifier = f }, func(c *Config) { c.Entropy = nil }, func(c *Config) { c.Now = nil }} {
		c := s.config
		change(&c)
		_, err := New(c)
		require.ErrorIs(t, err, ErrDenied)
	}
	s.config.Entropy = badReader{}
	_, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrUnavailable, err)
	s.config.Entropy = bytes.NewReader(make([]byte, 96))
	n.FirebaseUID = "da1_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(make([]byte, 32)))
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil })
	_, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	require.False(t, randomID("wrong", "da1_"))
	require.False(t, randomID("da1_"+strings.Repeat("!", 52), "da1_"))
}
