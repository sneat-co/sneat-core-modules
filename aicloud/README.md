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
