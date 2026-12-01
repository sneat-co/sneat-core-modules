// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/aichat/ai/decision/compose"
	"github.com/strongo/aichat/ai/decision/rules"
	"github.com/strongo/logus"
)

// Provider names the decision endpoint's telemetry and trace use. A provider
// reports one of these as its decision.Provider.Name() so the server can tell
// what answered without matching substrings of a free-form name.
const (
	// DecisionCacheName is the name of CachingProvider. A response answered by
	// it carries model "decision-cache" and no usage.
	DecisionCacheName = "decision-cache"
	// ProviderJev is the name of the real Jev (TypeSafe) engine.
	ProviderJev = "jev"
	// ProviderLLMDecider is the name of the general-LLM decider (an emulator of
	// Jev: its confidence is self-reported, never calibrated).
	ProviderLLMDecider = "llm-decider"
)

// DefaultDecisionCacheTTL is how long a cached decision lives after its last
// hit (hero-demo design, layer 2).
const DefaultDecisionCacheTTL = 30 * 24 * time.Hour

// DefaultDecisionCacheMaxAge is the longest an entry lives from the moment it was
// stored, however often it is hit: a sliding TTL alone would keep a popular
// answer (and the model version that produced it) alive indefinitely.
const DefaultDecisionCacheMaxAge = 90 * 24 * time.Hour

// touchTimeout bounds the background write that records a hit.
const touchTimeout = 2 * time.Second

// DecisionCacheEntry is the stored form of one cached decision. It holds no
// question text: the key is a hash, and a decision that carries text extracted
// from the question (slots, a reference expression) is never stored.
//
// It does hold the option ids of the request's taxonomy that the decision picked
// and scored (Decision.Scores keys, the chosen module and intent). The taxonomy is
// supplied by the caller, so an id can be a caller's own name (a table or field of
// a private schema). That is why the cache is enabled per product
// (DecisionCacheConfig.Products) and only for products whose taxonomy is public or
// shared, such as the public demo project; do not enable it for a product whose
// option ids are private to one user.
//
// Decision is JSON, the wire form of decision.Decision. A decision that was
// stored and read back is NOT actionable (aichat v0.7.0): CachingProvider
// re-judges it on every hit.
type DecisionCacheEntry struct {
	Product string
	// Engine and Model identify what produced the decision. Both are also part
	// of the key, so a different engine or model never reads this entry.
	Engine   string
	Model    string
	Decision string
	// CreatedAt is when the entry was first stored; LastHitAt when it last
	// answered a request; ExpiresAt is LastHitAt (or CreatedAt) plus the TTL.
	CreatedAt time.Time
	LastHitAt time.Time
	ExpiresAt time.Time
	HitCount  int64
}

// DecisionCacheStore persists cached decisions by key (see facade4aicloud for
// the Firestore-backed implementation). Every method may fail: the cache is an
// optimisation, so CachingProvider logs a store error and carries on as if the
// entry were absent.
type DecisionCacheStore interface {
	// Get returns the entry for key; found is false (and err nil) when there is none.
	Get(ctx context.Context, key string) (entry DecisionCacheEntry, found bool, err error)
	// Put stores entry under key, replacing any earlier one.
	Put(ctx context.Context, key string, entry DecisionCacheEntry) error
	// Touch records a refresh of a hit: it increments the hit count, sets the
	// last-hit time to now and the expiry to expiresAt. Touching a missing entry is
	// not an error. CachingProvider refreshes only when the expiry would move by a
	// meaningful amount, so the hit count counts refreshes, not every hit.
	Touch(ctx context.Context, key string, now, expiresAt time.Time) error
}

// DecisionCacheConfig configures NewCachingProvider.
type DecisionCacheConfig struct {
	// Inner is the engine (typically a compose strategy) the cache wraps.
	Inner decision.Provider
	// Store persists the entries.
	Store DecisionCacheStore
	// Policy judges an answer before it is stored and again on every hit. Zero
	// means decision.NarrowingPolicy(). Only a calibrated decision the policy
	// selected is stored.
	Policy decision.SelectionPolicy
	// Engine and Model identify the engine whose answers are cached, and are part
	// of the key. Engine defaults to Inner.Name(). Model is REQUIRED (a key that
	// does not name the model would keep serving an old model's answers after an
	// upgrade): pin it to a version ("jev-1.13.0"), not an alias that moves.
	Engine string
	Model  string
	// TTL is how long an entry lives after its last hit; zero means
	// DefaultDecisionCacheTTL.
	TTL time.Duration
	// MaxAge is the longest an entry lives from the time it was stored, however
	// often it is hit; zero means DefaultDecisionCacheMaxAge.
	MaxAge time.Duration
	// RefreshGain is how much a hit must extend an entry's expiry before the hit
	// is written back (in the background); zero means TTL/2. It keeps a hit off
	// the write path: a hot entry is rewritten at most once per RefreshGain.
	RefreshGain time.Duration
	// Products lists the products whose decisions are cached. It is REQUIRED: a
	// stored entry holds option ids from the caller's taxonomy (see
	// DecisionCacheEntry), so caching is opt-in per product, never "every
	// product". Other products pass straight through to Inner.
	Products []string
	// Now returns the current time; defaults to time.Now.
	Now func() time.Time
}

// CachingProvider (name "decision-cache") is a decorator over the engine
// strategy: on a miss it asks the wrapped provider and stores a passing,
// calibrated decision; on a hit no model runs. It is a decorator rather than a
// chain provider because a chain provider never sees the next provider's
// answer, so it could not fill itself.
//
// A stored decision is content, not a verdict (aichat v0.7.0): a hit is
// re-judged with the cache's selection policy before it is returned, and a
// stored decision the policy no longer accepts is a miss.
type CachingProvider struct {
	inner    decision.Provider
	traced   decision.TracedProvider
	store    DecisionCacheStore
	judge    decision.Chain
	engine   string
	model    string
	ttl      time.Duration
	maxAge   time.Duration
	gain     time.Duration
	products map[string]bool
	now      func() time.Time
	// async runs a background task (the write that records a hit); a seam so
	// tests can run it inline.
	async func(func())
	// flights are the misses in progress, by key: a concurrent identical miss
	// waits for the first instead of asking the engine again.
	mu      sync.Mutex
	flights map[string]*flight
	// touching are the keys with a hit being recorded in the background: one
	// in-flight write per key.
	touching map[string]bool
	// marshal is the JSON encoder used to digest the request; a seam so the
	// error path is testable.
	marshal func(any) ([]byte, error)
}

// flight is one request in progress for a key. Before done is closed the leader
// sets shared when it got an answer (or an abstention) from the engine without an
// error: d and ok are then what every waiter already waiting is served, whether or
// not the answer is one worth storing (an uncertain answer is shared for this
// flight only, never stored). An error is not shared: each waiter asks again,
// because it carries the leader's own refusal or failure, not an answer.
type flight struct {
	done   chan struct{}
	d      decision.Decision
	ok     bool
	shared bool
}

var (
	_ decision.TracedProvider = (*CachingProvider)(nil)
	_ decision.Provider       = (*CachingProvider)(nil)
	_ SpendReserving          = (*CachingProvider)(nil)
)

// NewCachingProvider builds a CachingProvider from cfg, applying defaults.
func NewCachingProvider(cfg DecisionCacheConfig) (*CachingProvider, error) {
	if cfg.Inner == nil {
		return nil, errors.New("aicloud: decision cache needs an inner provider")
	}
	if cfg.Store == nil {
		return nil, errors.New("aicloud: decision cache needs a store")
	}
	if cfg.Model == "" {
		return nil, errors.New("aicloud: decision cache needs the engine's model version (it is part of the key)")
	}
	if len(cfg.Products) == 0 {
		return nil, errors.New("aicloud: decision cache needs the products it may cache (entries hold the caller's taxonomy ids)")
	}
	policy := cfg.Policy
	if policy == (decision.SelectionPolicy{}) {
		policy = decision.NarrowingPolicy()
	}
	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("aicloud: decision cache policy: %w", err)
	}
	c := &CachingProvider{
		inner: cfg.Inner, store: cfg.Store, engine: cfg.Engine, model: cfg.Model,
		ttl: cfg.TTL, maxAge: cfg.MaxAge, gain: cfg.RefreshGain, now: cfg.Now, marshal: func(v any) ([]byte, error) {
			return json.Marshal(v, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
		},
		judge:   decision.Chain{Policy: &policy},
		async:   func(f func()) { go f() },
		flights: map[string]*flight{}, touching: map[string]bool{},
	}
	if c.engine == "" {
		c.engine = cfg.Inner.Name()
	}
	if c.ttl <= 0 {
		c.ttl = DefaultDecisionCacheTTL
	}
	if c.maxAge <= 0 {
		c.maxAge = DefaultDecisionCacheMaxAge
	}
	if c.gain <= 0 {
		c.gain = c.ttl / 2
	}
	if c.now == nil {
		c.now = time.Now
	}
	if tp, ok := cfg.Inner.(decision.TracedProvider); ok {
		c.traced = tp
	} else {
		// compose.Single gives a plain provider the same Report shape (and error
		// classification) as every combinator, so a miss lists the engine that ran.
		c.traced = compose.Single(cfg.Inner, compose.WithName(cfg.Inner.Name()))
	}
	c.products = make(map[string]bool, len(cfg.Products))
	for _, p := range cfg.Products {
		c.products[p] = true
	}
	return c, nil
}

// Name implements decision.Provider.
func (c *CachingProvider) Name() string { return DecisionCacheName }

// ReservesSpend implements SpendReserving: the cache reserves spend (ReserveSpend)
// right before it asks the wrapped engine, and never on a hit.
func (c *CachingProvider) ReservesSpend() bool { return true }

// DecisionTimeout forwards the wrapped provider's own timeout (0 when it has
// none, which leaves decision.Chain its default), so the cache never shortens
// what the engine behind it was promised.
func (c *CachingProvider) DecisionTimeout() time.Duration {
	if dt, ok := c.inner.(interface{ DecisionTimeout() time.Duration }); ok {
		return dt.DecisionTimeout()
	}
	return 0
}

// Decide implements decision.Provider.
func (c *CachingProvider) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	d, ok, _, err := c.DecideTraced(ctx, req)
	return d, ok, err
}

// DecideTraced implements decision.TracedProvider. On a hit the report names
// "decision-cache" as the answering engine; on a miss it is the wrapped
// provider's own report, so the chain's trace lists the engines that really ran.
func (c *CachingProvider) DecideTraced(ctx context.Context, req decision.Request) (decision.Decision, bool, decision.Report, error) {
	key, cacheable := c.key(req)
	if !cacheable {
		return c.callEngine(ctx, req)
	}
	start := c.now()
	f, leader := c.join(key)
	if !leader {
		// An identical request is already being answered (read from the store, or
		// asked of the engine): wait for it rather than pay for a second answer. If
		// it ended in an error rather than an answer, ask the engine ourselves.
		select {
		case <-f.done:
			if f.shared {
				return f.d, f.ok, c.sharedReport(start, f.ok), nil
			}
		case <-ctx.Done():
			return decision.Decision{}, false, decision.Report{}, ctx.Err()
		}
		return c.callEngine(ctx, req)
	}
	defer c.leave(key, f)
	// Only the leader reads the store, so a request that arrives just after the
	// previous leader stored its answer finds it here instead of asking again.
	if d, hit := c.lookup(ctx, key, req, start); hit {
		f.d, f.ok, f.shared = d, true, true
		return d, true, c.hitReport(start), nil
	}
	d, ok, rep, err := c.callEngine(ctx, req)
	if err != nil {
		return d, ok, rep, err
	}
	f.d, f.ok, f.shared = d, ok, true
	if ok {
		if judged, storable := c.save(ctx, key, req, d, rep); storable {
			f.d = judged
		}
	}
	return d, ok, rep, nil
}

// callEngine asks the wrapped engine, after reserving the spend it will cost: a
// request that is over a ceiling never reaches the engine, while a cache hit (which
// never gets here) is served regardless.
func (c *CachingProvider) callEngine(ctx context.Context, req decision.Request) (decision.Decision, bool, decision.Report, error) {
	if err := ReserveSpend(ctx); err != nil {
		return decision.Decision{}, false, decision.Report{}, err
	}
	return c.traced.DecideTraced(ctx, req)
}

// hitReport is the report of an answer served without asking an engine.
func (c *CachingProvider) hitReport(start time.Time) decision.Report {
	return decision.Report{
		Engine: DecisionCacheName,
		Attempts: []decision.Attempt{{
			Provider: DecisionCacheName, Outcome: decision.AttemptDecided, Latency: c.now().Sub(start),
		}},
	}
}

// sharedReport is the report of an answer taken from the request that was already
// asking the engine: no engine ran for this caller.
func (c *CachingProvider) sharedReport(start time.Time, answered bool) decision.Report {
	outcome := decision.AttemptDecided
	if !answered {
		outcome = decision.AttemptAbstained
	}
	return decision.Report{
		Engine:   DecisionCacheName,
		Attempts: []decision.Attempt{{Provider: DecisionCacheName, Outcome: outcome, Latency: c.now().Sub(start)}},
	}
}

// join registers a miss in progress for key. leader is true for the first caller,
// which must call leave when it is done; later callers get the first's flight.
func (c *CachingProvider) join(key string) (f *flight, leader bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.flights[key]; ok {
		return f, false
	}
	f = &flight{done: make(chan struct{})}
	c.flights[key] = f
	return f, true
}

// leave ends the leader's flight and wakes its waiters.
func (c *CachingProvider) leave(key string, f *flight) {
	c.mu.Lock()
	delete(c.flights, key)
	c.mu.Unlock()
	close(f.done)
}

// expiry is when an entry created at created, touched at now, expires: the TTL
// after now, but never later than MaxAge after it was stored.
func (c *CachingProvider) expiry(created, now time.Time) time.Time {
	return minTime(now.Add(c.ttl), created.Add(c.maxAge))
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// lookup returns the cached decision for key, re-judged. Anything short of a
// decision the policy still selects (no entry, an error, an expired or
// undecodable entry, a refusal, an answer that names an option the request's
// taxonomy does not have) is a miss.
func (c *CachingProvider) lookup(ctx context.Context, key string, req decision.Request, now time.Time) (decision.Decision, bool) {
	entry, found, err := c.store.Get(ctx, key)
	if err != nil {
		logus.Warningf(ctx, "aicloud: decision cache read failed: %v", err)
		return decision.Decision{}, false
	}
	// An entry is expired past its TTL or past its maximum age; a missing time
	// (a damaged entry) reads as expired.
	if !found || !now.Before(entry.ExpiresAt) || !now.Before(entry.CreatedAt.Add(c.maxAge)) {
		return decision.Decision{}, false
	}
	var stored decision.Decision
	if err := json.Unmarshal([]byte(entry.Decision), &stored, jsonv1.DefaultOptionsV1()); err != nil {
		logus.Warningf(ctx, "aicloud: decision cache entry is not a decision: %v", err)
		return decision.Decision{}, false
	}
	// A decoded decision is not actionable: judge it again, under the current
	// policy and the current request's taxonomy.
	d, ok := c.judge.Rejudge(stored, req.Taxonomy)
	if !ok || !cacheable(d) || !scoresKnown(d, req.Taxonomy) {
		return decision.Decision{}, false
	}
	if next := c.expiry(entry.CreatedAt, now); next.Sub(entry.ExpiresAt) >= c.gain {
		// Record the hit in the background and only when it extends the entry
		// meaningfully: the answer does not wait for a write, and a hot entry is
		// not rewritten on every hit.
		if !c.beginTouch(key) {
			return d, true // a write for this key is already on its way
		}
		bg := context.WithoutCancel(ctx)
		c.async(func() {
			defer c.endTouch(key)
			bg, cancel := context.WithTimeout(bg, touchTimeout)
			defer cancel()
			if err := c.store.Touch(bg, key, now, next); err != nil {
				logus.Warningf(bg, "aicloud: decision cache hit not recorded: %v", err)
			}
		})
	}
	return d, true
}

// beginTouch claims the background write that records a hit on key; false when
// one is already in flight.
func (c *CachingProvider) beginTouch(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.touching[key] {
		return false
	}
	c.touching[key] = true
	return true
}

func (c *CachingProvider) endTouch(key string) {
	c.mu.Lock()
	delete(c.touching, key)
	c.mu.Unlock()
}

// scoresKnown reports whether every score key of d names an option of the
// taxonomy: a module, an intent (bare, for a choose:<role> request), a
// module/intent pair, or the engine's "other". A stored answer with any other key
// was not produced for this taxonomy.
func scoresKnown(d decision.Decision, t decision.Taxonomy) bool {
	known := map[string]bool{"other": true}
	for _, m := range t.Modules {
		known[m.Name] = true
		for _, in := range m.Intents {
			known[in], known[m.Name+"/"+in] = true, true
		}
	}
	for k := range d.Scores {
		if !known[k] {
			return false
		}
	}
	return true
}

// save stores d if it passes: valid for the request's taxonomy, selected by the
// policy, calibrated, and free of text taken from the question. It returns the
// judged decision and whether it is storable (a failed write still leaves it
// storable, so concurrent identical requests may share it).
func (c *CachingProvider) save(ctx context.Context, key string, req decision.Request, d decision.Decision, rep decision.Report) (decision.Decision, bool) {
	judged, ok := c.judge.Rejudge(d, req.Taxonomy)
	if !ok || !cacheable(judged) {
		return decision.Decision{}, false
	}
	data, err := c.marshal(judged)
	if err != nil {
		logus.Warningf(ctx, "aicloud: decision cache could not encode a decision: %v", err)
		return judged, true
	}
	now := c.now()
	engine := rep.Engine
	if engine == "" {
		engine = c.engine
	}
	entry := DecisionCacheEntry{
		Product: req.Product, Engine: engine, Model: judged.Model, Decision: string(data),
		CreatedAt: now, LastHitAt: now, ExpiresAt: c.expiry(now, now),
	}
	if err := c.store.Put(ctx, key, entry); err != nil {
		logus.Warningf(ctx, "aicloud: decision cache write failed: %v", err)
	}
	return judged, true
}

// cacheable reports whether a judged decision may be shared across callers: a
// calibrated engine's selection (never a self-reported or deterministic
// answer, which are used once and not stored), and no text lifted from the
// question: slots and a reference expression are the visitor's own words.
func cacheable(d decision.Decision) bool {
	if !d.Calibrated || (d.Outcome != decision.OutcomeSelected && d.Outcome != decision.OutcomeSeveral) {
		return false
	}
	return len(d.Slots) == 0 && (d.Reference == nil || d.Reference.Expression == "")
}

// key derives the cache key and reports whether the request is cacheable at
// all. It is the SHA-256 of: product, a digest of the taxonomy, the engine and
// its model version, the normalised text, and digests of state, recent and
// context. Every input the engine reads is in the key, so a request that
// differs in any of them is a different question. Request time, time zone,
// interaction id and client context are not: they do not change the answer.
// Text is normalised exactly as the request-alias layer does (rules.Normalize).
func (c *CachingProvider) key(req decision.Request) (string, bool) {
	if !c.products[req.Product] {
		return "", false
	}
	text := rules.Normalize(req.Text)
	if text == "" {
		return "", false
	}
	taxonomy, ok := c.digest(req.Taxonomy, true)
	if !ok {
		return "", false
	}
	state, ok := c.digest(req.State, true)
	if !ok {
		return "", false
	}
	recent, ok := c.digest(req.Recent, len(req.Recent) > 0)
	if !ok {
		return "", false
	}
	extra, ok := c.digest(req.Context, len(req.Context) > 0)
	if !ok {
		return "", false
	}
	h := sha256.New()
	for _, part := range []string{req.Product, taxonomy, c.engine, c.model, text, state, recent, extra} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// digest is the hex SHA-256 of v's JSON, or "" when present is false (an
// absent value digests the same whether it is nil or empty). ok is false when v
// cannot be encoded.
func (c *CachingProvider) digest(v any, present bool) (string, bool) {
	if !present {
		return "", true
	}
	b, err := c.marshal(v)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), true
}
