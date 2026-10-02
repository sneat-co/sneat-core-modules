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

### Decision cache (`decision-cache`)

`aicloud.CachingProvider` (`NewCachingProvider`) is a decorator over the engine
strategy, not a chain provider: a chain provider never sees the next provider's
answer, so it could not fill itself. Wire it as
`decision.Chain{Providers: {cache(hedged(jev, llm-decider))}}`. It is **dark until
wired**: nothing in this module builds one.

- **Key**: SHA-256 of product, a digest of the taxonomy, the engine and its model
  version, the normalised text (`rules.Normalize`), and digests of `state`, `recent`
  and `context`. `context` is in the key because the engine reads it; request time,
  time zone, interaction id and client context are not. Pin the model version in
  `DecisionCacheConfig.Model` (`jev-1.13.0`, not an alias that moves).
- **TTL**: 30 days since the last hit (`DefaultDecisionCacheTTL`); each hit slides it.
  Entries live in the top-level Firestore collection `aiCloudDecisionCache`
  (`facade4aicloud.DecisionCacheStore`); enable a Firestore TTL policy on its
  `expiresAt` field. The sweep is lazy, so the reader also checks `expiresAt`.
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
