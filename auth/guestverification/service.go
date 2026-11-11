// Copyright 2026 Sneat Co.
package guestverification

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	c "github.com/sneat-co/sneat-core-modules/auth/contract4guestverification"
	"github.com/sneat-co/sneat-go-core/emails"
)

type Config struct {
	Issuer, Realm, ActiveKey, From string
	// AliasKey and CodeKey are stable and separate from rotating encryption keys.
	AliasKey, CodeKey []byte
	EncryptionKeys    map[string][]byte
}
type Ports struct {
	Authenticator c.Authenticator
	Floor         c.FloorReader
	Operator      c.Operator
	Email         emails.Client
	Phone         c.PhoneCodeDelivery
	Observer      c.Observer
	Now           func() time.Time
	Random        io.Reader
}
type Service struct {
	db     dal.DB
	config Config
	ports  Ports
	keys   map[string]cipher.AEAD
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var requestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{22,128}$`)
var mailbox = regexp.MustCompile(`^[a-zA-Z0-9.!#$%&'*+/=?^_\x60{|}~-]+@[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+$`)
var telephone = regexp.MustCompile(`^\+[1-9][0-9]{0,14}$`)

func New(db dal.DB, config Config, ports Ports) (*Service, error) {
	if db == nil || !identifier.MatchString(config.Issuer) || !identifier.MatchString(config.Realm) || len(config.AliasKey) != 32 || len(config.CodeKey) != 32 || ports.Authenticator == nil || ports.Floor == nil || ports.Operator == nil || config.From == "" {
		return nil, c.ErrInvalid
	}
	keys := map[string]cipher.AEAD{}
	for id, key := range config.EncryptionKeys {
		if !identifier.MatchString(id) || len(key) != 32 {
			return nil, c.ErrInvalid
		}
		block, _ := aes.NewCipher(key)
		aead, _ := cipher.NewGCM(block)
		keys[id] = aead
	}
	if keys[config.ActiveKey] == nil {
		return nil, c.ErrInvalid
	}
	config.AliasKey = append([]byte(nil), config.AliasKey...)
	config.CodeKey = append([]byte(nil), config.CodeKey...)
	config.EncryptionKeys = nil
	if ports.Now == nil {
		ports.Now = time.Now
	}
	if ports.Random == nil {
		ports.Random = rand.Reader
	}
	return &Service{db: db, config: config, ports: ports, keys: keys}, nil
}

// Attempt is bound to one native transaction invocation, including retries. All
// plans are opaque and all reads (including consumer reads) must precede writes.
type Attempt struct {
	service    *Service
	tx         *orderedTx
	live       bool
	now        time.Time
	deliveries []delivery
	fault      error
	reserved   bool
}
type orderedTx struct {
	dal.ReadwriteTransaction
	wrote bool
	live  *bool
	fault *error
}

func (t *orderedTx) Get(ctx context.Context, r record.Record) error {
	if !*t.live || t.wrote {
		return c.ErrOrder
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}
func (t *orderedTx) GetMulti(ctx context.Context, r []record.Record) error {
	if !*t.live || t.wrote {
		return c.ErrOrder
	}
	return t.ReadwriteTransaction.GetMulti(ctx, r)
}
func (t *orderedTx) Set(ctx context.Context, r record.Record) error {
	if !*t.live {
		return c.ErrOrder
	}
	t.wrote = true
	err := t.ReadwriteTransaction.Set(ctx, r)
	if err != nil {
		*t.fault = err
	}
	return err
}
func (t *orderedTx) Delete(ctx context.Context, k *record.Key) error {
	if !*t.live {
		return c.ErrOrder
	}
	t.wrote = true
	err := t.ReadwriteTransaction.Delete(ctx, k)
	if err != nil {
		*t.fault = err
	}
	return err
}
func (t *orderedTx) SetMulti(ctx context.Context, rs []record.Record) error {
	for _, r := range rs {
		if err := t.Set(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
func (t *orderedTx) DeleteMulti(ctx context.Context, ks []*record.Key) error {
	for _, k := range ks {
		if err := t.Delete(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

// The shared prepare/apply seam permits keyed reads and explicit prepared sets
// and deletes only. Implicit read-modify-write helpers and live query readers
// cannot cross this boundary and bypass its read-before-write guard.
func (t *orderedTx) Insert(context.Context, record.Record, ...dal.InsertOption) error {
	return c.ErrOrder
}
func (t *orderedTx) InsertMulti(context.Context, []record.Record, ...dal.InsertOption) error {
	return c.ErrOrder
}
func (t *orderedTx) Update(context.Context, *record.Key, []update.Update, ...dal.Precondition) error {
	return c.ErrOrder
}
func (t *orderedTx) UpdateRecord(context.Context, record.Record, []update.Update, ...dal.Precondition) error {
	return c.ErrOrder
}
func (t *orderedTx) UpdateMulti(context.Context, []*record.Key, []update.Update, ...dal.Precondition) error {
	return c.ErrOrder
}
func (t *orderedTx) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	return nil, c.ErrOrder
}
func (t *orderedTx) ExecuteQueryToRecordsetReader(context.Context, dal.Query, ...recordset.Option) (dal.RecordsetReader, error) {
	return nil, c.ErrOrder
}
func (a *Attempt) Transaction() dal.ReadwriteTransaction { return a.tx }

// Transact is the same-store composition seam. Consumer preparation uses this
// attempt's Transaction, then applies its own writes and the opaque auth plans.
// Delivery executes only after known commit success, never inside a retry.
func (s *Service) Transact(ctx context.Context, work func(context.Context, *Attempt) error) error {
	committed, err := s.runAttempt(ctx, work)
	if err != nil {
		return err
	}
	for _, d := range committed {
		s.deliver(ctx, d)
	}
	return nil
}

func (s *Service) runAttempt(ctx context.Context, work func(context.Context, *Attempt) error) ([]delivery, error) {
	var committed []delivery
	err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		a := &Attempt{service: s, live: true, now: s.ports.Now().UTC()}
		a.tx = &orderedTx{ReadwriteTransaction: tx, live: &a.live, fault: &a.fault}
		defer func() { a.live = false }()
		if err := work(ctx, a); err != nil {
			return err
		}
		if a.fault != nil {
			return a.fault
		}
		committed = append([]delivery(nil), a.deliveries...)
		return nil
	})
	return committed, err
}

type write struct {
	key   *record.Key
	value any
}
type Plan struct {
	attempt       *Attempt
	writes        []write
	deliveries    []delivery
	applied       bool
	proof         *c.Proof
	signedContact *c.Binding
	signedResend  *preparedSignedResend
}

// PreparedProof supplies owning authority for a consumer's same-transaction
// linkage preparation before writes. It is never reconstructed from a posted DTO.
func (a *Attempt) PreparedProof(p *Plan) (c.Proof, error) {
	if p == nil || p.attempt != a || !a.live || a.tx.wrote || p.applied || p.proof == nil {
		return c.Proof{}, c.ErrOrder
	}
	return *p.proof, nil
}

func (a *Attempt) Apply(ctx context.Context, p *Plan) error {
	if p == nil || p.attempt != a || !a.live || p.applied {
		return c.ErrOrder
	}
	if r := p.signedResend; r != nil && r.requiresLimit {
		if r.cutoff.IsZero() {
			return c.ErrOrder
		}
		if !a.service.ports.Now().Before(r.cutoff) {
			return c.ErrDenied
		}
	}
	p.applied = true
	for _, w := range p.writes {
		if err := a.tx.Set(ctx, record.NewRecordWithData(w.key, w.value)); err != nil {
			return err
		}
	}
	a.deliveries = append(a.deliveries, p.deliveries...)
	return nil
}
func (a *Attempt) plan() *Plan { return &Plan{attempt: a} }
func (a *Attempt) reserve() error {
	if !a.live || a.tx.wrote || a.reserved {
		return c.ErrOrder
	}
	a.reserved = true
	return nil
}
func (s *Service) key(collection, id string) *record.Key {
	parent := record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), "guestVerificationRealms", s.config.Realm)
	return record.NewKeyWithParentAndID(parent, collection, id)
}

type envelope struct {
	Version   int       `firestore:"version"`
	ID        string    `firestore:"id"`
	ExpiresAt time.Time `firestore:"expiresAt"`
	JSON      string    `firestore:"json"`
}

func (a *Attempt) load(ctx context.Context, collection, id string, out any) (bool, error) {
	found, _, err := a.loadWithExpiry(ctx, collection, id, out)
	return found, err
}

func (a *Attempt) loadWithExpiry(ctx context.Context, collection, id string, out any) (bool, time.Time, error) {
	if !identifier.MatchString(id) {
		return false, time.Time{}, c.ErrInvalid
	}
	d := &envelope{}
	rec := record.NewRecordWithData(a.service.key(collection, id), d)
	err := a.tx.Get(ctx, rec)
	if record.IsNotFound(err) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	if rec.Error() != nil {
		return false, time.Time{}, rec.Error()
	}
	if d.Version != 1 || d.ID != id || d.ExpiresAt.IsZero() || len(d.JSON) > 64000 {
		return false, time.Time{}, c.ErrUnavailable
	}
	dec := json.NewDecoder(strings.NewReader(d.JSON))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil {
		return false, time.Time{}, c.ErrUnavailable
	}
	var tail any
	if dec.Decode(&tail) != io.EOF {
		return false, time.Time{}, c.ErrUnavailable
	}
	return true, d.ExpiresAt, nil
}
func (p *Plan) save(collection, id string, value any, until time.Time) {
	raw, _ := json.Marshal(value)
	p.writes = append(p.writes, write{p.attempt.service.key(collection, id), &envelope{1, id, until, string(raw)}})
}
func (s *Service) digest(domain string, values ...any) string {
	raw, _ := json.Marshal(append([]any{domain}, values...))
	h := hmac.New(sha256.New, s.config.AliasKey)
	_, _ = h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Service) randomID() (string, error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(s.ports.Random, raw); err != nil {
		return "", c.ErrUnavailable
	}
	return hex.EncodeToString(raw), nil
}
func normalize(channel c.Channel, value string) (string, error) {
	v := strings.Trim(value, " \t\r\n")
	if channel == c.Email && len(v) <= 320 && mailbox.MatchString(v) {
		return strings.ToLower(v), nil
	}
	if channel == c.Phone && telephone.MatchString(v) {
		return v, nil
	}
	return "", c.ErrInvalid
}
func (a *Attempt) authenticate(ctx context.Context, evidence any, write bool) (c.Binding, c.Floor, error) {
	return a.authenticateContact(ctx, evidence, write, false)
}

func (a *Attempt) contactFloor(ctx context.Context, write bool) (c.Floor, error) {
	s := a.service
	f, err := s.ports.Floor.Current(ctx, a.tx, s.config.Realm)
	if err != nil {
		return f, err
	}
	if f.Version != 1 || f.Generation < 1 || !f.Readers || !f.Privacy || !f.Lifecycle || !f.Cleanup || !f.CompatibleReplicas || write && !f.Writers || f.ActiveKey != s.config.ActiveKey {
		return f, c.ErrUnavailable
	}
	return f, a.checkLineage(ctx)
}

func (a *Attempt) authenticateContact(ctx context.Context, evidence any, write, signedOwn bool) (c.Binding, c.Floor, error) {
	s := a.service
	f, err := a.contactFloor(ctx, write)
	if err != nil {
		return c.Binding{}, f, err
	}
	b, err := s.ports.Authenticator.Authenticate(ctx, a.tx, evidence)
	if err != nil {
		return b, f, err
	}
	if b.Scope == "" || b.Target == "" || b.Network == "" || !identifier.MatchString(b.Custody) || !identifier.MatchString(b.Session) || b.SessionGeneration < 1 || b.CustodyGeneration < 1 || !a.now.Before(b.Until) || b.Until.After(a.now.Add(24*time.Hour)) || (b.Visitor == "") == (b.UID == "") || signedOwn && b.UID == "" {
		return b, f, c.ErrDenied
	}
	var retired retirement
	if ok, e := a.load(ctx, "scopeRetirements", s.digest("scope-retirement", b.Scope), &retired); e != nil {
		return b, f, e
	} else if ok {
		return b, f, c.ErrDenied
	}
	if b.Visitor != "" {
		if ok, e := a.load(ctx, "custodyRetirements", s.digest("custody-retirement", b.Scope, b.Custody), &retired); e != nil {
			return b, f, e
		} else if ok {
			return b, f, c.ErrDenied
		}
	}
	if _, err = a.readSession(ctx, b, signedOwn); err != nil {
		return b, f, err
	}
	return b, f, nil
}
func sameBinding(x, y c.Binding) bool {
	return x.Target == y.Target && sameSessionAuthority(x, y)
}

func sameSessionAuthority(x, y c.Binding) bool {
	return x.Scope == y.Scope && x.Custody == y.Custody && x.Session == y.Session && x.SessionGeneration == y.SessionGeneration && x.CustodyGeneration == y.CustodyGeneration && x.Visitor == y.Visitor && x.UID == y.UID
}
func (a *Attempt) channelReady(b c.Binding, f c.Floor, ch c.Channel) bool {
	return ch == c.Email && b.EmailAllowed && f.EmailQualified && a.service.ports.Email != nil || ch == c.Phone && b.PhoneAllowed && f.PhoneQualified && a.service.ports.Phone != nil
}

type sealed struct{ Key, Data string }

func (s *Service) seal(value, aad string) (sealed, error) {
	a := s.keys[s.config.ActiveKey]
	nonce := make([]byte, a.NonceSize())
	if _, err := io.ReadFull(s.ports.Random, nonce); err != nil {
		return sealed{}, c.ErrUnavailable
	}
	return sealed{s.config.ActiveKey, hex.EncodeToString(a.Seal(nonce, nonce, []byte(value), []byte(aad)))}, nil
}
func (s *Service) open(value sealed, aad string) (string, error) {
	a := s.keys[value.Key]
	raw, err := hex.DecodeString(value.Data)
	if err != nil || a == nil || len(raw) < a.NonceSize() {
		return "", c.ErrUnavailable
	}
	plain, err := a.Open(nil, raw[:a.NonceSize()], raw[a.NonceSize():], []byte(aad))
	if err != nil {
		return "", c.ErrUnavailable
	}
	return string(plain), nil
}

type delivery struct {
	Channel c.Channel
	Value   c.Delivery
	signed  *signedContactDelivery
}

type signedContactDelivery struct {
	binding    c.Binding
	handle     string
	generation int64
}

func challengeDelivery(b c.Binding, v challenge, id, destination, code string) delivery {
	d := delivery{Channel: v.Channel, Value: c.Delivery{Destination: destination, Code: code, Challenge: id, ExpiresAt: v.ExpiresAt}}
	if b.UID != "" && v.Purpose == c.VerifyContact {
		d.signed = &signedContactDelivery{b, v.ContactHandle, v.ValueGeneration}
	}
	return d
}

func (s *Service) deliver(ctx context.Context, d delivery) {
	var err error
	if d.signed != nil {
		d.Value.ExpiresAt, err = s.currentSignedDeliveryDeadline(ctx, d)
	}
	if err == nil {
		if d.Channel == c.Email {
			_, err = s.ports.Email.Send(ctx, emails.Email{From: s.config.From, To: []string{d.Value.Destination}, Subject: "Your verification code", Text: d.Value.Code})
		} else {
			err = s.ports.Phone.Send(ctx, d.Value)
		}
	}
	if s.ports.Observer != nil {
		outcome := c.Sent
		if err != nil {
			outcome = c.DeliveryFailed
		}
		s.ports.Observer.Observe(ctx, outcome)
	}
}

// Provider calls run after commit. Recheck the exact signed contact and scope
// immediately before dispatch in case maintenance changed them after commit.
func (s *Service) currentSignedDeliveryDeadline(ctx context.Context, d delivery) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b := d.signed.binding
	until := d.Value.ExpiresAt
	_, err := s.runAttempt(ctx, func(ctx context.Context, a *Attempt) error {
		f, err := a.contactFloor(ctx, true)
		if err != nil {
			return err
		}
		if !a.now.Before(b.Until) || !a.now.Before(d.Value.ExpiresAt) || !a.channelReady(b, f, d.Channel) {
			return c.ErrDenied
		}
		var retired retirement
		closed, err := a.load(ctx, "scopeRetirements", s.digest("scope-retirement", b.Scope), &retired)
		if err != nil {
			return err
		}
		if closed {
			return c.ErrDenied
		}
		session, err := a.session(ctx, b)
		if err != nil {
			return err
		}
		v, err := a.contact(ctx, b, d.signed.handle, true)
		if err != nil {
			return err
		}
		if v.Value.Generation != d.signed.generation || v.Value.Channel != d.Channel {
			return c.ErrDenied
		}
		until = earlierDeadline(d.Value.ExpiresAt, v.effectiveUntil)
		until = earlierDeadline(until, earlierDeadline(b.Until, session.Binding.Until))
		return nil
	})
	if err == nil && !s.ports.Now().Before(until) {
		err = c.ErrDenied
	}
	return until, err
}
