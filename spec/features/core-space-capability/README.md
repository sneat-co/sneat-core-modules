---
format: https://specscore.org/feature-specification
status: Stable
---

# Feature: Core Space Capability Authority

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/core-space-capability?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/core-space-capability?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/core-space-capability?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/core-space-capability?op=request-change) |
**Status:** Stable
**Source Ideas:** —

## Summary

Authenticated ordinary-space capability markers and bounded authority reservations for extension adapters.

## Problem

An extension needs a Core Spaces-owned prerequisite before it can bootstrap
space-scoped records: the current authenticated actor must be a member of an
ordinary active space, the space must carry the extension capability marker,
and a trusted server adapter needs a narrowly scoped authority reference. Those
facts must be decided together so a membership change or a command retry cannot
produce a marker without authority, or authority without a marker.

## Behavior

1. A trusted extension adapter calls `contract4spaceus.CapabilityAuthority.Reserve`
   with a target space, capability, purpose, stage, and opaque command ID. The
   actor is taken only from the authenticated request context.
2. Core Spaces runs its existing DALgo space worker transaction. It requires a
   present member actor and an **ordinary** target: active `family`, `group`,
   `company`, `space`, or `club`. It rejects `personal`, `system`, `spot`,
   `draft`, `archived`, `deleted`, missing, and non-member targets.
3. In that same transaction Core Spaces appends the capability to
   `SpaceDbo.Modules` if absent and stores durable command-deduplication
   evidence in a private child record, never in public `SpaceDbo` JSON. The
   persisted command value is SHA-256 digested, never raw.
4. It returns a random opaque reservation ID bound to capability, purpose,
   stage, actor, and space. The default lifetime is two minutes; caller-supplied
   TTLs are capped at five minutes. Trusted adapters validate the exact returned
   reservation through the same contract before acting. An adapter that will
   commit a follow-on record uses the optional
   `contract4spaceus.TransactionalReservationValidator` in that same DALgo
   read/write transaction; it captures one validation time before the
   retryable callback and supplies it to the validator. That time is normalized
   to UTC and must fall from the exact evidence's issue time (inclusive) until
   its expiry (exclusive), so a pre-issue timestamp fails closed.
5. Repeating the exact command and binding returns the original unexpired
   reservation. After expiry, the same immutable command receipt renews its
   short-lived opaque grant while retaining its conflict history. Reusing its
   command ID with any changed capability, purpose, stage, actor, space, or
   normalized TTL fails closed. Reservation entropy and one observed time are captured before
   the retryable transaction callback; no external authority request is
   performed inside that callback.
6. Validation reads the space and child evidence in one serializable DAL
   transaction and rechecks that the target remains active/ordinary, the actor
   remains a member, and the module marker remains present. The normal method
   owns that transaction; the transaction-bound method performs the identical
   checks in the trusted extension's already-open transaction, starts no nested
   transaction, and makes no external call from its callback.

This is intentionally only a generic any-member enablement prerequisite for a
non-official module marker. It does **not** confer official association,
organiser role, competition, or product-trust authority; those must be checked
by the owning product's stricter authority contract.

Journey: a member starts the bootstrap and receives one reservation; the space
simultaneously shows the capability marker; the trusted adapter validates that
same reservation and proceeds. A duplicate delivery sees the same reservation.
A conflicting duplicate, non-member, or lifecycle-ineligible space sees no
marker or usable reservation.

## Acceptance Criteria

- **Start — observable good result:** an authenticated member of an active
  ordinary space receives an opaque reservation bound to the requested
  capability, purpose, stage, command, actor, and space.
- **Middle — observable good result:** the same committed transaction has added
  the capability once to `SpaceDbo.Modules`; a retry does not create another
  marker or reservation.
- **End — observable good result:** the injected trusted adapter can validate
  the exact reservation in the same transaction as its follow-on record, while
  forged, revoked, corrupt, and expired reservations fail closed without that
  record committing.
- **Divergent epilogues:** a replay returns the same reservation; a changed
  purpose/stage/actor binding for the reused command is rejected without a
  mutation; personal/system/spot/deleted/archived and non-member targets are
  rejected.
- **Verifies:** focused memory-DAL tests cover the complete journey, replay,
  conflicts, lifecycle policy, forged/pre-issue/expired/corrupt evidence,
  revocation, and a caller-owned transaction that commits an extension record
  only after transaction-bound validation; module-wide Go tests, race tests
  where practical, vet, and SpecScore lint remain green.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
