---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Interaction and AI usage telemetry

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/interaction-ai-telemetry?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/interaction-ai-telemetry?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/interaction-ai-telemetry?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/interaction-ai-telemetry?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

Record authenticated interactions, detection paths, actions, and AI calls from ecosystem clients in BigQuery.

## Problem

The AI boundary currently meters tokens for quota but cannot answer what users tried to do, which routing steps ran, whether an action succeeded, or which installation and client version produced a request. Requests handled without AI are invisible. Product teams need queryable, privacy-bounded evidence without making analytics availability part of the user request.

## Behavior

### Interaction identity and context

#### REQ: interaction-context
Clients MUST be able to attach a structured product, feature, session, conversation, installation, client name/type/version, platform, and locale context to chat and decision requests. A client turn ID is an untrusted correlation key; the server MUST derive user identity from authentication and generate its own event and AI-call IDs. Old requests MUST remain valid.

#### REQ: installation-id
CLI installations MUST use a locally generated random UUID persisted in the CLI configuration directory. Resetting that directory may regenerate it. The ID MUST NOT derive from hardware or an account.

### Interaction lifecycle

#### REQ: all-interactions
The API MUST accept authenticated, bounded client reports for interactions that use zero, one, or multiple AI calls. Reports MUST distinguish detected intent, ordered detection stages, attempted actions, successful actions, cancellation, retry/correction, and directly observed outcome. Client reports are claims, not authoritative execution facts.

#### REQ: server-ai-calls
The API MUST emit a server-observed AI call for each upstream decision or chat inference, including provider/model, route, available token categories, timing, status and structured error code. It MUST capture chat stream errors and cancellation, including requests from old clients without context.

#### REQ: message-context-measurements
Telemetry MUST measure the new user message separately from the full model context, including characters, words and any available token count. Unknown token counts MUST remain null. Raw message, prompt, provider payload and credential material MUST NOT enter analytics.

### Delivery and governance

#### REQ: asynchronous-delivery
The API MUST publish validated event envelopes to a Google Cloud transport feeding BigQuery. A publish failure MUST NOT change an otherwise successful AI or interaction response. Local and test mode MUST support a no-op or injected sink.

#### REQ: analytics-schema
BigQuery MUST support one interaction and zero-to-many detection, action, and AI-call records, deduplicated by event ID where at-least-once delivery is used. Schema, partitioning, clustering, retention, IAM, privacy and example queries MUST be documented before production rollout.

#### REQ: client-integration
DataTug CLI and Sneat CLI MUST send their actual build version, product/client identity, persistent installation ID and runtime OS/architecture when using the AI API. Existing session identifiers SHOULD be reused where they exist.

## Acceptance Criteria

### AC: old-client
**Requirements:** interaction-ai-telemetry#req:interaction-context, interaction-ai-telemetry#req:server-ai-calls

**Given** an authenticated old chat request without client context
**When** an upstream completion succeeds
**Then** the response remains valid and a server-observed AI-call event has a generated ID and authenticated user ID.

### AC: deterministic-turn
**Requirements:** interaction-ai-telemetry#req:all-interactions

**Given** an authenticated client reports a completed deterministic action with no AI calls
**When** the event is accepted
**Then** BigQuery can count the interaction with zero linked AI calls and one successful action.

### AC: multi-stage-turn
**Requirements:** interaction-ai-telemetry#req:all-interactions, interaction-ai-telemetry#req:server-ai-calls

**Given** deterministic detection abstains and Jev classifies before a general model answers
**When** the turn completes
**Then** ordered detection stages and both model calls link to one interaction without double counting tokens.

### AC: safe-failure
**Requirements:** interaction-ai-telemetry#req:asynchronous-delivery, interaction-ai-telemetry#req:message-context-measurements

**Given** telemetry delivery fails during a request or a stream is cancelled
**When** the handler exits
**Then** the user result is governed by AI/action behavior, while telemetry contains only bounded structured metadata and records cancellation when delivery is available.

### AC: cli-context
**Requirements:** interaction-ai-telemetry#req:installation-id, interaction-ai-telemetry#req:client-integration

**Given** either CLI runs twice with one configuration directory
**When** it sends AI API requests
**Then** both requests carry the same random installation UUID and the actual version, product and platform.

### AC: analytics
**Requirements:** interaction-ai-telemetry#req:analytics-schema

**Given** interactions and AI calls have reached BigQuery
**When** the documented queries run
**Then** they return cost, model, installation, detection path, outcome, retries, context amplification and AI avoidance without raw messages.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
