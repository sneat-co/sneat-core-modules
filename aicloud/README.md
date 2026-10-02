# aicloud

Server side of the `cloudproto` wire protocol (`github.com/strongo/aichat/ai/cloudproto`)
behind `api.sneat.cloud`, shared by Sneat, DataTug and future products.

## Endpoints (`api4aicloud`)

| Method | Path              | Body                    | Response                          |
|--------|-------------------|-------------------------|------------------------------------|
| POST   | `/v0/ai/chat`     | `ai.ChatRequest`        | `text/event-stream` of `ai.Event`  |
| POST   | `/v0/ai/decision` | `decision.Request`      | `cloudproto.DecisionResponse`      |
| GET    | `/v0/ai/usage`    | —                       | `cloudproto.UsageResponse`         |

All three require the caller's normal bearer auth (Firebase, via
`apicore.VerifyRequestAndCreateUserContext`) and a product identity: the
`X-AI-Product` header, falling back to the request body's `Product` field,
checked against an allowlist (`api4aicloud.Config.Products`, default
`["sneat", "datatug"]`).

## Allowance and metering

Every chat/decision call checks the caller's daily token allowance
(`aicloud.UsageStore`, `aicloud.Limits`) **before** calling the upstream
model; an exhausted allowance is HTTP 429 with
`cloudproto.ErrorResponse{Error.Code: "quota"}`. Chat usage is metered on
`response.completed`, and the resulting `ai.Allowance` is attached to that
event's `Usage.Allowance` so a client sees its remaining quota in-band. See
`facade4aicloud.Store` for the Firestore-backed implementation (one
document per product/user/day, `aiCloudAllowance` collection).

## Model routing

`aicloud.Router` implements `ai.LLMProvider`: it resolves
`ai.ModelAuto`/`""` to a configured default model and rejects any model
outside an explicit allowlist. When no upstream is configured (e.g. no API
key at the host), the route still registers and answers a `503` with code
`"upstream"` per request.

## Decisions ("Jev")

`api4aicloud.Config.Decisions` is a `decision.Chain` — an ordered list of
`decision.Provider`; the first that decides wins. A model failure or a
chain-wide abstention is `DecisionResponse{Decided: false}` with the error
logged, **never** an HTTP 500 — decisions are optional, and callers fall
back to their own main-LLM path.

### Non-account callers, per-product chains, global cap and trace

All of this is **dark until configured**: with `Config.DecisionPrincipal`,
`ProductDecisions`, `NonAccountDecisions` and `Limits.PerProductGlobalDailyTokens`
unset, `POST /v0/ai/decision` behaves exactly as before (Firebase only, one chain).

- **`Config.DecisionPrincipal`** (`api4aicloud.PrincipalResolver`) lets the host serve
  a caller that is not an account (an anonymous demo visitor) from its own
  credentials, before the Firebase path. It returns a `Principal{ID, Product}`; the
  handler builds the user context with `facade.NewContextWithUserID`, so the
  allowance, rate limiter and telemetry work on the principal ID as on a user ID. A
  request without the resolver's credentials falls through to Firebase; a resolver
  error is a 401 and Firebase is not tried. A principal is **pinned to its product**
  (any other, or none, is a 403) and reaches **only** `/v0/ai/decision`: `/v0/ai/chat`,
  `/usage` and `/interactions` stay Firebase-only and answer it 401.
- **Which engines serve whom.** `Config.Decisions` serves accounts; `ProductDecisions`
  overrides it per product for accounts; `NonAccountDecisions` maps a product to the
  chain for a principal pinned to it. A principal whose product has no entry is
  refused and never falls back to the account chain, so the founder's rule (anonymous
  visitors get Jev only, no paid LLM backup; signed-in users keep the backup under
  their own allowance) is a configuration, not a convention:
  `Decisions` = `cache(hedged(jev, llm-decider))`, `NonAccountDecisions["datatug-demo"]`
  = `cache(single(jev))`.
- **`Limits.PerProductGlobalDailyTokens`** caps what all callers of a product consume
  together per UTC day, in addition to the per-caller allowance. It is counted in a
  reserved allowance document (`aicloud.GlobalAllowanceUserID`, `_all`); a caller whose
  ID is `_all` is refused.
  - **Reserved before the call, settled after.** The handler reserves
    `Limits.DecisionCallEstimateFor(product)` (default 1000 tokens, per product
    overridable) against the global document atomically
    (`aicloud.ReservingUsageStore.Reserve`, one backend transaction in
    `facade4aicloud.Store`: add only if `used + estimate <= cap`), runs the engine, then
    settles to the real usage (`Settle`: refund or top-up). The global counter therefore
    never exceeds the cap while calls cost no more than the estimate, and exceeds it by
    at most the top-ups of calls in flight otherwise (measured in
    `TestDecision_globalCapUnderConcurrency`: 400 concurrent calls, overshoot 0 when
    calls cost 420 against an estimate of 1000; 1000 = 2 reservations x 500 when calls
    cost 1500). A store that cannot reserve falls back to check-then-meter, whose
    overshoot is not bounded. What stays unproven without Firestore: that Firestore
    serialises two transactions on one document; the check-and-add logic is tested
    against a transactional seam and on the in-memory database, which is not
    concurrency-faithful.
  - **A silent engine cannot bypass a cap.** An engine that ran (a `jev` attempt that
    was made, or a provider that reserved spend before running one) and reported no
    usage is charged the estimate, against the caller's allowance and the global
    ceiling. (aichat v0.7.0's typesafe client reports usage only on an abstained
    attempt; a decided call is charged the estimate until the pin carries the aichat
    release that reports usage on every attempt.) Usage reported on trace attempts is
    added to an LLM inference observed through the metering provider, so a hedged call
    that used both engines meters both.
  - **Fail closed for non-account callers.** With no `Config.Usage` a principal is
    refused (503); after any meter write fails (per-caller or global) decisions from
    principals are refused for `Config.MeterFailureCooldown` (default 30s, injected
    clock, in-process like the rate limiter). Accounts keep today's behaviour: a failed
    meter write is logged and the answer served. An unreadable counter is a 503.
  - **Cache hits are free.** A chain with a `decision-cache` (it implements
    `aicloud.SpendReserving`) reserves at the engine, on a miss only, so a hit is served
    even when the ceiling is reached and a miss at the ceiling is a 429 that never reaches
    the engine. A chain without one is reserved before it runs.
  - **Principal IDs.** An ID is `[A-Za-z0-9_-]`, at most 128 characters, never `_all` in
    any case; a principal's product has no `_`. An allowance document is named
    `<product>_<user>_<day>`, so with no `_` in the product the first `_` splits product
    from user and a principal's document cannot be another product's (account document
    names are unchanged). A global ceiling on a product whose name has a `_` is refused
    (503): its `_all` document name could collide with an account of another product.
- **`Principal.Admit(ctx, interactionID)`** (optional) is called once per request, after
  validation and before the engine runs (not for a cache hit), so a host can charge a
  demo session once per new interaction ID. An error wrapping `ErrPrincipalLimit` is a
  429 quota, any other error a 503. Unset is a no-op. The origin and content-length
  checks run before the resolver.
- **`decided` follows the verdict**: `Decided` is the chain's `ok` **and**
  `Decision.Actionable()`, so a chain with `KeepNonSelected` that returns a decision the
  policy refused reports `decided: false` (the verdict still reaches the client in
  `trace.outcome`, and the decision itself is not returned).
- **Response `trace`** (additive): `decidedBy`, `engine`, `strategy`, `fallbackFired`,
  `hedgeFired`, `calibrated`, `provenance`, `outcome` (the selection policy's verdict:
  selected, uncertain, none, unscored...), `cacheHit`, `stoppedBy` and `attempts`
  (provider, outcome, latency, usage; an engine's error text is not included).
- **Telemetry** `detection` events (`telemetry.DetectionPayload`) gain
  `candidates_before`, `candidates_after` and `cache_hit`.

### Decision cache (`decision-cache`)

`aicloud.CachingProvider` (`NewCachingProvider`) is a decorator over the engine
strategy, not a chain provider: a chain provider never sees the next provider's
answer, so it could not fill itself. Wire it as
`decision.Chain{Providers: {cache(hedged(jev, llm-decider))}}`. It is **dark until
wired**: nothing in this module builds one.

- **Key**: SHA-256 of product, a digest of the taxonomy, the engine and its model
  version, the normalised text (`rules.Normalize`), and digests of `state`, `recent`
  and `context`. `context` is in the key because the engine reads it; request time,
  time zone, interaction id and client context are not. `DecisionCacheConfig.Model` is
  **required** (pin a version, `jev-1.13.0`, not an alias that moves). Normalisation
  lower-cases and collapses whitespace, as the request-alias layer does by design: two
  questions that differ only in case or spacing share an answer.
- **Opt-in per product**: `DecisionCacheConfig.Products` is **required**. A stored entry
  holds the taxonomy option ids the decision picked and scored (the `scores` keys,
  module and intent), and the taxonomy is supplied by the caller, so an id can be a
  caller's own name (a table or field of a private schema). Enable the cache only for
  products whose taxonomy is public or shared, such as the public demo project.
- **TTL**: 30 days since the last hit, capped at 90 days from when the entry was stored
  (`DefaultDecisionCacheMaxAge`; a sliding TTL alone would keep a popular answer, and
  the model that produced it, alive forever). A hit is recorded in the background, and
  only when it extends the expiry by at least `RefreshGain` (default TTL/2), so a hit
  does not wait for a write and a hot entry is not rewritten on every hit; the hit
  count therefore counts refreshes. Entries live in the top-level Firestore collection
  `aiCloudDecisionCache` (`facade4aicloud.DecisionCacheStore`); enable a Firestore TTL
  policy on its `expiresAt` field. The sweep is lazy, so the reader also checks
  `expiresAt` and the maximum age.
- **Single-flight**: concurrent identical misses in one process ask the engine once;
  the others wait and are served its answer (a hit report, no reservation).
- **A stored answer is validated on read**: besides the re-judging, every `scores` key
  must name an option of the request's taxonomy (or the engine's `other`); a document
  with an unknown key is a miss.
- **Stores no question text.** Only a *calibrated* decision the selection policy
  *selected* is stored, after `decision.Validate`. A decision that carries slots or a
  reference expression (the visitor's own words) is not stored, nor is a self-reported
  (LLM-decider) or deterministic answer.
- **A hit is re-judged, never trusted.** aichat v0.7.0 makes a decoded or stored
  decision non-actionable; the cache runs `decision.Chain.Rejudge` on every hit under
  its own policy and the request's taxonomy. A stored decision the policy no longer
  accepts is a miss.
- A store error is logged and treated as a miss: the cache never fails a decision.
- It forwards the wrapped provider's `DecisionTimeout()` and, on a miss, its report
  (so the trace lists the engines that ran). On a hit the report names
  `decision-cache`, the response has `model: "decision-cache"` and no usage.

Telemetry names the detection method of each trace attempt explicitly: `jev`,
`llm-decider` and `decision-cache` map to themselves, anything else is `unknown`
(`api4aicloud.detectionMethod`); there is no substring matching.

## Tool calling, reasoning and provider state

`ai.ChatRequest.Tools`/`ToolChoice`/`Reasoning` and
`Message.ToolCalls`/`ToolResults`/`ProviderState` (strongo/aichat's
tool-calling contract) are validated in `validateChatFields`
(`api4aicloud/validate_chat.go`) before the request ever reaches upstream:
at most 32 tools, 8KB per tool schema, every tool name non-empty and unique,
`ToolChoice` must be a known constant or a declared tool name (`"required"`
or a name with no `Tools` declared is rejected), `Reasoning` must be a known
level and allowed for the caller's product (`aicloud.Limits.PerProductReasoning`
— unconfigured means every level is allowed), `ToolCalls` may only appear on
an assistant message and `ToolResults` only on a tool message, and
`ProviderState` may only appear on an assistant message with a 256KB total
cap across the request — checked AFTER the server strips stale
`ProviderState` (see below), so the cap is a real limit on what reaches
upstream, not on what a client happens to send on the wire. A violation is
`400` `"invalid"` with a fixed, content-free message — never the specific
rule that failed. `EventToolCall`/`EventToolResult`/`Event.StopReason`/
`Event.ProviderState` are already-known `cloudproto` event fields, so the
streaming handler forwards them unchanged with no special-casing.

Before validation, `Chat()` strips `Message.ProviderState` from every
assistant turn BEFORE the conversation's most recent user text message
(`stripStaleProviderState`) — aichat's replay-scope rule only requires a
client to keep echoing that state for the turn(s) leading into its current
continuation, and a client that keeps resending older thinking-block history
anyway should not pay to have it forwarded upstream or counted against the
256KB `ProviderState` cap. The request body cap itself
(`maxChatBodyBytes`, 1MB) is separate from and larger than that 256KB
`ProviderState` cap specifically so a conversation carrying that stale
history can arrive at all before it gets stripped.

`Config.MaxOutputTokens` (default 20480, host-configurable via
`AI_CLOUD_MAX_OUTPUT_TOKENS`) is the ceiling `cappedMaxTokens` applies to
every request's `MaxTokens` — and it is ALWAYS set explicitly, even when a
caller leaves it unset, so an upstream adapter's own "pick a generous
default for a thinking model" logic never runs; this service's ceiling is
authoritative. The default carries headroom above a `Reasoning="high"`
request's own thinking budget: aichat's `ai/anthropic` adapter shrinks (or,
if the ceiling is too thin, disables) thinking to fit under whatever
`MaxTokens` it is given rather than raise the ceiling itself, and
`cappedMaxTokens` can push the EFFECTIVE ceiling for one request well below
the configured default when the caller's remaining daily allowance is
small — so a too-tight default risks silently starving reasoning even when
the configured ceiling looks generous on paper.

Metering (both the real-usage path and the disconnect/failure estimate
fallback) accounts for tool schemas, tool calls/results, `ProviderState`
bytes, and — via aichat's `ai.Usage.BillableTokens(provider)`, keyed off the
`Event.Provider` the upstream reported on `EventStarted` — sums each
`ai.Usage` report the way that specific adapter actually bills, so
`ReasoningTokens` (already folded into `OutputTokens` by every adapter that
reports it) is never added a second time.

## Cloudflare AI Gateway

This package depends only on `ai.LLMProvider`. Whether that provider calls
Anthropic directly or through a Cloudflare AI Gateway URL is a host wiring
detail (see `sneat-go`'s `pkg/modules/aicloud`) and is invisible here and to
clients.

## Rate limiting

`aicloud.RateLimiter` is a simple per-instance, in-memory limiter (max
concurrent streams + max stream starts/minute per user). It is explicitly an
MVP: state is not shared across Cloud Run instances and does not survive a
restart.
