---
format: https://specscore.md/feature-specification
status: Implementing
---

# Feature: Invite Product Gate

> [SpecScore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

A Space can be gated to one product flow: every invite into it is refused by Sneat's generic claim paths, and only the owning product claims it, in-process, after its own checks.

## Problem

DataTug's `create_invite` mints a personal link invite in the project's
dedicated Space, and `join_project` claims it in-process only after checking
the joiner's plan. Anyone holding such a link could instead claim it through
Sneat's public `POST /v0/invites/accept_personal_invite`, which checks only
space, pin and status. Any Space member could also mint an ordinary invite
into that Space through the public create routes (for example
`GET /v0/invites/invite_link_for_member`) and hand it to a Free friend. Either
way the friend became a member of the Space, and Space members read
`spaces/{s}/ext/datatug/projects/**` directly under the Firestore rules, so
"joining requires a paid plan" was bypassed at the data level.

Founder decision, 2026-10-29, verbatim: "Gate the invites". DataTug invites
can only be accepted through `join_project`; Sneat's generic invite accept
refuses them. The Firestore rules are not changed.

## Behavior

1. **The gate lives on the Space.** `dbo4spaceus.SpaceDbo.InviteGate`
   (`inviteGate`, optional) names the product flow that alone may admit
   people to the Space through an invite, for example `datatug.project_join`.
   Empty means ungated, and every Space without it behaves exactly as before.
   `dbo4spaceus.ValidateInviteGate` accepts empty or a dotted lower-case name
   of at most 64 characters (`[a-z0-9][a-z0-9_-]*` segments joined by `.`).
   The product that creates the Space sets it server-side, in the creating
   transaction; no client or invitus route sets or clears it.
2. **Create.** Every personal invite minted into a gated Space, by any route
   including the public `create_invite_for_member` and
   `invite_link_for_member`, gets the Space's gate stamped on
   `dbo4invitus.InviteDbo.Gate`. No route can ask for another gate. A mass
   invite into a gated Space is refused with `ErrInviteGated`.
3. **The effective gate** of an invite is its stamped `Gate`, else its Space's
   current `InviteGate`. The fallback also covers invites minted before the
   Space was gated.
4. **Generic claims refuse a gated invite.** With
   `facade4invitus.ErrInviteGated`, which wraps `facade.ErrForbidden` and
   whose message starts with the stable code `invite_gated`:
   - `facade4invitus.ClaimPersonalInvite`, and so the public
     `POST /v0/invites/accept_personal_invite` and
     `POST /v0/invites/decline_personal_invite` routes. The route logs the
     full error, then answers 403 with a JSON `error.message` that starts with
     `forbidden: invite_gated:`.
   - `facade4invitus.ClaimInvite` (the generic status claim used by game and
     bot adapters). It does not load the Space, so it checks the stamped
     `Gate`; mass invites, the ones it mostly serves, never exist in a gated
     Space.
   On the claim routes the refusal comes after the pin check, so a caller
   without the invite's pin learns nothing about the gate there; it comes
   before any write, for accept and decline alike, and nothing is written.
5. **The owning product claims in-process.**
   `facade4invitus.ClaimPersonalInviteWithOptions(ctx, request,
   facade4invitus.AllowGate("datatug.project_join"))` claims (accepts or
   declines) an invite whose effective gate matches any allowed gate; a
   caller allowing a different gate is refused like a generic claim. Ungated
   invites stay claimable with or without the option.
   `ClaimPersonalInvite`'s signature is unchanged, so existing callers and
   their test stubs compile as before.
6. **Reading stays open.** `join_info` and `GET personal_invite` keep
   returning a gated invite. `personal_invite` hides the pin but returns
   `gate` to a signed-in member of the Space, so the gate itself is not secret
   from its members; a signed-in non-member is refused as `unauthorized`. Only
   claiming is gated.
   `join_info` answers an accepted gated invite with a long pin in reduced
   form (Space, status, inviter title), so a member reopening their link
   reaches the project; it refuses every other finished invite.
7. **No extra reads.** Both checks use the Space the claim and create
   transactions already load (`session.Space()`).

## Acceptance Criteria

- A personal invite minted into a gated Space by any create route carries the
  Space's gate; in an ungated Space it carries none.
- A mass invite into a gated Space is refused with `ErrInviteGated`.
- A claim through `ClaimPersonalInvite` (accept or decline) of an invite
  whose effective gate is non-empty -- stamped, inherited from the Space, or
  stamped while the Space is no longer gated -- fails with `ErrInviteGated`
  (`ErrForbidden`), and no space, module, user or invite write is made.
  `ClaimInvite` of a stamped invite fails the same way.
- The public accept and decline routes answer 403 with a message leading with
  `invite_gated`, however the transaction wrapped the error.
- `ClaimPersonalInviteWithOptions` with the matching `AllowGate` accepts
  (the claimant joins the Space) or declines a gated invite; with a different
  gate it is refused.
- An ungated invite in an ungated Space is claimed by every path as before.
- A malformed gate fails `SpaceDbo.Validate` and `InviteDbo.Validate`.
- **Verifies:** tests in `spaceus/dbo4spaceus`, `invitus/dbo4invitus`,
  `invitus/facade4invitus` and `invitus/api4invitus` cover the above with
  100% statement coverage of the new code.

## Open Questions

- Firestore rules are unchanged (founder 2026-10-29, Option A). A member who
  joined through the owning product keeps Space-level direct read even if the
  product's own entitlement later lapses; DataTug accepts this for v1.
- No backfill: DataTug stamps its project Spaces from creation, and nothing
  that predates the gate is deployed. A product that gates an existing Space
  later must stamp it itself; its unstamped invites are then gated through
  the Space fallback.
- Follow-up for the Sneat app (not changed here): Sneat's `JoinSpacePage`
  shows a raw 403 when a DataTug link is opened there. It should map
  `invite_gated` to a hint to open the invite in the product that sent it.
  The invitee cannot decline a gated invite from Sneat either.

---
*This document follows the https://specscore.md/feature-specification*
