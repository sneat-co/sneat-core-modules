---
format: https://specscore.org/plan-specification
status: Executing
---

# Plan: Deliver interaction and AI telemetry

**Status:** Executing
**Source Feature:** interaction-ai-telemetry
**Date:** 2026-09-25
**Owner:** alex
**Supersedes:** —

## Summary

Deliver a reusable interaction envelope, authenticated telemetry ingestion and server-observed AI-call records, two CLI integrations, and a BigQuery dataset. The AI host only wires the publisher; the endpoint and event model remain in the owning modules.

## Approach

Journey: a user sends a turn from a CLI, possibly receives a deterministic answer without AI, or escalates through Jev and a general model, and sees the result without waiting for BigQuery. A successful stage leaves an authenticated, correlated event; model stages include server-observed usage; an action stage records whether execution actually succeeded. Queries then count the turn once, even after Pub/Sub redelivery. Implement the wire contract first, then the server publisher and explicit interaction endpoint, then each CLI, then test and land libraries before consumers. A dashboard and inferred satisfaction scoring are deferred.

## Tasks

### Task 1: Contract and analytics schema
**Status:** in_progress
**Verifies:** interaction-ai-telemetry#ac:old-client, interaction-ai-telemetry#ac:analytics

Specify client context, event identity and trust boundaries, BigQuery DDL, partitioning, retention, IAM and example analytical queries. Add reusable installation-ID support to the shared client library.

### Task 2: Authenticated event API and publisher
**Status:** queued
**Verifies:** interaction-ai-telemetry#ac:deterministic-turn, interaction-ai-telemetry#ac:multi-stage-turn, interaction-ai-telemetry#ac:safe-failure

Validate bounded client reports, derive user identity, observe chat and decision model events and outcomes, and publish to Pub/Sub with a no-op/injected local sink. Wire only publisher configuration in sneat-go.

### Task 3: Sneat CLI journey
**Status:** queued
**Verifies:** interaction-ai-telemetry#ac:cli-context, interaction-ai-telemetry#ac:deterministic-turn, interaction-ai-telemetry#ac:multi-stage-turn

Reuse its chat session, send client context with cloud requests, and report observed deterministic, detection, action and completion outcomes; verify via an authenticated in-process HTTP server.

### Task 4: DataTug CLI journey
**Status:** queued
**Verifies:** interaction-ai-telemetry#ac:cli-context, interaction-ai-telemetry#ac:old-client

Connect DataTug's AI API path through its existing audience-bound device-auth token source, add client context and session identity, and verify a CLI request reaches a fake API with the expected metadata.

### Task 5: Whole journey, review and delivery
**Status:** queued
**Verifies:** interaction-ai-telemetry#ac:deterministic-turn, interaction-ai-telemetry#ac:multi-stage-turn, interaction-ai-telemetry#ac:safe-failure, interaction-ai-telemetry#ac:analytics

Run a no-paid-AI full journey through each CLI, API and fake publisher, including no-AI and cancelled streams; review privacy and failure paths; land the shared libraries before consumer and host changes with exact remote and deployment receipts.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/plan-specification*
