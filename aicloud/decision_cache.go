// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// DecisionCacheEntry is the stored form of one cached decision. It holds no
// question text: the key is a hash, and a decision that carries text extracted
// from the question (slots, a reference expression) is never stored.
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
	// Touch records a hit: it increments the hit count, sets the last-hit time
	// to now and the expiry to expiresAt. Touching a missing entry is not an error.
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
	// of the key. Engine defaults to Inner.Name(). Pin Model to a version
	// ("jev-1.13.0"), not an alias that moves: a moved alias would keep serving
	// the old model's answers.
	Engine string
	Model  string
	// TTL is how long an entry lives after its last hit; zero means
	// DefaultDecisionCacheTTL.
	TTL time.Duration
	// Products limits caching to these products; empty means every product.
	// Other products pass straight through to Inner.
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
	products map[string]bool
	now      func() time.Time
	// marshal is the JSON encoder used to digest the request; a seam so the
	// error path is testable.
	marshal func(any) ([]byte, error)
}

var (
	_ decision.TracedProvider = (*CachingProvider)(nil)
	_ decision.Provider       = (*CachingProvider)(nil)
)

// NewCachingProvider builds a CachingProvider from cfg, applying defaults.
func NewCachingProvider(cfg DecisionCacheConfig) (*CachingProvider, error) {
	if cfg.Inner == nil {
		return nil, errors.New("aicloud: decision cache needs an inner provider")
	}
	if cfg.Store == nil {
		return nil, errors.New("aicloud: decision cache needs a store")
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
		ttl: cfg.TTL, now: cfg.Now, marshal: json.Marshal,
		judge: decision.Chain{Policy: &policy},
	}
	if c.engine == "" {
		c.engine = cfg.Inner.Name()
	}
	if c.ttl <= 0 {
		c.ttl = DefaultDecisionCacheTTL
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
	if len(cfg.Products) > 0 {
		c.products = make(map[string]bool, len(cfg.Products))
		for _, p := range cfg.Products {
			c.products[p] = true
		}
	}
	return c, nil
}

// Name implements decision.Provider.
func (c *CachingProvider) Name() string { return DecisionCacheName }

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
	if cacheable {
		start := c.now()
		if d, hit := c.lookup(ctx, key, req, start); hit {
			return d, true, decision.Report{
				Engine: DecisionCacheName,
				Attempts: []decision.Attempt{{
					Provider: DecisionCacheName, Outcome: decision.AttemptDecided, Latency: c.now().Sub(start),
				}},
			}, nil
		}
	}
	d, ok, rep, err := c.traced.DecideTraced(ctx, req)
	if cacheable && err == nil && ok {
		c.save(ctx, key, req, d, rep)
	}
	return d, ok, rep, err
}

// lookup returns the cached decision for key, re-judged. Anything short of a
// decision the policy still selects (no entry, an error, an expired or
// undecodable entry, a refusal) is a miss.
func (c *CachingProvider) lookup(ctx context.Context, key string, req decision.Request, now time.Time) (decision.Decision, bool) {
	entry, found, err := c.store.Get(ctx, key)
	if err != nil {
		logus.Warningf(ctx, "aicloud: decision cache read failed: %v", err)
		return decision.Decision{}, false
	}
	if !found || !now.Before(entry.ExpiresAt) {
		return decision.Decision{}, false
	}
	var stored decision.Decision
	if err := json.Unmarshal([]byte(entry.Decision), &stored); err != nil {
		logus.Warningf(ctx, "aicloud: decision cache entry is not a decision: %v", err)
		return decision.Decision{}, false
	}
	// A decoded decision is not actionable: judge it again, under the current
	// policy and the current request's taxonomy.
	d, ok := c.judge.Rejudge(stored, req.Taxonomy)
	if !ok || !cacheable(d) {
		return decision.Decision{}, false
	}
	if err := c.store.Touch(ctx, key, now, now.Add(c.ttl)); err != nil {
		logus.Warningf(ctx, "aicloud: decision cache hit not recorded: %v", err)
	}
	return d, true
}

// save stores d if it passes: valid for the request's taxonomy, selected by the
// policy, calibrated, and free of text taken from the question.
func (c *CachingProvider) save(ctx context.Context, key string, req decision.Request, d decision.Decision, rep decision.Report) {
	judged, ok := c.judge.Rejudge(d, req.Taxonomy)
	if !ok || !cacheable(judged) {
		return
	}
	data, err := c.marshal(judged)
	if err != nil {
		logus.Warningf(ctx, "aicloud: decision cache could not encode a decision: %v", err)
		return
	}
	now := c.now()
	engine := rep.Engine
	if engine == "" {
		engine = c.engine
	}
	entry := DecisionCacheEntry{
		Product: req.Product, Engine: engine, Model: judged.Model, Decision: string(data),
		CreatedAt: now, LastHitAt: now, ExpiresAt: now.Add(c.ttl),
	}
	if err := c.store.Put(ctx, key, entry); err != nil {
		logus.Warningf(ctx, "aicloud: decision cache write failed: %v", err)
	}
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
	if len(c.products) > 0 && !c.products[req.Product] {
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
