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
document per product/user/day, `ext/aicloud/allowances` collection).

## Question meter (opt-in per product)

By default a product is held to the daily token allowance above. A product can instead
be counted in **questions**, against the account that pays, per calendar month (UTC).
That is `aicloud.Meter`, one per product in `api4aicloud.Config.Meters`. A product with
no meter, or whose meter is `off`, runs the existing code path untouched (a test pins
the answers and counter writes of such a product byte for byte).

**Modes** (`Meter.Mode`, `aicloud.ParseMeterMode`; unset or unknown is `off`):

| Mode      | Token allowance        | Questions                          | What the client sees                       |
|-----------|------------------------|------------------------------------|--------------------------------------------|
| `off`     | applied, as today      | not counted                        | exactly today's answers                    |
| `observe` | applied, as today      | counted and recorded, refusing nothing | exactly today's answers: nothing new is attached |
| `enforce` | **replaced** by the meter; the per-minute rate limiters stay | counted, limits refuse | the allowance in questions (`unit: "questions"`) on the last stream event and on `GET /v0/ai/usage`; the refusals below |

`Meter.EnforceFrom` makes the switch a date: from that instant a meter in `observe` runs
as `enforce`, with no deploy.

**What is a question.** One message a person sends, however many model calls serve it.
The *question key* is the client's interaction ID when it is a valid UUID, otherwise a
digest of the user, the product and the text of the last user message (the decision
endpoint's `Text` for a decision call); only the digest is kept, never the text. The
client chooses the key and can reuse it, so a key covers a bounded number of chat calls,
decision calls and time (`Meter.MaxChatCalls`, `MaxDecisionCalls`, `QuestionWindow`;
zero selects the `DefaultMax...` constants): the next call under the key starts, and
counts, a new question. A question counts once, when its first model call is admitted.
Within that lifetime its first resolved payer account and product remain bound. A
different payer or product gets `question_context_changed` (409) before a model call;
the client can start a new question with a fresh UUID or use its own key. A client
without UUIDs can send a genuinely new message or wait for the bounded generation
to end. The live binding is read before model and allowance refusals, then checked
again in the admission transaction. UUID keys
are shared across a user's products, while legacy digests remain product-specific.
Counted: a question the person abandons at any moment, and one that fails after output
began. Not counted: a request refused before any model call, and a question whose only
call fails before any output, which is **given back**. A give-back happens only if that
call is the question's only admitted call and it has not been given back before, so a
decision call that fails while the chat call of the same question was admitted leaves
the question at one, never zero. The person's day count keeps a given-back admission.

**Who pays.** The host supplies a `PayerResolver`: from who the caller is it returns the
`Payer` (account, kind, plan, monthly limit, the models and model classes the plan
includes, whether it is a free payer, whether the sign-in is trusted, and a money ceiling for
the money guard that is not part of this package). The meter reads two hints from the
request, `X-AI-Project` and `X-AI-Account`, and hands them to the resolver as *hints*: a
hint is an identifier (`[A-Za-z0-9_-]`, at most 128 characters; anything else is ignored),
and it only selects among accounts the resolver has proved the caller belongs to; a wrong
one must be ignored. A plan, a limit or a role is never read from the request. A caller
that is not an account (a `Principal` of the decision endpoint) is never metered.

**The weight of a model.** A question counts for the weight of the model it runs on, from
a table the host configures (`Meter.Models`: model, class, weight) with the product's
default model (`Meter.DefaultModel`, the value the router resolves for the product when
a request names none; it must be in the table). `used` is weighted; `questions` is not.
A request that names no model, or `auto`, runs on the default only when the payer
includes it. Every model must be in the table with a weight of at least 1 and in the payer's
plan, by its name (`Payer.Models`) or by its class (`Payer.ModelClasses`); any other is
refused with `model_class`, 403, and nothing is counted or sent to a model. There is never
a default weight for a model the table does not know, and while observing such a call is
served and left uncounted. A decision call names no model: it counts at the default
model's weight. A later heavier call adds only the difference, so a question keeps its
heaviest admitted weight; a give-back returns the counted weight.
The first weight belongs to the first admission UTC month; a later positive difference
belongs to the later call's admission UTC month. The unweighted question is counted
only once, in the first month.
`Meter.Validate` refuses a meter that is on with no table, a default missing from it, a
model with no name or a weight below 1.

**A free person's two allowances.** A free payer's limit is not in the plan: it comes from
a small port, `Meter.FreeAllowances` (`aicloud.FreeAllowanceSettings`), which says how
many questions a free person may ask in the calendar month (UTC) of their first admitted
question and in every later month. This package has no constant for either number: the
host reads them from wherever it keeps its run-time settings. Zero or a missing number
admits nothing, a port that cannot be read answers 503 with nothing counted, and a paying
account never reads the port. The month of a person's first admitted question is written
once, in the same transaction as that question, in a server-only record (below), and never
rewritten: a question that is given back leaves it (it was admitted), and a question that
is only observed does not start it. The limit on the last stream event, on
`GET /v0/ai/usage` and in a refusal is the number that applies to the month asked in.

**Zero admits nothing.** In a meter a limit of zero refuses (the monthly limit, a free
number, the day's questions, the input ceiling), and a missing output ceiling refuses every
call with 503: the existing token store's "0 means no ceiling" is deliberately not used. A
payer that cannot be established, free numbers or a count that cannot be read or written, or
a record that fails its own validation answers 503 and counts nothing, never an uncounted
answer. A transaction that lost its race and its retries answers 429 `rate_limited` with
`Retry-After`; the host passes the backend's lost-race recogniser to `NewQuestionStore` (for
Firestore, gRPC `Aborted`), and with none such an error is a 503.

**Checks, in order** (enforce only): rate limiter; payer; live question binding (409); a missing output ceiling (503); a
free payer whose sign-in is not trusted (403 `unverified`); a model the table does not know or
the plan does not include (403 `model_class`); input over the ceiling (413 `too_large`); the
free numbers, for a free payer; then the count: the account's month (429 `monthly`, also when
the account is `capped`), then the person's day (429 `daily`). The output ceiling caps
`ChatRequest.MaxTokens`.

**The input ceiling** is held to the meter's own figure, all the characters of the request as
it is forwarded over four (a decision call: its body), so a field the model is sent cannot be
left out of it: a response schema, the names and scopes of the context, the IDs of tool calls
and any field the request type gains. It is deliberately not the estimate the token allowance
uses, which stays as it is.

**Observing is bounded in time.** While a meter only observes, saying who pays and counting a
call may take at most `Meter.ObserveTimeout` (a short default) in all; past it the call is
served uncounted and one line is logged, so a slow resolver or data store cannot slow a call
that is not refused anyway. Enforcing has no such bound. Observed questions are counted at
`Meter.CountKey` like any other, so they count against the month in which enforcing starts; a
host that does not want that gives `Meter.ObserveCountKey` a key of its own, and enforcing then
starts from nothing.

**A decision that ran no engine still counts.** A decision request is admitted, and counts the
question, before its chain runs; it is given back only when the chain fails, times out or is
refused for spend. So a decision answered with no engine call (a deterministic provider, a
cache hit) and followed by no chat call leaves one question counted.

**The refusal body.** `error.code` is `quota` (monthly, daily) or `invalid` (the rest), as
released clients already understand; `error.message` is a full sentence (`Meter.
RefusalMessage` replaces the default); a sibling `limit` object carries `v`, `reason`,
`capped`, `unit`, `payer`, `accountId`, `accountTitle`, `plan` (always present, empty if the
resolver left them empty), `used`/`limit`/`left` (the account's month) and `resetsAt` (when the
refused limit lifts: the month's end, or the day's), both for a refusal about a count only,
`ownKeyWorks`, `canUpgrade` and `upgradeUrl` (only when the caller can upgrade). Clients ignore
fields they do not know.

**Storage** (`aicloud.QuestionStore`, implemented by `facade4aicloud.QuestionStore`). Five
records, all written by the server only:

| Record | Where | Holds |
|--------|-------|-------|
| the account's count for a month | at the key `Meter.CountKey` returns (the host decides where an account's records live) | `v`, `periodId`, `used`, `questions`, `byMember`, `capped`, `resetsAt`, `updatedAt` (field names are a contract) |
| the question | top-level `aiCloudQuestions`, one per user and UUID key or product, user and legacy digest | the account and product bound to the current generation, calls admitted, whether it was given back, times; never a text |
| the admitted call | top-level `aiCloudQuestionCalls`, one per stable call ID | immutable generation, UTC admission period, exact count/day and reserved money counter paths, admission intent (call kind, weight and applicable bounds), and release state; an altered replay of a call ID is refused |
| the person's day | top-level `aiCloudQuestionDays`, one per product, user and day | questions started that day |
| the person's first month | top-level `aiCloudQuestionPeople`, one per product and user | the month of the first question admitted under enforcing or a required money guard, written once with that question |

The first call of a question runs one transaction that reads the question, the count, the day
and the person's first month, then writes the first three and the fourth when it is not there
yet. Every admitted call writes its own admission record. A heavier call
raises its admission month's weighted count in the same transaction as the question,
without adding to `questions` or the person's day. A question in progress when a month
ends keeps its base question and first weight in the month it began; a heavier later
call charges only its positive difference to the later month. Settlement and proven
give-back use the call's saved admission reference, even after a new question generation.
A damaged record
(unknown version, negative number) fails the call instead of being counted from. A product whose name contains `_` cannot have a meter that is on
(`Config.Validate`): the records are named `<product>_<user>_...`, and one product's name could
run into another's.

The Free money store can reserve a proven maximum against both a person's
configured monthly budget and a global monthly budget in the admission
transaction. Settlement uses the admitted call's immutable counter references;
an unknown final cost retains liability, and a proven cost above the maximum
books the full cost and freezes both counters. The host still must supply
authoritative pricing, private keys, and production configuration before this
path can be armed. The cost of a question is not calculated here.

The client contract fixtures in `testdata/contract/` are copied from
`datatug/backend` main at `18e4c0351316976c2ac57445db2a684105df9648`.
`CHECKSUMS` pins the copied bytes; the contract tests check them. The contract's
model rule counts the heaviest weight among a question's admitted calls: a
later heavier call adds only the difference to `used`, while `questions` stays
at one. If the difference does not fit, that call is refused and the question
keeps its prior count; a lighter model can still be used.

## Model routing

`aicloud.Router` implements `ai.LLMProvider`. It has two forms, the same type to
the handler and the host.

**One upstream (`NewRouter`, today's form).** It resolves
`ai.ModelAuto`/`""` to a configured default model and rejects any model
outside an explicit allowlist. When no upstream is configured (e.g. no API
key at the host), the route still registers and answers a `502` with code
`"upstream"` per request (`503` is only for a handler with no LLM at all). It has no fallback to another model: a failing
upstream's error is what the caller gets. A host that sets nothing below keeps
this form and nothing changes.

**A table of models, one provider each (`NewTableRouter`).** It reaches several
upstreams at the same time (DeepSeek, OpenAI and Anthropic at launch), each model
served by its own provider:

- The table is a list of `ModelSpec{ID, Provider, Class}`; `Class` is `fast` or
  `standard` (the meter weighs by class; the router only carries it). Providers
  are the host's adapters, keyed by name (lower case), built from the keys it has: the
  map has an entry for **every provider the host knows**, and a nil entry means "known,
  no key". A model that names a provider with no entry is an error at start that names
  the model, the provider and the known providers (a typo is not "no key").
- A request that names a model goes to that model's provider. A request that
  names none (`""` or `auto`) gets the product's default.
- A provider with no key configured makes its models **unavailable**: they are not
  listed and a request for one is refused with the code the handler uses for a model
  it does not serve (`invalid`, HTTP 400), never sent to another provider. A request
  that names no model whose default's provider has no key gets the `upstream` error
  (HTTP 502), as a router with no upstream does. The host should call
  `Resolve(product, "")` for every product at start and refuse to start (or say so
  loudly) on an error, since `Models` then has no entry flagged as the default.
- **No fallback across providers or models.** When the provider of the chosen
  model fails, the caller gets that error; nothing is retried elsewhere. (The router
  has never had a fallback; none was added.)
- Per product (`ProductPolicy`, all optional): a default model, a list of allowed
  models (the product's default must be in it; a model outside it is refused and
  nothing is sent upstream), and per-call ceilings: `MaxInputTokens` refuses a request
  whose estimated input (the handler's own characters / 4 estimate, exported as
  `EstimatedInputTokens`) is larger, and `MaxOutputTokens` lowers the output ceiling of
  a request (and sets it when the request left it unset). **Deny by default:** a product
  with no list, or with no entry at all, may name its default model only, and
  `Models(product)` lists only that; it is never given the rest of the table.
- A request over the input ceiling is answered by the handler as it answers a model it
  does not serve: HTTP 400, code `invalid`, the text "the requested model is not
  available" (not a 413 "too large"). Leave `MaxInputTokens` unset until the handler can
  tell the two refusals apart.
- The table is validated at construction and immutable afterwards: a model without an
  ID, provider or known class, a model of an unknown provider, a duplicate (IDs that
  differ only by case are the same model), the ID `auto` (it means "no model named"),
  a default or listed model that is not in the table, or a negative ceiling is an
  error. Model IDs are matched exactly: nothing is trimmed, folded or prefix-matched.
  Requests share no state.
- `Router.Models(product)` lists the models a caller of that product may request
  (`ModelInfo{ID, Class, Default}`: the `ai.models[]` entries of the plan endpoint,
  without the weight; `Provider` names the supplier for the host's own labels and is
  never serialised) and `Router.Resolve(product, model)` says what a request would
  run on, or the `*ai.Error` it would get (as an `error`, use `errors.As`), without
  sending anything and without the input ceiling, which needs the request. A router
  with no upstream lists no models. Both are on the
  `aicloud.ModelCatalog` interface, so a handler or meter can ask for them with a type
  assertion on `Config.LLM`.

Configuration is read by `TableConfigFromEnv(getenv, providers, products)`; the names
follow the existing `AI_CLOUD_*` ones:

| Variable | Meaning |
|---|---|
| `AI_CLOUD_MODELS` | The table: `<model id>:<provider>:<class>` entries separated by `;` (a comma or white space also works; use `;` where a deploy step joins variables with commas). The provider and class are the last two fields, so an ID may contain `:`. Unset: the one-upstream router is kept. |
| `AI_CLOUD_CHAT_MODEL` | The default model of every product that names none (existing variable; **required** when `AI_CLOUD_MODELS` is set, and a model of it). |
| `AI_CLOUD_<PRODUCT>_CHAT_MODEL` | The product's default model. |
| `AI_CLOUD_<PRODUCT>_MODELS` | The product's allowed models, IDs separated by `;` (a comma or white space also works). Unset: the product's default only. |
| `AI_CLOUD_<PRODUCT>_MAX_INPUT_TOKENS` | The product's per-call input ceiling. Unset: none. An explicit `0` is an error (leave it unset for none). |
| `AI_CLOUD_<PRODUCT>_MAX_OUTPUT_TOKENS` | The product's per-call output ceiling. Unset: none. An explicit `0` is an error. |

`<PRODUCT>` is the product upper-cased with every character that is not a letter or
digit replaced by `_` (`datatug` is `DATATUG`). A value that cannot be read is an
error, never ignored: these settings decide which provider is paid. The host's own
wiring and its variables (the provider keys, and which providers to build) are the
host's, not this package's.

**A person's own key or endpoint never passes through this server.** No route of this
package takes an upstream address or a provider key from a request: the request types
have no such field, an unknown field of that kind is ignored like any unknown field,
the only header read is `X-AI-Product`, and a `model` that is an address is a model it
does not serve (`invalid`). `ai.ChatRequest.Metadata` is forwarded for diagnostics but
no adapter reads it. A client with its own key or endpoint calls it from its own
machine or browser. This is pinned by tests in `api4aicloud/multi_provider_test.go`.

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
  - **Reserved before the call, settled after.** The handler reserves an estimate
    against the global document atomically (`aicloud.ReservingUsageStore.Reserve`,
    one backend transaction in `facade4aicloud.Store`: add only if
    `used + estimate <= cap`), runs the engine, then settles to the real usage
    (`Settle`: refund or top-up). The estimate is
    `Limits.DecisionCallEstimateForRequest`: the larger of the configured
    per-call estimate (default 1000 tokens, per product overridable) and what the request
    itself would cost, `ceil(request bytes / 4) + 500`, so a large request cannot reserve
    a flat 1000. A non-account principal's request body is also bounded
    (`Limits.NonAccountRequestBytesFor`, default 16 KB, per product overridable): larger
    is a 413 before anything is spent. The global counter never exceeds the cap while
    calls cost no more than their estimate, and exceeds it by at most the top-ups of calls
    in flight otherwise. Measured (`TestDecision_globalCapUnderConcurrentLargeRequests`:
    500 concurrent ~15 KB requests, cap 100,000, reservation about 4,230 tokens): overshoot
    0 when calls cost 3,830; 86,120 (bound: 23 in flight x 4,230 top-up = 97,313) when
    calls cost twice their estimate. A store that cannot reserve falls back to
    check-then-meter, whose overshoot is not bounded.
  - **Write rate and what is unproven.** An engine call writes the `_all` document once
    to reserve and once to settle (only when the real usage differs from the reservation,
    which is the normal case: two writes per engine-served miss), plus one per-caller
    write; cache hits write nothing there. Firestore sustains roughly one write per second
    to a single document, so expect the `_all` document to be the contention point above
    about one engine-served miss per second; if that bites, shard the counter. Not proven
    without Firestore: that it serialises two transactions on one document, and its abort
    and retry rate under that contention; the check-and-add logic is tested against a
    transactional seam and the in-memory database, which is not concurrency-faithful.
  - **A silent engine cannot bypass a cap, whatever it is called.** Usage reported on a
    trace attempt is metered (the real Jev reports it on every attempt since aichat
    v0.8.0), added to an LLM inference observed through the metering provider so a hedged
    call that used both meters both. Any attempt that was made and reports no usage (a
    cancelled hedge or race loser, a call that timed out, an engine that reports nothing) is
    charged the estimate, against the caller's allowance and the global ceiling; the
    exceptions are the cache's own attempt and a deterministic provider of the chain
    (`decision.DeterministicProvider`), which cost nothing, and each observed LLM
    inference, which accounts for one unreported attempt (it is that call). A provider that
    reserved spend and left no trace is charged one estimate.
  - **Fail closed for non-account callers.** With no `Config.Usage` a principal is
    refused (503). After `Config.MeterFailureThreshold` (default 3) consecutive requests
    whose usage-store writes failed, each within `MeterFailureWindow` (1 minute) of the
    last, decisions from principals that would spend are refused (503) for
    `MeterFailureCooldown` (30s, injected clock, in-process like the rate limiter); one
    transient failure does not lock anyone out, cache hits (which cost nothing) are still
    served while it is open, the first call after the cool-down is a probe that re-opens
    it if it fails, and a request whose writes all land closes it. Accounts keep today's
    behaviour: a failed meter write is logged and the answer served. An unreadable
    counter is a 503. A chain for non-account callers (`Config.NonAccountDecisions`) must
    be a single provider that stops at an exhausted allowance or budget
    (`Config.Validate`, enforced by `NewHandler`), because a second provider beside the
    cache would run unreserved.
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
- **`Principal.Admit(ctx, interactionID, question)`** (optional) is called once per
  request, after validation and after the ceiling admitted it (so at the ceiling no
  session is charged for a call that cannot run; a reservation is released if Admit
  refuses), and before the engine runs (not for a cache hit or a request served from an
  identical one already in flight). A host that charges per interaction (a demo session's
  question budget) does it here. The interaction ID is supplied by the client, so it can
  be reused for any number of different questions: an authoriser must not let one ID stand
  for unlimited distinct questions. `question` is a hex SHA-256 of the product, the
  normalised question text and the taxonomy, the same for every caller asking the same
  question, so the authoriser can charge per distinct question. An error wrapping
  `ErrPrincipalLimit` is a 429 quota, any other error a 503. Unset is a no-op. The origin
  and content-length checks run before the resolver.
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
- **Single-flight**: concurrent identical requests in one process ask the engine once;
  those already waiting are served its answer (a hit report, no reservation, no `Admit`),
  including an uncertain answer or an abstention, which is shared for that flight only and
  never stored. An error is not shared: each waiter asks again. A background hit write is
  de-duplicated per key (one in flight).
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
