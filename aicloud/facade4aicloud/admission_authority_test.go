// Copyright 2026 Sneat.app
package facade4aicloud

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
)

type admissionAuthorityFunc func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error

func (f admissionAuthorityFunc) AuthorizeAIAdmission(ctx context.Context, tx dal.ReadTransaction, in aicloud.AdmissionAuthorityInput) error {
	return f(ctx, tx, in)
}

type currentAIGrant struct {
	Active            bool
	PaidUntil         time.Time
	UserID, AccountID string
}

func currentGrantKey() *record.Key {
	return record.NewKeyWithID("testCurrentAIGrants", "project-scope")
}
func grantAuthority(t *testing.T, seen *[]aicloud.AdmissionAuthorityInput) admissionAuthorityFunc {
	return func(ctx context.Context, tx dal.ReadTransaction, in aicloud.AdmissionAuthorityInput) error {
		t.Helper()
		if _, writable := tx.(dal.ReadwriteTransaction); writable {
			t.Fatal("authority received writable transaction")
		}
		*seen = append(*seen, in)
		rec := record.NewRecordWithData(currentGrantKey(), &currentAIGrant{})
		if err := tx.Get(ctx, rec); err != nil {
			return err
		}
		grant := rec.Data().(*currentAIGrant)
		if !grant.Active || grant.UserID != in.UserID || grant.AccountID != in.AccountID || !in.ObservedAt.Before(grant.PaidUntil) {
			return errors.New("private grant payload must not escape")
		}
		return nil
	}
}
func useAuthorizedStore(t *testing.T, f *fixture, authority aicloud.AdmissionAuthority, now func() time.Time) {
	t.Helper()
	var err error
	f.s, err = NewAuthorizedQuestionStore(nil, authority, now)
	if err != nil {
		t.Fatal(err)
	}
}
func authorityReq() aicloud.AdmitRequest {
	req := admitReq("u1", "k1")
	req.CallID, req.AuthorityScopeID = "call-1", "project-scope"
	return req
}
func assertNoAuthorityAdmission(t *testing.T, f *fixture) {
	t.Helper()
	if _, ok := f.count("a1", "2026-10"); ok {
		t.Fatal("count written on denial")
	}
	if _, ok := f.question("u1", "k1"); ok {
		t.Fatal("question written on denial")
	}
	if _, ok := f.call("call-1"); ok {
		t.Fatal("call written on denial")
	}
}
func TestAuthorizedStoreCurrentGrantBeforeAdmissionAndReplay(t *testing.T) {
	for _, scenario := range []string{"revoked-before-admit", "expired-before-admit", "replay-revoked", "replay-expired"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			now := qNow
			var seen []aicloud.AdmissionAuthorityInput
			grant := currentAIGrant{Active: true, PaidUntil: qNow.Add(time.Second), UserID: "u1", AccountID: "a1"}
			f.seed(currentGrantKey(), &grant)
			useAuthorizedStore(t, f, grantAuthority(t, &seen), func() time.Time { return now })
			req := authorityReq()
			replay := strings.HasPrefix(scenario, "replay")
			if replay {
				f.admit(req)
			}
			if strings.Contains(scenario, "expired") {
				now = grant.PaidUntil
			} else {
				grant.Active = false
				f.seed(currentGrantKey(), &grant)
			}
			res, err := f.s.Admit(f.ctx, req)
			if !errors.Is(err, aicloud.ErrAdmissionAuthority) || res.Admitted || res.Replayed || strings.Contains(err.Error(), "private") {
				t.Fatalf("denial=%+v %v", res, err)
			}
			if replay {
				c, _ := f.count("a1", "2026-10")
				if c.Used != 1 {
					t.Fatalf("replay changed count: %+v", c)
				}
			} else {
				assertNoAuthorityAdmission(t, f)
			}
			last := seen[len(seen)-1]
			if last.ObservedAt != now || last.ScopeID != req.AuthorityScopeID || last.CallID != req.CallID || last.QuestionKey != req.Key || last.Product != req.Product || last.Kind != req.Kind {
				t.Fatalf("authority input=%+v", last)
			}
		})
	}
}
func seedLegacyGrant(t *testing.T, f *fixture, key *record.Key, grant *currentAIGrant) {
	t.Helper()
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		t.Fatal(err)
	}
	if err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, rawMap))
	}); err != nil {
		t.Fatal(err)
	}
	// Assert actual typed read-back retains the exact nano value BEFORE claiming authorization/expiry/corruption proof
	rec := record.NewRecordWithData(key, &currentAIGrant{})
	if err := f.db.Get(f.ctx, rec); err != nil {
		t.Fatal(err)
	}
	readBack := rec.Data().(*currentAIGrant)
	if !readBack.PaidUntil.Equal(grant.PaidUntil) || readBack.PaidUntil.Nanosecond() != grant.PaidUntil.Nanosecond() {
		t.Fatalf("typed read-back lost nano precision: got %v, want %v", readBack.PaidUntil, grant.PaidUntil)
	}
}

func TestAuthorizedStoreRetryRereadsAuthorityAndFreshUnroundedTime(t *testing.T) {
	for _, deny := range []string{"expiry", "revocation"} {
		t.Run(deny, func(t *testing.T) {
			f := newFixture(t)
			now := qNow.Add(123456789 * time.Nanosecond)
			var seen []aicloud.AdmissionAuthorityInput
			grant := currentAIGrant{Active: true, PaidUntil: now.Add(time.Nanosecond), UserID: "u1", AccountID: "a1"}
			seedLegacyGrant(t, f, currentGrantKey(), &grant)
			useAuthorizedStore(t, f, grantAuthority(t, &seen), func() time.Time { return now })
			retry := errors.New("injected transaction rollback")
			f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
				err := f.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					if err := worker(ctx, tx); err != nil {
						return err
					}
					return retry
				})
				if !errors.Is(err, retry) {
					t.Fatalf("first attempt=%v", err)
				}
				now = now.Add(time.Nanosecond)
				if deny == "revocation" {
					grant.Active = false
					grant.PaidUntil = now.Add(time.Hour)
					seedLegacyGrant(t, f, currentGrantKey(), &grant)
				}
				return f.db.RunReadwriteTransaction(ctx, worker)
			}
			_, err := f.s.Admit(f.ctx, authorityReq())
			if !errors.Is(err, aicloud.ErrAdmissionAuthority) || len(seen) != 2 || seen[0].ObservedAt.Equal(seen[1].ObservedAt) || seen[1].ObservedAt.Nanosecond()%1000 == 0 {
				t.Fatalf("retry=%v seen=%+v", err, seen)
			}
			assertNoAuthorityAdmission(t, f)
		})
	}
}
func TestAuthorizedStoreRefusesMalformedIdentityBeforeCallback(t *testing.T) {
	for _, field := range []string{"scope", "scope-control", "scope-utf8", "actor", "payer", "product", "call", "key", "kind"} {
		t.Run(field, func(t *testing.T) {
			f := newFixture(t)
			calls := 0
			useAuthorizedStore(t, f, admissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error { calls++; return nil }), func() time.Time { return qNow })
			req := authorityReq()
			switch field {
			case "scope":
				req.AuthorityScopeID = ""
			case "scope-control":
				req.AuthorityScopeID = "scope\n"
			case "scope-utf8":
				req.AuthorityScopeID = string([]byte{255})
			case "actor":
				req.UserID = " "
			case "payer":
				req.AccountID = ""
			case "product":
				req.Product = ""
			case "call":
				req.CallID = ""
			case "key":
				req.Key = ""
			case "kind":
				req.Kind = "unknown"
			}
			_, err := f.s.Admit(f.ctx, req)
			if !errors.Is(err, aicloud.ErrAdmissionAuthority) || calls != 0 {
				t.Fatalf("malformed=%v callbacks=%d", err, calls)
			}
			assertNoAuthorityAdmission(t, f)
		})
	}
}
func TestAuthorizedStoreScopeReplayAndEncoding(t *testing.T) {
	f := newFixture(t)
	calls := 0
	useAuthorizedStore(t, f, admissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error { calls++; return nil }), func() time.Time { return qNow })
	req := authorityReq()
	f.admit(req)
	if res := f.admit(req); !res.Replayed {
		t.Fatalf("same replay=%+v", res)
	}
	req.AuthorityScopeID = "different-project"
	if res, err := f.s.Admit(f.ctx, req); err == nil || res.Admitted {
		t.Fatalf("scope rebind=%+v %v", res, err)
	}
	if calls != 3 {
		t.Fatalf("callbacks=%d", calls)
	}
	c, _ := f.call("call-1")
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"authorityScopeId":"project-scope"`) {
		t.Fatalf("missing persisted scope: %s", data)
	}
	c.Intent.AuthorityScopeID = ""
	if err = json.Unmarshal(data, c); err != nil || c.Intent.AuthorityScopeID != "project-scope" {
		t.Fatalf("scope roundtrip=%+v %v", c.Intent, err)
	}
	count, _ := f.count("a1", "2026-10")
	if count.Used != 1 {
		t.Fatalf("scope conflict changed count=%+v", count)
	}
}
func TestAuthorizedStoreDenialDoesNotReserveMoney(t *testing.T) {
	f := newFixture(t)
	seedPaidMonth(f, "2026-10", 10000, 0, 0)
	useAuthorizedStore(t, f, admissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error {
		return errors.New("denied")
	}), func() time.Time { return qNow })
	req := paidRequest("u1", "k1", "call-1", 100)
	req.AuthorityScopeID = "project-scope"
	if _, err := f.s.Admit(f.ctx, req); !errors.Is(err, aicloud.ErrAdmissionAuthority) {
		t.Fatal(err)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 0 || month.SettledMicroEUR != 0 {
		t.Fatalf("money changed: %+v", month)
	}
	assertNoAuthorityAdmission(t, f)
}
func TestAuthorizedStoreInvalidConfigurationAndClock(t *testing.T) {
	var typedNil admissionAuthorityFunc
	for _, authority := range []aicloud.AdmissionAuthority{nil, typedNil} {
		if store, err := NewAuthorizedQuestionStore(nil, authority, time.Now); err == nil || store != nil {
			t.Fatal("accepted nil authority")
		}
	}
	authority := admissionAuthorityFunc(func(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error { return nil })
	if store, err := NewAuthorizedQuestionStore(nil, authority, nil); err == nil || store != nil {
		t.Fatal("accepted nil clock")
	}
	f := newFixture(t)
	useAuthorizedStore(t, f, authority, func() time.Time { return time.Time{} })
	if _, err := f.s.Admit(f.ctx, authorityReq()); !errors.Is(err, aicloud.ErrAdmissionAuthority) {
		t.Fatal(err)
	}
	assertNoAuthorityAdmission(t, f)
	if aicloud.RequiresAdmissionAuthority(NewQuestionStore(nil)) {
		t.Fatal("legacy requires authority")
	}
}

func TestAuthorizedStoreUsesExactSuppliedTransaction(t *testing.T) {
	f := newFixture(t)
	var supplied dal.ReadwriteTransaction
	useAuthorizedStore(t, f, admissionAuthorityFunc(func(_ context.Context, tx dal.ReadTransaction, _ aicloud.AdmissionAuthorityInput) error {
		readonly, ok := tx.(admissionReadTransaction)
		if !ok || readonly.ReadTransaction != supplied {
			t.Fatal("authority not bound to owning transaction")
		}
		return nil
	}), func() time.Time { return qNow })
	f.s.run = func(ctx context.Context, worker dal.RWTxWorker) error {
		return f.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { supplied = tx; return worker(ctx, tx) })
	}
	if res := f.admit(authorityReq()); !res.Admitted {
		t.Fatalf("admission=%+v", res)
	}
}

type pointerAdmissionAuthority struct{}

func (*pointerAdmissionAuthority) AuthorizeAIAdmission(context.Context, dal.ReadTransaction, aicloud.AdmissionAuthorityInput) error {
	return nil
}
func TestAuthorizedStoreRefusesTypedNilPointer(t *testing.T) {
	var authority *pointerAdmissionAuthority
	if store, err := NewAuthorizedQuestionStore(nil, authority, time.Now); err == nil || store != nil {
		t.Fatal("accepted typed nil pointer")
	}
}
