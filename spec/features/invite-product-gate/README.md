---
format: https://specscore.md/feature-specification
status: Implementing
---

# Feature: Invite Product Gate

> [SpecScore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

A personal invite can be gated to one product flow: Sneat's generic claim paths refuse it, and only the owning product claims it, in-process, after its own checks.

## Problem

DataTug's `create_invite` mints an ordinary personal link invite in the
project's dedicated Space, and `join_project` claims it in-process only after
checking the joiner's plan. Anyone holding the link could instead claim it
through Sneat's public `POST /v0/invites/accept_personal_invite`, which checks
only space, pin and status. That made a Free user a member of the Space, and
Space members read `spaces/{s}/ext/datatug/projects/**` directly under the
Firestore rules, so "joining requires a paid plan" was bypassed at the data
level.

Founder decision, 2026-10-29, verbatim: "Gate the invites". DataTug invites
can only be accepted through `join_project`; Sneat's generic invite accept
refuses them. The Firestore rules are not changed.

## Behavior

1. `dbo4invitus.InviteDbo.Gate` (`gate`, optional) names the product flow
   that alone may claim the invite, for example `datatug.project_join`. Empty
   means ungated: every invite written before this field existed, and every
   invite that does not ask for a gate, behaves exactly as before.
   `dbo4invitus.ValidateInviteGate` accepts empty or a dotted lower-case name
   of at most 64 characters (`[a-z0-9][a-z0-9_-]*` segments joined by `.`).
2. **Create.** In-process product code sets
   `facade4invitus.InviteContactRequest.Gate` before calling
   `CreateOrReuseInviteToContact`; the invite is stored with that gate. The
   field is tagged `json:"-"`, so the public create routes
   (`create_invite_for_member`, `invite_link_for_member`) never read it from a
   client and always mint ungated invites.
3. **Reuse.** An existing invite of the contact is reused only when its stored
   gate equals the requested gate (in addition to the existing status and
   member-role checks). Otherwise it is revoked and a fresh invite is minted:
   a gated request never gets an ungated invite, nor the reverse.
4. **Generic claims refuse a gated invite.** With
   `facade4invitus.ErrInviteGated`, which wraps `facade.ErrForbidden` and
   whose message starts with the stable code `invite_gated`:
   - `facade4invitus.ClaimPersonalInvite`, and so the public
     `POST /v0/invites/accept_personal_invite` and
     `POST /v0/invites/decline_personal_invite` routes. The route answers 403
     and its JSON `error.message` starts with `forbidden: invite_gated:`.
   - `facade4invitus.ClaimInvite` (the generic status claim used by game and
     bot adapters).
   The refusal comes after the pin check, so a caller without the invite's
   proof learns nothing about it, and before any write, for accept and
   decline alike. Nothing is written.
5. **The owning product claims in-process.**
   `facade4invitus.ClaimPersonalInviteWithOptions(ctx, request,
   facade4invitus.AllowGate("datatug.project_join"))` claims an invite whose
   gate matches any allowed gate; a caller allowing a different gate is
   refused like a generic claim. Ungated invites stay claimable with or
   without the option. `ClaimPersonalInvite`'s signature is unchanged, so
   existing callers and their test stubs compile as before.
6. **Reading stays open.** `join_info` and `personal_invite` keep returning
   invite information for a gated invite; only claiming is gated.

## Acceptance Criteria

- A gated invite claimed through `ClaimPersonalInvite` (accept or decline) or
  `ClaimInvite` fails with `ErrInviteGated` (`ErrForbidden`), and no space,
  module, user or invite write is made.
- The public accept and decline routes answer 403 with a message leading with
  `invite_gated`, however the transaction wrapped the error.
- `ClaimPersonalInviteWithOptions` with the matching `AllowGate` accepts or
  declines the gated invite; with a different gate it is refused.
- An ungated invite is claimed by every path as before.
- Create stores the requested gate; reuse with a mismatched gate in either
  direction revokes the stored invite and mints one with the requested gate;
  a matching gate reuses.
- A malformed gate fails `InviteDbo.Validate` and
  `InviteContactRequest.Validate`.
- **Verifies:** tests in `invitus/dbo4invitus`, `invitus/facade4invitus` and
  `invitus/api4invitus` cover the above with 100% statement coverage of the
  new code.

## Open Questions

- Firestore rules are unchanged (founder 2026-10-29, Option A). A member who
  joined through the owning product keeps Space-level direct read even if the
  product's own entitlement later lapses; DataTug accepts this for v1.
- Invites minted before this feature are ungated and stay claimable through
  the generic routes until the product re-issues them (reuse with the gate
  revokes and replaces the old one).

---
*This document follows the https://specscore.md/feature-specification*
