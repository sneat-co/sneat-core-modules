---
format: https://specscore.org/features-index-specification
---

# Features

Feature specifications for this project.

## Index

| Feature | Status | Description |
|---------|--------|-------------|
| [Core Space Capability Authority](core-space-capability/README.md) | Stable | Authenticated ordinary-space capability markers and bounded authority reservations for extension adapters. |
| [Invite Gift](invite-gift/README.md) | Approved | A product-owned Invitus invite can carry a money gift. Each person who accepts it gets the gift once, as a promo credit in the product wallet of their Personal Space, in the same transaction that records the acceptance. |
| [Invite Product Gate](invite-product-gate/README.md) | Implementing | A Space can be gated to one product flow: every invite into it is refused by Sneat's generic claim paths, and only the owning product claims it, in-process, after its own checks. |
| [Interaction and AI usage telemetry](interaction-ai-telemetry/README.md) | Implementing | Record authenticated interactions, detection paths, actions, and AI calls from ecosystem clients in BigQuery. |
| [Space Archive](space-archive/README.md) | Implementing | An owner or admin archives a Space to close it without deleting anything, and can restore it later. A personal Space can not be archived. |
| [Space Rename](space-rename/README.md) | Implementing | An owner or admin gives a Space a new title, and every member sees it. |
| [Space Delete and Invite Revoke](space-delete-and-invite-revoke/README.md) | Implementing | Owner-only revoke of a Space's pending invites, and fail-safe deletion of an emptied group Space with module cleanup participants. |
| [Replayable mass invites](replayable-mass-invites/README.md) | Draft | Guarded in-process invitation creation using a durably reserved opaque ID; one envelope per delivery identity without new storage. |
| [Room codes](room-codes/README.md) | Implementing | Each player who invites people to an online room has an Invitus invite with a short code. People type it, scan it or open it as a link, and the invite counts who came. |
| [Space hierarchy and admission: nesting, upward membership and the admission port](space-hierarchy-and-admission/README.md) | Draft | Spaces nest to any depth (Acme › Engineering › Backend). In a tree that opts in, joining a team also makes the user an ordinary member of each ancestor, through the standard add-member path of spaceus and contactus, with the `member` role; never of its children. Every grant of direct membership, and every change that makes an existing membership count again, passes one admission port where a product can refuse it. |

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/features-index-specification*
