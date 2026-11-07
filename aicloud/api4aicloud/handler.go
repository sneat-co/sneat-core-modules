// Copyright 2026 Sneat.app

// Package api4aicloud is the HTTP surface of package aicloud: the cloudproto
// endpoints (POST /v0/ai/chat, POST /v0/ai/decision, GET /v0/ai/usage) wired
// to injected providers. See aicloud's package doc for the full behaviour
// contract; this package is the thin net/http adapter over it.
package api4aicloud

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/telemetry"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/logus"
)

// maxChatBodyBytes bounds a chat request body: conversation history and
// context blocks can be large, so this is well above apicore's 7KB JSON
// default. m1: raised from 256KB to 1MB — a long conversation can legitimately
// carry a lot of stale ProviderState (e.g. Anthropic thinking blocks) that a
// client is still echoing back from earlier turns; the server strips that
// (see stripStaleProviderState) before forwarding upstream, so the WIRE cap
// needs enough headroom for that stale content to arrive at all, separate
// from maxProviderStateBytesTotal (see validate_chat.go), which bounds what
// is left AFTER stripping and is what actually reaches the model.
const maxChatBodyBytes = 1024 * verify.KB

// maxDecisionBodyBytes bounds a decision request body (taxonomy + a short
// transcript tail).
const maxDecisionBodyBytes = 64 * verify.KB

var chatVerify = verify.Request(
	verify.AuthenticationRequired(true),
	verify.MinimumContentLength(verify.MinJSONRequestSize),
	verify.MaximumContentLength(maxChatBodyBytes),
)

var decisionVerify = verify.Request(
	verify.AuthenticationRequired(true),
	verify.MinimumContentLength(verify.MinJSONRequestSize),
	verify.MaximumContentLength(maxDecisionBodyBytes),
)

// Config wires a Handler's dependencies. All fields except Products are
// required; Products defaults to {"sneat", "datatug"} when empty.
type Config struct {
	Telemetry telemetry.Sink
	// ProviderName is the configured supplier (e.g. deepseek), distinct from
	// the protocol adapter exposed in ai.Event.Provider.
	ProviderName string
	// LLM streams chat completions (typically an *aicloud.Router).
	LLM ai.LLMProvider
	// Decisions is the ordered chain of decision providers; the first that
	// decides wins (see decision.Chain). It serves account callers.
	Decisions decision.Chain
	// ProductDecisions overrides Decisions for account callers of the named
	// products (for example a product whose chain wraps a paid backup engine).
	// Optional.
	ProductDecisions map[string]decision.Chain
	// DecisionPrincipal, when set, lets POST /v0/ai/decision serve a caller that
	// is not an account (an anonymous demo visitor) from its own credentials,
	// before the Firebase path is tried. Unset, nothing changes: the endpoint is
	// Firebase-only. A principal reaches only the decision endpoint, only for its
	// own product, and only through NonAccountDecisions.
	DecisionPrincipal PrincipalResolver
	// NonAccountDecisions maps a product to the chain that serves a non-account
	// principal pinned to it. A principal whose product has no entry here is
	// refused: it never falls back to Decisions or ProductDecisions. This is the
	// one place that says what an anonymous caller may be served by, so a chain
	// that includes a paid backup engine (the LLM decider) cannot reach anonymous
	// traffic by omission: give the product an entry with Jev alone.
	NonAccountDecisions map[string]decision.Chain
	// Usage reads and records the caller's daily token allowance.
	Usage aicloud.UsageStore
	// Limits is the free daily token allowance policy.
	Limits aicloud.Limits
	// Meters is the question meter of each product that has one, by product. A product
	// with none, or whose meter is off, keeps the daily token allowance and runs the
	// existing code path untouched. See aicloud.Meter and the README.
	Meters map[string]*aicloud.Meter
	// Products is the allowlist of X-AI-Product / body.Product values this
	// deployment serves.
	Products []string
	// RateLimiter caps concurrent chat streams and stream starts/minute per
	// user. Nil means unlimited.
	RateLimiter *aicloud.RateLimiter
	// DecisionRateLimiter is /v0/ai/decision's own rate limiter, separate
	// from RateLimiter (m2): a chat stream can hold its concurrency slot for
	// minutes, so sharing one limiter would let a long chat stream starve
	// that same user's quick decision calls, and vice versa. Nil means
	// unlimited.
	DecisionRateLimiter *aicloud.RateLimiter
	// Now returns the current time; defaults to time.Now. Overridable for
	// tests.
	Now func() time.Time
	// PingInterval is how often an idle chat stream gets an SSE ": ping"
	// comment. Defaults to 15s.
	PingInterval time.Duration
	// MeterFailureThreshold is how many consecutive requests whose usage-store
	// writes failed (each no further apart than MeterFailureWindow) open the meter
	// breaker, which then refuses (503) the decisions of non-account principals that
	// would spend, for MeterFailureCooldown, so an outage of the store cannot turn
	// into unmetered spending while one contended write does not lock anonymous
	// callers out. Cache hits cost nothing and are still served. A request whose
	// writes all land closes the breaker. Defaults: 3, 1 minute, 30 seconds.
	// Accounts keep serving when a meter write fails, as before.
	MeterFailureThreshold int
	MeterFailureWindow    time.Duration
	MeterFailureCooldown  time.Duration
	// MaxOutputTokens is the hard ceiling on ChatRequest.MaxTokens this
	// service ever forwards upstream (still further capped by the caller's
	// remaining allowance — see cappedMaxTokens). Defaults to
	// defaultMaxOutputTokens (16000) when <= 0, high enough that a
	// default-thinking model (see aichat's ai/anthropic adapter) isn't
	// starved by a low ceiling the way the previous fixed 4096 did.
	MaxOutputTokens int
}

// Handler serves the cloudproto endpoints.
type Handler struct {
	cfg      Config
	products map[string]bool
	breaker  meterBreaker
}

// NewHandler builds a Handler from cfg, applying defaults.
//
// It panics on a configuration Validate rejects: a wiring mistake that would leave
// anonymous traffic unmetered must stop the host at startup, not serve.
func NewHandler(cfg Config) *Handler {
	if err := cfg.Validate(); err != nil {
		panic(err)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = 15 * time.Second
	}
	if len(cfg.Products) == 0 {
		cfg.Products = []string{"sneat", "datatug"}
	}
	if cfg.MeterFailureThreshold <= 0 {
		cfg.MeterFailureThreshold = defaultMeterFailureThreshold
	}
	if cfg.MeterFailureWindow <= 0 {
		cfg.MeterFailureWindow = defaultMeterFailureWindow
	}
	if cfg.MeterFailureCooldown <= 0 {
		cfg.MeterFailureCooldown = defaultMeterFailureCooldown
	}
	if cfg.MaxOutputTokens <= 0 {
		cfg.MaxOutputTokens = defaultMaxOutputTokens
	}
	products := make(map[string]bool, len(cfg.Products))
	for _, p := range cfg.Products {
		products[p] = true
	}
	return &Handler{cfg: cfg, products: products}
}

// Validate reports a configuration that cannot be served safely. A meter that is on
// must be able to run, or a product meant to be metered would be served without it. A
// chain for non-account callers must be a single provider (the decision cache around the
// engine strategy, or the engine alone) and must stop at an exhausted allowance or
// budget (the zero decision.StopPolicy): a second provider beside the cache would
// run unreserved, and a chain that falls through a refusal would hand an anonymous
// call to it.
func (c Config) Validate() error {
	for product, m := range c.Meters {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("api4aicloud: the question meter of product %q: %w", product, err)
		}
		// The question and person records are named "<product>_<user>_...": a product with a
		// '_' in it could name the record of another product's user.
		if m.On() && strings.Contains(product, "_") {
			return fmt.Errorf("api4aicloud: the question meter of product %q cannot run: its name contains '_'", product)
		}
	}
	for product, chain := range c.NonAccountDecisions {
		switch {
		case len(chain.Providers) != 1:
			return fmt.Errorf("api4aicloud: the non-account decision chain for product %q must have exactly one provider, has %d", product, len(chain.Providers))
		case chain.StopOnQuota == decision.FallThrough:
			return fmt.Errorf("api4aicloud: the non-account decision chain for product %q must stop at an exhausted allowance or budget (StopOnQuota)", product)
		}
	}
	return nil
}

// RegisterHttpRoutes registers the three cloudproto endpoints under /v0/ai/.
func RegisterHttpRoutes(h *Handler, handle func(method, path string, handler http.HandlerFunc)) {
	handle(http.MethodPost, "/v0/"+cloudproto.PathChat, h.Chat)
	handle(http.MethodPost, "/v0/"+cloudproto.PathDecision, h.Decision)
	handle(http.MethodGet, "/v0/"+cloudproto.PathUsage, h.Usage)
	handle(http.MethodPost, "/v0/"+cloudproto.PathInteraction, h.Interaction)
}

// productOf resolves the caller's product identity: the X-AI-Product header
// wins over the request body's Product field, matching cloudproto's doc that
// requests carry the header (a client sending both is expected to agree).
//
// This package has no concept of "OAuth session" — that is sneat-go's own
// authentication layering, not part of the product-neutral cloudproto
// protocol. The body fallback below is safe for an OAuth-derived caller only
// because the host is required to close that gap upstream: sneat-go's
// pkg/modules/oauth/access_policy.go makes X-AI-Product mandatory for any
// OAuth session on /v0/ai/ (an OAuth request with no header is rejected
// before it ever reaches this handler), so an OAuth caller can never reach
// here without the header already pinning its product. A plain Firebase
// session (no OAuth token) is unaffected by that policy and may rely on the
// body fallback.
func productOf(r *http.Request, bodyProduct string) string {
	if p := r.Header.Get(cloudproto.HeaderProduct); p != "" {
		return p
	}
	return bodyProduct
}

func (h *Handler) allowedProduct(product string) bool {
	return product != "" && h.products[product]
}

var aiErrorMarshaler = json.MarshalFunc(func(e ai.Error) ([]byte, error) {
	type aiErrorWire struct {
		Code         string `json:"code"`
		Message      string `json:"message"`
		Retryable    bool   `json:"retryable,omitzero"`
		RetryAfterMs int64  `json:"retryAfterMs,omitzero"`
	}
	return json.Marshal(aiErrorWire{
		Code:         e.Code,
		Message:      e.Message,
		Retryable:    e.Retryable,
		RetryAfterMs: e.RetryAfterMs,
	})
})

func writeErrorResponse(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, cloudproto.ErrorResponse{Error: ai.Error{Code: code, Message: message}}, json.WithMarshalers(aiErrorMarshaler))
}

func readLimitedBody(r *http.Request, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, limit+1))
}

func logf(r *http.Request, format string, args ...any) {
	logus.Errorf(r.Context(), format, args...)
}

// billableTokens sums the token categories this service bills against the
// caller's allowance for one Usage report, from the given upstream provider
// name (e.g. "anthropic" — see ai.Event.Provider on EventStarted). It is a
// thin nil-safe wrapper over ai.Usage.BillableTokens (aichat commit a7e518e,
// m2): that method already sums per-adapter correctly (openai-compatible:
// Input+Output only; anthropic/unknown: Input+Output+CacheRead+CacheWrite)
// and never adds ReasoningTokens — a provider that reports it always already
// includes it inside OutputTokens, so adding it again would double-count.
func billableTokens(u *ai.Usage, provider string) int64 {
	if u == nil {
		return 0
	}
	return u.BillableTokens(provider)
}
