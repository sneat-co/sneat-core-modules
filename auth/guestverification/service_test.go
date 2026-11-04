// Copyright 2026 Sneat Co.
package guestverification

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type clock struct{ nano atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(0, c.nano.Load()).UTC() }
func (c *clock) add(d time.Duration) { c.nano.Add(int64(d)) }

type credential struct {
	Binding  c.Binding
	Disabled bool
}
type evidence struct{ secret string }
type fixtureAuthority struct{ clock *clock }

func fixtureKey(collection, id string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), collection, id)
}
func credentialKey(secret string) *record.Key {
	hash := sha256.Sum256([]byte(secret))
	return fixtureKey("guest_test_credentials", hex.EncodeToString(hash[:]))
}
func (f fixtureAuthority) Authenticate(ctx context.Context, tx dal.ReadSession, input any) (c.Binding, error) {
	e, ok := input.(evidence)
	if !ok {
		return c.Binding{}, c.ErrDenied
	}
	v := &credential{}
	r := record.NewRecordWithData(credentialKey(e.secret), v)
	if err := tx.Get(ctx, r); err != nil || r.Error() != nil {
		return c.Binding{}, c.ErrDenied
	}
	if v.Disabled || !f.clock.now().Before(v.Binding.Until) {
		return c.Binding{}, c.ErrDenied
	}
	current := &consumerContact{}
	contactRecord := record.NewRecordWithData(consumerContactKey(v.Binding), current)
	if err := tx.Get(ctx, contactRecord); err == nil {
		if contactRecord.Error() != nil {
			return c.Binding{}, c.ErrDenied
		}
		v.Binding.ContactGeneration = current.Generation
	} else if !record.IsNotFound(err) {
		return c.Binding{}, c.ErrDenied
	}
	return v.Binding, nil
}

type storedFloor struct{}

func (storedFloor) Current(ctx context.Context, tx dal.ReadSession, realm string) (c.Floor, error) {
	v := &c.Floor{}
	err := tx.Get(ctx, record.NewRecordWithData(fixtureKey("guest_test_floors", realm), v))
	return *v, err
}

type storedOperator struct{}

func (storedOperator) Authorize(ctx context.Context, tx dal.ReadSession, input any) error {
	e, ok := input.(evidence)
	if !ok {
		return c.ErrDenied
	}
	v := &struct{ Enabled bool }{}
	r := record.NewRecordWithData(credentialKey(e.secret), v)
	if err := tx.Get(ctx, r); err != nil || r.Error() != nil || !v.Enabled {
		return c.ErrDenied
	}
	return nil
}

type sender struct {
	mu       sync.Mutex
	codes    map[string]string
	count    int
	fail     bool
	outcomes []c.Outcome
}
type sent struct{}

func (sent) MessageID() string { return "fixture-provider-ack" }
func (s *sender) Send(_ context.Context, email emails.Email) (emails.Sent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.count++
	s.codes[email.To[0]] = email.Text
	if s.fail {
		return nil, errors.New("private provider destination and credential")
	}
	return sent{}, nil
}

type phoneSender struct{ sender *sender }

func (p phoneSender) Send(_ context.Context, d c.Delivery) error {
	p.sender.mu.Lock()
	defer p.sender.mu.Unlock()
	p.sender.count++
	p.sender.codes[d.Destination] = d.Code
	if p.sender.fail {
		return errors.New("private phone provider detail")
	}
	return nil
}
func (s *sender) Observe(_ context.Context, out c.Outcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = append(s.outcomes, out)
}
func (s *sender) code(value string) string { s.mu.Lock(); defer s.mu.Unlock(); return s.codes[value] }
func (s *sender) calls() int               { s.mu.Lock(); defer s.mu.Unlock(); return s.count }

type fixture struct {
	ctx     context.Context
	db      dal.DB
	service *Service
	clock   *clock
	sender  *sender
	config  Config
	ports   Ports
	floor   c.Floor
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	return fixtureWithDB(t, context.Background(), db, "test")
}
func fixtureWithDB(t *testing.T, ctx context.Context, db dal.DB, realm string) *fixture {
	t.Helper()
	f := &fixture{ctx: ctx, db: db, clock: &clock{}, sender: &sender{codes: map[string]string{}}}
	f.clock.nano.Store(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC).UnixNano())
	f.config = Config{Issuer: "sneat-auth", Realm: realm, ActiveKey: "k1", From: "noreply@example.test", AliasKey: bytes.Repeat([]byte{1}, 32), CodeKey: bytes.Repeat([]byte{2}, 32), EncryptionKeys: map[string][]byte{"k1": bytes.Repeat([]byte{3}, 32)}}
	f.floor = c.Floor{Version: 1, Generation: 1, Readers: true, Writers: true, Privacy: true, Lifecycle: true, Cleanup: true, CompatibleReplicas: true, EmailQualified: true, PhoneQualified: true, ActiveKey: "k1"}
	f.put(t, credentialKey("operator"), &struct{ Enabled bool }{true})
	f.ports = Ports{Authenticator: fixtureAuthority{f.clock}, Operator: storedOperator{}, Floor: DALFloorReader{}, Email: f.sender, Phone: phoneSender{f.sender}, Observer: f.sender, Now: f.clock.now}
	var err error
	f.service, err = New(db, f.config, f.ports)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.service.InstallFloor(ctx, evidence{"operator"}, 0, f.floor); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *fixture) put(t *testing.T, key *record.Key, v any) {
	t.Helper()
	if err := f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(key, v))
	}); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) bind(t *testing.T, name string, signed bool) evidence {
	t.Helper()
	b := c.Binding{Scope: "space-a/app-a/TEST", Target: "exact-origin-route-installation", Custody: "custody_" + name, Session: "session_" + name, Visitor: "visitor_" + name, Network: "trusted-network_" + name, Until: f.clock.now().Add(time.Hour), SessionGeneration: 1, CustodyGeneration: 1, IdentityAllowed: true, EmailAllowed: true, PhoneAllowed: true}
	b.ContactUntil = b.Until
	if signed {
		b.Visitor = ""
		b.UID = "uid_" + name
		b.Custody = "signed_" + name
		b.ContactUntil = f.clock.now().Add(7 * 24 * time.Hour)
	}
	f.put(t, credentialKey(name), &credential{Binding: b})
	return evidence{name}
}
func (f *fixture) binding(t *testing.T, e evidence) c.Binding {
	t.Helper()
	v := &credential{}
	if err := f.db.Get(f.ctx, record.NewRecordWithData(credentialKey(e.secret), v)); err != nil {
		t.Fatal(err)
	}
	return v.Binding
}
func reqID(name string) string {
	hash := sha256.Sum256([]byte(name))
	return "request_" + hex.EncodeToString(hash[:])
}
func (f *fixture) establish(t *testing.T, e evidence, ch c.Channel, value string) c.Proof {
	t.Helper()
	r, err := f.service.Begin(context.Background(), e, c.Begin{RequestID: reqID("begin" + e.secret + value), Channel: ch, Purpose: c.EstablishIdentity, Contact: value})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.service.Confirm(context.Background(), e, c.Confirm{RequestID: reqID("confirm" + e.secret + value), Challenge: r.Challenge, Code: f.sender.code(strings.ToLower(strings.TrimSpace(value)))})
	if err != nil {
		t.Fatal(err)
	}
	var proof c.Proof
	err = f.service.Transact(context.Background(), func(ctx context.Context, a *Attempt) error {
		var er error
		proof, er = a.CurrentIdentity(ctx, e)
		return er
	})
	if err != nil {
		t.Fatal(err)
	}
	return proof
}

func TestOwningEmailPhoneIdentityRecoveryAndCrossChannel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.bind(t, "first", false)
	p := f.establish(t, a, c.Phone, "+353871234567")
	if p.Subject == "" || p.Channel != c.Phone {
		t.Fatal("phone did not establish canonical identity")
	}
	before := f.sender.calls()
	_, err := f.service.Begin(ctx, a, c.Begin{RequestID: reqID("begin" + a.secret + "+353871234567"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+353871234567"})
	if err != nil || f.sender.calls() != before {
		t.Fatal("accepted begin retry sent again", err)
	}
	link, err := f.service.Begin(ctx, a, c.Begin{RequestID: reqID("link-email"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "Person@Example.Test"})
	if err != nil {
		t.Fatal(err)
	}
	confirmation, err := f.service.Confirm(ctx, a, c.Confirm{RequestID: reqID("confirm-link"), Challenge: link.Challenge, Code: f.sender.code("person@example.test")})
	if err != nil || confirmation.Outcome != "confirmed" {
		t.Fatal(confirmation, err)
	}
	b := f.bind(t, "returning", false)
	email := f.establish(t, b, c.Email, "person@example.test")
	if email.Subject != p.Subject {
		t.Fatal("linked email recovery minted another principal")
	}
	custody := f.bind(t, "returningphone", false)
	phone := f.establish(t, custody, c.Phone, "+353871234567")
	if phone.Subject != p.Subject {
		t.Fatal("phone recovery minted another principal")
	}
	foreign := f.bind(t, "other", false)
	other := f.establish(t, foreign, c.Email, "other@example.test")
	if other.Subject == p.Subject {
		t.Fatal("unlinked aliases were merged")
	}
	conflict, err := f.service.Begin(ctx, a, c.Begin{RequestID: reqID("link-conflict"), Channel: c.Email, Purpose: c.LinkIdentityChannel, Contact: "other@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.service.Confirm(ctx, a, c.Confirm{RequestID: reqID("confirm-conflict"), Challenge: conflict.Challenge, Code: f.sender.code("other@example.test")})
	if !errors.Is(err, c.ErrConflict) {
		t.Fatal("cross-subject alias accepted", err)
	}
	// These are emitted from executed production methods, never manufactured DTOs.
	if path := os.Getenv("GUEST_VERIFICATION_FIXTURES_PATH"); path != "" {
		raw, _ := json.MarshalIndent(struct {
			PhoneProof    c.Proof
			EmailRecovery c.Proof
			Confirmation  c.Confirmation
		}{p, email, confirmation}, "", "  ")
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChallengeRetryAttemptsResendAndDeadline(t *testing.T) {
	f := newFixture(t)
	e := f.bind(t, "challenge", false)
	ctx := context.Background()
	begin := c.Begin{RequestID: reqID("start"), Channel: c.Email, Purpose: c.EstablishIdentity, Contact: "a@example.test"}
	r, err := f.service.Begin(ctx, e, begin)
	if err != nil {
		t.Fatal(err)
	}
	original := f.sender.code("a@example.test")
	if _, err = f.service.Resend(ctx, e, c.Resend{RequestID: reqID("resend"), Challenge: r.Challenge}); !errors.Is(err, c.ErrRate) {
		t.Fatal("cooldown ignored", err)
	}
	f.clock.add(time.Minute)
	resend, err := f.service.Resend(ctx, e, c.Resend{RequestID: reqID("resend"), Challenge: r.Challenge})
	if err != nil || resend.ExpiresInSeconds != 540 {
		t.Fatal(resend, err)
	}
	wrong := c.Confirm{RequestID: reqID("old-code"), Challenge: r.Challenge, Code: original}
	out, err := f.service.Confirm(ctx, e, wrong)
	if err != nil || out.Outcome != "invalid_or_expired" {
		t.Fatal(out, err)
	}
	out, err = f.service.Confirm(ctx, e, wrong)
	if err != nil || out.Outcome != "invalid_or_expired" {
		t.Fatal("wrong-code retry", err)
	}
	good := c.Confirm{RequestID: reqID("correct-code"), Challenge: r.Challenge, Code: f.sender.code("a@example.test")}
	out, err = f.service.Confirm(ctx, e, good)
	if err != nil || out.Outcome != "confirmed" {
		t.Fatal(out, err)
	}
	again, err := f.service.Confirm(ctx, e, good)
	if err != nil || again.Outcome != out.Outcome || again.ProofID != out.ProofID || !again.Replayed || !again.Current.ProofCurrent {
		t.Fatal("accepted confirmation retry", again, err)
	}
	out, err = f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("consumed-other-id"), Challenge: r.Challenge, Code: good.Code})
	if err != nil || out.Outcome != "invalid_or_expired" {
		t.Fatal("one use violated", out, err)
	}
	good.Code = "00000000"
	if _, err = f.service.Confirm(ctx, e, good); !errors.Is(err, c.ErrConflict) {
		t.Fatal("changed body accepted", err)
	}
	other := f.bind(t, "exhaust", false)
	r, err = f.service.Begin(ctx, other, c.Begin{RequestID: reqID("attemptstart"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+12345"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		out, err = f.service.Confirm(ctx, other, c.Confirm{RequestID: reqID(fmt.Sprint("wrong", i)), Challenge: r.Challenge, Code: "incorrect"})
		if err != nil || out.Outcome != "invalid_or_expired" {
			t.Fatal(out, err)
		}
	}
	out, err = f.service.Confirm(ctx, other, c.Confirm{RequestID: reqID("after-exhaust"), Challenge: r.Challenge, Code: f.sender.code("+12345")})
	if err != nil || out.Outcome != "invalid_or_expired" {
		t.Fatal("attempt bound", out, err)
	}
	expired := f.bind(t, "expires", false)
	r, err = f.service.Begin(ctx, expired, c.Begin{RequestID: reqID("expiry-start"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+9999"})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(10 * time.Minute)
	out, err = f.service.Confirm(ctx, expired, c.Confirm{RequestID: reqID("expired"), Challenge: r.Challenge, Code: f.sender.code("+9999")})
	if err != nil || out.Outcome != "invalid_or_expired" {
		t.Fatal("expiry ignored", out, err)
	}
}

func TestNonverifiedContactAndRealProofSameStore(t *testing.T) {
	for _, signed := range []bool{false, true} {
		t.Run(fmt.Sprint("signed=", signed), func(t *testing.T) {
			f := newFixture(t)
			e := f.bind(t, "contact", signed)
			ctx := context.Background()
			b := f.binding(t, e)
			var result c.ContactValueResult
			collect := c.Collect{RequestID: reqID("collect"), Channel: c.Email, Contact: "contact@example.test", ExpiresAt: b.ContactUntil}
			consumerKey := fixtureKey("guest_test_consumer", "contact")
			err := f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				p, out, err := a.PrepareCollect(ctx, e, collect)
				if err != nil {
					return err
				}
				result = out
				consumer := struct {
					Handle  string
					Consent bool
				}{out.Current.Handle, false}
				if err = a.Apply(ctx, p); err != nil {
					return err
				}
				return a.Transaction().Set(ctx, record.NewRecordWithData(consumerKey, &consumer))
			})
			if err != nil {
				t.Fatal(err)
			}
			if f.sender.calls() != 0 || result.Current.Handle == "" {
				t.Fatal("nonverified collection sent challenge or lost handle")
			}
			var current c.ContactValue
			err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				var e2 error
				current, e2 = a.CurrentContact(ctx, e, result.Current.Handle)
				return e2
			})
			if err != nil || current != result.Current {
				t.Fatal(current, err)
			}
			challenge, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("verify-contact"), Channel: c.Email, Purpose: c.VerifyContact, ContactHandle: result.Current.Handle})
			if err != nil {
				t.Fatal(err)
			}
			confirmation, err := f.service.Confirm(ctx, e, c.Confirm{RequestID: reqID("verify-contact-confirm"), Challenge: challenge.Challenge, Code: f.sender.code("contact@example.test")})
			if err != nil || confirmation.Outcome != "confirmed" {
				t.Fatal(confirmation, err)
			}
			err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				p, err := a.CurrentContactProof(ctx, e, result.Current.Handle, confirmation.ProofID)
				if err != nil {
					return err
				}
				if p.Subject != "" || p.Channel != c.Email {
					t.Fatal("contact minted canonical identity")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			consumer := &struct {
				Handle  string
				Consent bool
			}{}
			if err = f.db.Get(ctx, record.NewRecordWithData(consumerKey, consumer)); err != nil || consumer.Consent {
				t.Fatal("proof granted consumer consent", err)
			}
			replace := collect
			replace.RequestID = reqID("replace")
			replace.Contact = "new@example.test"
			replace.ExpectedGeneration = 1
			replace.ReplaceHandle = result.Current.Handle
			var replaced c.ContactValueResult
			err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				p, out, err := a.PrepareCollect(ctx, e, replace)
				replaced = out
				if err != nil {
					return err
				}
				return a.Apply(ctx, p)
			})
			if err != nil || replaced.Current.Generation != 2 {
				t.Fatal(replaced, err)
			}
			err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				_, err := a.CurrentContactProof(ctx, e, result.Current.Handle, confirmation.ProofID)
				return err
			})
			if !errors.Is(err, c.ErrDenied) {
				t.Fatal("replaced contact proof still active", err)
			}
			err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
				p, out, err := a.PrepareCollect(ctx, e, collect)
				if err != nil {
					return err
				}
				if out.OperationGeneration != 1 || out.Current.Handle != replaced.Current.Handle {
					t.Fatal("old collect replay reinstalled prior handle")
				}
				return a.Apply(ctx, p)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSourcePhoneReadinessClosedAndSenderOutcomes(t *testing.T) {
	f := newFixture(t)
	e := f.bind(t, "readiness", false)
	ctx := context.Background()
	f.floor.PhoneQualified = false
	f.put(t, floorKey("test"), &f.floor)
	if _, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("phone"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+1234"}); !errors.Is(err, c.ErrDenied) {
		t.Fatal("unqualified phone activated", err)
	}
	f.sender.fail = true
	r, err := f.service.Begin(ctx, e, c.Begin{RequestID: reqID("emailfail"), Channel: c.Email, Purpose: c.EstablishIdentity, Contact: "safe@example.test"})
	if err != nil || r.Outcome != "accepted" {
		t.Fatal("provider detail escaped", r, err)
	}
	if len(f.sender.outcomes) != 1 || f.sender.outcomes[0] != c.DeliveryFailed {
		t.Fatal("delivery outcome lost")
	}
	err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error { _, err := a.CurrentIdentity(ctx, e); return err })
	if !errors.Is(err, c.ErrDenied) {
		t.Fatal("delivery minted proof", err)
	}
}

func TestConcurrentSameAliasUsesOneCanonicalSubject(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.bind(t, "concurrentA", false)
	b := f.bind(t, "concurrentB", false)
	r1, err := f.service.Begin(ctx, a, c.Begin{RequestID: reqID("ca"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+3538000"})
	if err != nil {
		t.Fatal(err)
	}
	code1 := f.sender.code("+3538000")
	r2, err := f.service.Begin(ctx, b, c.Begin{RequestID: reqID("cb"), Channel: c.Phone, Purpose: c.EstablishIdentity, Contact: "+3538000"})
	if err != nil {
		t.Fatal(err)
	}
	code2 := f.sender.code("+3538000")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, r := range []c.ChallengeResult{r1, r2} {
		wg.Add(1)
		go func(i int, r c.ChallengeResult) {
			defer wg.Done()
			_, err := f.service.Confirm(ctx, []evidence{a, b}[i], c.Confirm{RequestID: reqID(fmt.Sprint("cc", i)), Challenge: r.Challenge, Code: []string{code1, code2}[i]})
			errs <- err
		}(i, r)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for _, e := range []evidence{a, b} {
		err = f.service.Transact(ctx, func(ctx context.Context, a *Attempt) error {
			p, err := a.CurrentIdentity(ctx, e)
			if err == nil {
				ids = append(ids, p.Subject)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if ids[0] != ids[1] {
		t.Fatal("concurrent alias allocated two subjects")
	}
}
