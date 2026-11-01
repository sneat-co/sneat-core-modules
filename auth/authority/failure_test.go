// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/stretchr/testify/require"
)

var errFixtureFailure = errors.New("owned-fixture-private-cause")

type faultDB struct {
	dal.DB
	before, after, get, exists, insert bool
	hook                               func()
}
type faultTx struct {
	dal.ReadwriteTransaction
	faultDB
}

func (d faultDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	if d.before {
		return errFixtureFailure
	}
	err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return fn(ctx, faultTx{tx, d}) }, opts...)
	if d.hook != nil {
		d.hook()
	}
	if d.after {
		return errFixtureFailure
	}
	return err
}
func (d faultDB) RunReadonlyTransaction(ctx context.Context, fn dal.ROTxWorker, opts ...dal.TransactionOption) error {
	if d.before {
		return errFixtureFailure
	}
	err := d.DB.RunReadonlyTransaction(ctx, fn, opts...)
	if d.hook != nil {
		d.hook()
	}
	return err
}
func (t faultTx) Get(ctx context.Context, r record.Record) error {
	if t.get {
		return errFixtureFailure
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}
func (t faultTx) Exists(ctx context.Context, k *record.Key) (bool, error) {
	if t.exists {
		return false, errFixtureFailure
	}
	return t.ReadwriteTransaction.Exists(ctx, k)
}
func (t faultTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	if t.insert {
		return errFixtureFailure
	}
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func TestAuthorityStoreErrorsAreClosedAndAmbiguousCommitIsRecoverable(t *testing.T) {
	for name, mode := range map[string]faultDB{"get": {get: true}, "exists": {exists: true}, "insert": {insert: true}, "before": {before: true}, "after": {after: true}} {
		t.Run(name, func(t *testing.T) {
			s, db, _ := fixture(t)
			mode.DB = db
			s.config.DB = mode
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.Equal(t, ErrUnavailable, err)
			require.Empty(t, a.AuthorityID())
			require.NotContains(t, err.Error(), errFixtureFailure.Error())
			if mode.after {
				s.config.DB = db
				b, err := s.Resolve(context.Background(), "owned.fixture.token")
				require.NoError(t, err)
				a, err = s.Enroll(context.Background(), "owned.fixture.token")
				require.NoError(t, err)
				require.Equal(t, b.AuthorityID(), a.AuthorityID())
			}
		})
	}
	s, db, _ := fixture(t)
	s.config.DB = faultDB{DB: db, before: true}
	a, err := s.Resolve(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrUnavailable, err)
	require.Empty(t, a.AuthorityID())
}

func TestAuthorityCollisionAndExpiryDuringWorkReturnNoAuthority(t *testing.T) {
	for _, collection := range []string{"users", "authorityPrincipals", "authorityWitnesses"} {
		t.Run(collection, func(t *testing.T) {
			s, db, _ := fixture(t)
			s.config.Entropy = bytes.NewReader(make([]byte, 96))
			id := "da1_" + strings.Repeat("a", 52)
			k := authKey(collection, id)
			if collection == "users" {
				k = record.NewKeyWithID("users", id)
			}
			if collection == "authorityWitnesses" {
				k = authKey(collection, "aw1_"+strings.Repeat("a", 52))
			}
			put(t, db, k, &map[string]string{"owned": "collision"})
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.Equal(t, ErrDenied, err)
			require.Empty(t, a.AuthorityID())
		})
	}
	s, db, n := fixture(t)
	s.config.DB = faultDB{DB: db, hook: func() { s.config.Now = func() time.Time { return n.AuthTime.Add(5 * time.Minute) } }}
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	require.Empty(t, a.AuthorityID())
	s, db, n = fixture(t)
	_, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	s.config.DB = faultDB{DB: db, hook: func() { s.config.Now = func() time.Time { return n.AuthTime.Add(5 * time.Minute) } }}
	a, err = s.Resolve(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	require.Empty(t, a.AuthorityID())
	s, _, n = fixture(t)
	calls := 0
	s.config.Now = func() time.Time {
		calls++
		if calls > 2 {
			return n.AuthTime.Add(5 * time.Minute)
		}
		return n.AuthTime
	}
	a, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	require.Empty(t, a.AuthorityID())
	s, _, n = fixture(t)
	calls = 0
	s.config.Now = func() time.Time {
		calls++
		if calls > 1 {
			return time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return n.AuthTime
	}
	a, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
	require.Empty(t, a.AuthorityID())
}

func TestAuthorityCurrentBindingWitnessAndReverseClaimAreRequired(t *testing.T) {
	for name, mutate := range map[string]func(*binding){"revoked": func(b *binding) { b.Status = "revoked" }, "revision": func(b *binding) { b.Revision++ }, "realm": func(b *binding) { b.AuthorityRealm = "https://other.example/product-delegation/v1" }, "project": func(b *binding) { b.FirebaseProject = "other-project" }, "subject": func(b *binding) { b.Subject = "other" }, "badid": func(b *binding) { b.AuthorityID = "not-random" }, "future": func(b *binding) { b.CreatedAt = b.CreatedAt.Add(time.Hour) }} {
		t.Run(name, func(t *testing.T) {
			s, db, n := fixture(t)
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.NoError(t, err)
			b := loadBinding(t, s, db, n.Subject)
			mutate(&b)
			put(t, db, authKey("authorityBindings", s.bindingID(n.Subject)), &b)
			_, err = s.Resolve(context.Background(), "owned.fixture.token")
			require.Equal(t, ErrDenied, err)
			require.Equal(t, ErrDenied, s.VerifyInSession(context.Background(), db, a))
		})
	}
	for _, which := range []string{"reverse", "witness", "user"} {
		t.Run(which, func(t *testing.T) {
			s, db, n := fixture(t)
			a, err := s.Enroll(context.Background(), "owned.fixture.token")
			require.NoError(t, err)
			b := loadBinding(t, s, db, n.Subject)
			switch which {
			case "reverse":
				put(t, db, authKey("authorityPrincipals", a.AuthorityID()), &reverseClaim{})
			case "witness":
				var w witness
				require.NoError(t, db.Get(context.Background(), newRecord(authKey("authorityWitnesses", b.WitnessID), &w)))
				w.Purpose = "untrusted"
				put(t, db, authKey("authorityWitnesses", b.WitnessID), &w)
			case "user":
				u := minimalUser(a.AuthorityID(), s.config.Now())
				u.Data.Status = "deleted"
				put(t, db, u.Key, u.Data)
			}
			_, err = s.Resolve(context.Background(), "owned.fixture.token")
			require.Equal(t, ErrDenied, err)
		})
	}
}

type observedReader struct {
	dal.ReadSession
	before func(record.Record) error
}

func (r observedReader) Get(ctx context.Context, rec record.Record) error {
	if r.before != nil {
		if err := r.before(rec); err != nil {
			return err
		}
	}
	return r.ReadSession.Get(ctx, rec)
}

func TestAuthoritySessionRechecksAfterIOAndSnapshotCannotChange(t *testing.T) {
	s, db, _ := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	a, err := s.Enroll(ctx, "owned.fixture.token")
	require.NoError(t, err)
	r := observedReader{ReadSession: db, before: func(rec record.Record) error {
		if strings.HasPrefix(rec.Key().String(), "users/") {
			cancel()
		}
		return nil
	}}
	require.Equal(t, ErrDenied, s.VerifyInSession(context.Background(), r, a))
	s, db, _ = fixture(t)
	a, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	a.bound.BindingID = "changed-snapshot"
	require.Equal(t, ErrDenied, s.VerifyInSession(context.Background(), db, a))
	r = observedReader{ReadSession: db, before: func(record.Record) error { return errFixtureFailure }}
	require.Equal(t, ErrUnavailable, s.VerifyInSession(context.Background(), r, a))
	r = observedReader{ReadSession: db, before: func(rec record.Record) error {
		if strings.HasPrefix(rec.Key().String(), "ext/auth/authorityPrincipals/") {
			return record.ErrRecordNotFound
		}
		return nil
	}}
	require.Equal(t, ErrDenied, s.VerifyInSession(context.Background(), r, a))
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { cancel(); return NativeIdentity{}, nil })
	_, err = s.Resolve(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
}

type mutatingReader struct{ dal.ReadSession }

func (r mutatingReader) Get(ctx context.Context, rec record.Record) error {
	err := r.ReadSession.Get(ctx, rec)
	if err == nil {
		if w, ok := rec.Data().(*witness); ok {
			w.Native.ExpiresAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		}
	}
	return err
}
func TestAuthorityMalformedReadAndShortTokenExpiry(t *testing.T) {
	s, db, n := fixture(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	_, err = s.resolveInSession(context.Background(), mutatingReader{db}, n)
	require.Equal(t, ErrDenied, err)
	for _, absentContext := range []context.Context{nil} {
		require.Equal(t, ErrDenied, s.VerifyInSession(absentContext, db, a))
	}
	n.ExpiresAt = n.AuthTime.Add(time.Minute)
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil })
	a, err = s.Resolve(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	require.Equal(t, n.ExpiresAt, a.ValidUntil())
}

// Firestore rounds timestamps down to microseconds. A witness hash must survive
// that persistence representation (firebase.google.com/docs/firestore/manage-data/data-types).
type firestorePrecisionReader struct{ dal.ReadSession }

func (r firestorePrecisionReader) Get(ctx context.Context, rec record.Record) error {
	err := r.ReadSession.Get(ctx, rec)
	if err != nil {
		return err
	}
	switch d := rec.Data().(type) {
	case *binding:
		d.CreatedAt = d.CreatedAt.Truncate(time.Microsecond).UTC()
	case *witness:
		d.Binding.CreatedAt = d.Binding.CreatedAt.Truncate(time.Microsecond).UTC()
		d.Native.AuthTime = d.Native.AuthTime.Truncate(time.Microsecond).UTC()
		d.Native.IssuedAt = d.Native.IssuedAt.Truncate(time.Microsecond).UTC()
		d.Native.ExpiresAt = d.Native.ExpiresAt.Truncate(time.Microsecond).UTC()
	}
	return nil
}
func TestAuthorityWitnessSurvivesFirestoreTimestampPrecision(t *testing.T) {
	s, db, n := fixture(t)
	now := s.config.Now().Add(789 * time.Nanosecond)
	n.AuthTime, n.IssuedAt, n.ExpiresAt = now, now, now.Add(time.Hour)
	s.config.Now = func() time.Time { return now }
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil })
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	read, err := s.resolveInSession(context.Background(), firestorePrecisionReader{db}, a.native)
	require.NoError(t, err)
	require.Equal(t, a.AuthorityID(), read.AuthorityID())
	require.Zero(t, a.bound.CreatedAt.Nanosecond()%1000)
}
