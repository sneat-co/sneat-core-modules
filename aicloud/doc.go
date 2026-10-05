// Copyright 2026 Sneat.app

// Package aicloud implements the server side of the cloudproto wire protocol
// (github.com/strongo/aichat/ai/cloudproto) behind api.sneat.cloud: POST
// /v0/ai/chat (SSE streaming), POST /v0/ai/decision (a deterministic-then-LLM
// decision chain, codenamed "Jev"), and GET /v0/ai/usage. It is shared by
// Sneat, DataTug and future products — each identifies itself as the
// "product" on every request (X-AI-Product header, falling back to the
// request body's Product field), which is how allowance, metering and model
// routing are scoped per product and per user.
//
// # Dependencies are injected
//
//   - LLM (ai.LLMProvider) — the upstream model router. See Router, which
//     resolves ai.ModelAuto/"" to a configured default model and rejects
//     models outside an explicit allowlist, or (NewTableRouter) reaches several
//     providers at once, one per model, with settings per product.
//   - Decisions (decision.Chain) — an ordered chain of decision.Provider;
//     the first provider that decides wins (see the founder's addendum: a
//     deterministic rules provider can run before an LLM-backed one).
//   - UsageStore — reads and records the caller's daily token allowance.
//     facade4aicloud implements it over Firestore via dalgo, following the
//     same pattern as aigateway/facade4aigateway.
//   - Limits — the free daily token allowance policy, per product, with a
//     default so paid/product-specific overrides can plug in later.
//   - RateLimiter — a simple in-memory per-user concurrent-stream and RPM
//     limiter. It is explicitly a per-instance MVP: state does not survive a
//     restart and is not shared across Cloud Run instances.
//
// # Handler behaviour
//
// POST /v0/ai/chat authenticates the caller (Firebase bearer, via
// apicore.VerifyRequestAndCreateUserContext), validates the product against
// an allowlist, checks the allowance BEFORE calling the upstream model
// (exhausted → HTTP 429 with cloudproto.ErrorResponse code "quota"), then
// streams: each ai.Event is written with cloudproto.WriteEvent and flushed
// immediately — nothing is buffered — with an SSE ": ping" comment every 15s
// while the upstream is idle. Usage is metered on completion and the
// resulting ai.Allowance is attached to the usage/completed event. A client
// disconnect cancels the upstream call via the request's context.
//
// POST /v0/ai/decision runs the same auth/allowlist/allowance checks, then
// the decision chain. A model failure or a chain-wide abstention is reported
// as DecisionResponse{Decided: false} with the error logged — never an HTTP
// 500 — because decisions are optional: callers fall back to their main-LLM
// path when nothing decided.
//
// GET /v0/ai/usage returns the caller's current allowance for a product,
// with no side effects.
//
// # Question meter
//
// A product can opt into a per-product question meter (Meter, Config.Meters of
// package api4aicloud) that counts questions against the account that pays, per UTC
// month, instead of tokens per user per day. A product with no meter keeps the token
// allowance exactly as it is. See the README for the modes, the question key, the
// refusals and the stored records.
//
// # Cloudflare AI Gateway
//
// This package never talks about Cloudflare AI Gateway: it depends only on
// ai.LLMProvider. Whether that provider calls Anthropic directly or through
// a CF AI Gateway URL is an upstream wiring detail decided by the host (see
// sneat-go's pkg/modules/aicloud) and is invisible to clients of this protocol.
package aicloud
