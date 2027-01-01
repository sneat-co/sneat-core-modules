---
format: https://specscore.org/feature-specification
status: Draft
---

# Feature: Replayable mass invites

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/replayable-mass-invites?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/replayable-mass-invites?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/replayable-mass-invites?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/replayable-mass-invites?op=request-change) |
**Status:** Draft
**Source Ideas:** —

## Summary

Guarded in-process invitation creation using a durably reserved opaque ID; one envelope per delivery identity without new storage.

## Problem

A provider can commit an invite and lose its reply. Repeating the existing fresh-ID mint then creates another bearer envelope. This is particularly visible when ibetican retries creating a commitment after a timeout. The original goal, referee assignment, purpose, reviewed terms version and financial policy must remain the same.

Reuse the existing invitation collection and guarded service. A product reserves a provider-generated opaque ID in its existing delivery record before minting; Invitus can then acknowledge the same immutable envelope. A new private lookup collection or a public-fields-derived bearer token is unnecessary.

## Behavior

### Journey

1. The person confirms a goal and referee. The product first saves the actual goal/assignment and reserves one opaque invitation ID with fixed expiry. Observable result: an uncertain retry can recover that reservation; a reserved-but-unminted ID is not presented as a working share link.
2. The host calls Invitus with that ID and the immutable envelope. Observable result: existing authenticated-user normalization, Space membership, role ceiling and product gate apply before a transaction reads/inserts the invitation.
3. The provider reply is received or lost. On a retry, no extra person action is required. Observable result: equal bindings return the original envelope; changed bindings fail without writing it. The product confirms delivery only after a successful provider acknowledgement and current domain rechecks.
4. The friend follows a confirmed link. Observable result: the consuming product validates the saved status, expiry, exact assignment, purpose and reviewed version before showing terms or accepting a decision. An old or terminal envelope is never revived by mint recovery.

### In-process contract

- `NewMassInviteID()` reads24cryptographically random bytes and emits `mi_` plus32unpadded base64url characters:192bits,35URL-safe characters, within the current39-character bot callback limit. Entropy failure yields an error and no partial token.
- `CreateMassInviteWithID(ctx, id, request, remote)` is an additive Go-only facade/service method. The public HTTP DTO, routing and fresh-ID `CreateMassInvite` behavior are unchanged. IDs must be generated and durably reserved by the trusted product host, never derived from known owner/goal/assignment values. Shape validation does not prove caller-supplied entropy.
- `dbo4invitus.CodeRules` is the one table that says, for a product and a kind of invite, how long a new code is, whether the invite gets a PIN, and which other form its invites can have. An invite is always read as it was stored: with a long ID or a short code, and with a PIN or without one.
- `CreateMassInviteOnce` derives the codes of an invite (`dbo4invitus.DerivedCode` over a server key or an unguessable request ID), so nothing has to be reserved first. In one transaction it looks up both forms. When an invite of the same person to the same targets exists in any form and any state, it returns that one and never makes a second one, so the table can change in any direction. Kinds that renew their links take the next number after an ended one. A code of another invitation is left alone, and the next number is used.
- `InviteCodes.Find` returns all invites of one person to the same targets, in both forms, so that the owning product can end them together.
- `CreateMassInviteWithID` also takes a random short code (`NewReservedCode`) that the caller stored first. When another invitation has it, the answer is `ErrInviteCodeTaken`.
- The same existing authorization body handles fresh and reserved creation. Spaceless non-role-granting invites retain the current supported path; Space-bound invites still require current membership, grantable roles and an ungated Space. A replay does not bypass current authorization.
- The new method accepts pending creation input and a valid reserved-ID shape. Every way to make a mass invite cuts the expiry to Firestore's microseconds, always in the same way, so a repeated request keeps the same binding. The existing financial/domain acceptance windows remain the consumer's authority.
- Inside the authorized transaction, an absent ID is inserted once. An occupied ID must match all immutable fields, including owner, Space, type/channel, gate, role grants, recipient restrictions, ordered target IDs, message and expiry. A mismatch returns `ErrReservedInviteConflict`; read/insert/transaction failures remain errors with no acknowledged response.
- Only lifecycle/delivery state and generated PIN/creation metadata are excluded from comparison. Equal replay is read-only and returns the original record, preserving its original PIN, creation metadata, status, expiry, claims/revocations and delivery counters. Nil/empty optional role/target arrays compare equivalently. Expiry compares at its exact UTC instant.
- Returning a previously revoked/expired/claimed envelope is recovery evidence, not usable authority. Consumers must inspect the returned lifecycle and reauthorize it. This method sends no notifications and makes no exactly-once message-delivery claim.
- No storage path, root, rule, index, scheduler, wallet or other product is changed. Commitius's durable reservation, owner/referee projections and real host wiring are separate consumer work; existing free-text flows continue their existing APIs.

## Acceptance Criteria

### AC: one-envelope

- Given a reserved ID and valid owner request, when its insert commits but the response is lost, subsequent equal requests return the original ID and record. Concurrent equal calls converge on that record; concurrent conflicting input selects one binding and rejects the other. Storage errors acknowledge no invite.
- Given a changed owner/Space, purpose, assignment, terms version, change ID, expiry, roles, gate, recipient restriction or other immutable content under an occupied ID, the request conflicts or fails authorization and the existing record remains byte-for-byte semantically unchanged.

### AC: authority

- Missing trusted actor, invalid request/ID, unsupported terminal creation input or unrepresentable expiry fails without minting. Server-owned inviter/client attribution is normalized as in the existing service.
- Current Space membership, role ceiling and product gate are enforced on first insert and on replay, including after membership is revoked. Spaceless requests cannot grant a Space member role.
- The public HTTP route cannot accept a reserved ID through a new DTO field; no route is added. Existing create/claim/revoke regression tests remain green.

### AC: capability

- Opaque ID factory outputs decode to24bytes, fit the35-character format and current callback limit, and expose no public grant fields. An entropy failure yields no token.
- After status/claim/revocation/delivery changes, equal replay preserves the whole stored record, original PIN and expiry; it never writes a renewed pending envelope.
- Owning source tests cover storage failure, lost replies, concurrency, occupied conflicts, current authorization and preservation. Real Firestore transaction qualification precedes a provider production-readiness claim. Consumer authenticated saved-goal/referee journey and publication remain required before typed client enablement.

## Qualification record

The owning source reuses the existing guarded creation body and adds no HTTP field or route. Focused tests and the existing Invitus create/claim/gate/revoke regressions pass in capped containers. An isolated network-none Firestore emulator with the real SDK and DAL verifies an actual commit followed by a lost reply, exact recovery without stored changes, equal/different concurrent first insert and preservation of an expired envelope. The existing Firestore CI job now explicitly selects that integration test. These are provider tests, not production IAM/rules or an authenticated ibetican friend journey.

The [first independent review](review-r1.md) identified a mutable inline-message ID accidentally included in the immutable binding. An actual `SetInviteStatus(..., WithInlineMessageID(...))` regression failed before the correction. The binding now excludes that delivery field, while an equal replay preserves its saved value and status. Focused tests and the repeated real Firestore test pass after the correction, including the actual status-update-to-replay sequence. The [corrective review](review-r2.md) verifies the bound source and CI selection and closes the finding with no remaining findings in this provider slice. Consumer reservation and publication remain required; this source record does not claim them.

## Open Questions

No new product or financial-policy decision is needed. Consumer delivery reservation, exact versioned target/expiry roundtrip and full referee terms/consent remain implementation prerequisites. Notification retry guarantees are separate from envelope identity. This feature remains Draft pending independent review and qualification; source presence is not a deployed delivery claim.

---
*This document follows the https://specscore.org/feature-specification*
