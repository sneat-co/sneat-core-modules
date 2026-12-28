---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Invite Product Gate

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-product-gate?op=request-change) |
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
   `gate` to any caller that knows the invite ID and Space ID, so the gate
   itself is not secret; only claiming is gated.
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

## Hextlers TEST invitations

In [complimentary hosting #1010](https://github.com/sneat-co/backstage/issues/1010),
Alex approved the shared storage layout on 2026-12-28 with “Approve this
Invitus and Premium layout for implementation”. Invitus owns the private
invitation at `ext/invitus/invites/{id}`. It uses `targetType` equal to
`hextlers_host_days` and `environment` equal to `test`. The record keeps the
trimmed bare delivery `address`, the issuing `fromUserID`, the fixed duration
in `grantUnits`, `limit` equal to 1, and an exclusive `expires` timestamp. The
existing `sent`, `claimed` and `toUserID` fields record the delivery and claim
lifecycle. `environment` is omitted from existing invitation records. No new
collection or index is needed.

#### REQ: hextlers-private-hosting-invite

Only Hextlers's authorized server can call the Go-only
`contract4invitus.HextlersHostingInvites` contract. The product supplies a
server-generated code, issuance instant, expiry, verified issuer ID, address
and positive whole hosting duration. The `hi_` prefix reserves this
private code namespace. The suffix encodes 192 bits of server secret entropy.
The original trimmed address is retained for delivery. Recipient comparisons use
`NormalizeHextlersHostingInviteAddress`, which preserves the exact local part and
compares the DNS domain in its ASCII IDNA lookup form.

`Issue` reads the code in the caller's DALgo transaction. An absent code
inserts one pending record. An exact retry compares the address in its lookup
form and returns the original delivery address and record,
including any terminal lifecycle. A changed immutable input or a malformed
occupied record conflicts. `Read` validates the purpose, environment, full
record shape and exclusive expiry binding even when returning a terminal
record to a trusted caller. Failed lookup returns no receipt data. An invite
carries no Space, roles, PIN, wallet gift, or discount. The hosting duration
represents fixed service coverage. [Paymentus ownership](https://github.com/sneat-co/paymentus/blob/main/spec/features/wallet-money-movements/README.md#req-ownership)

Generic mint, preview, lookup, list, status, send, revoke, accept and decline
refuse or omit invitations marked by the private code prefix, dedicated target
or stored environment. The refusal precedes PIN checks, contact lookup, role
or gift processing and delivery. The product must separately verify the
recipient's current registered verified email and establish deadline and
one-claim proof before writing a grant. This contract does not send mail,
qualify a claim, write entitlement state, or mount a public route.

### AC: hextlers-issue-recovery

- The DALgo transaction creates one pending TEST record. A lost commit reply
  followed by an exact retry returns the saved receipt without mutating its
  binding or lifecycle. A changed immutable input, invalid record or storage
  failure cannot be acknowledged as a successful issue.
- Invalid email, issuer, environment, expiry, duration, claim metadata or an
  attached role, discount, PIN or wallet gift fails validation.

### AC: hextlers-generic-invisibility

- A private code, a malformed record carrying the dedicated target, and a
  malformed record carrying the environment marker each return no private
  metadata through generic readers and make no generic notification, status,
  revoke or claim write. Both native and legacy personal and mass paths
  continue accepting their existing invitation shapes.

#### REQ: hextlers-claim-evidence

On 2026-12-28 Alex approved “Approve these private recovery fields”.
Invitus adds one bounded `hostClaim` to the same private TEST record. Its
fields are `attemptHash`, `uid`, `space`, `observedAt`, `identityUntil`,
`snapshotAt`, `paidUntil`, `earlierUntil`, `from` and `until`. The last two
appear only when the invitation is accepted. `claimed` records the original
reservation's authoritative mutation time. `toUserID` matches the reserved
UID. Claim evidence uses the existing record and needs no collection or index.

The trusted TEST product server passes a fresh verified email and identity
window. The claim contract verifies the account's current registered Personal
Space in the supplied DALgo transaction and compares the normalized recipient
email. The issuer may claim with the matching verified email and Personal
Space. Complimentary coverage grants hosting access and conveys no authority
to issue invitations. The reservation freezes the identity bounds and verified
coverage horizons without granting access. Competing attempts cannot replace
it. The caller stages the invite and companion Gameboard reservation in one
transaction.

The attempt digest binds the immutable invitation code, issuer, recipient,
duration, issue time and expiry to the verified account, identity observation,
snapshot and both coverage horizons. The product and Invitus use one canonical,
domain-separated encoding. Every claim operation recomputes the digest from
the stored proposal. A valid-looking record with a changed duration, account,
cutoff or horizon cannot qualify or clear the original reservation.

Finalize strongly rereads the exact reservation and checks the authoritative
store mutation time against the trusted snapshot and read time. The mutation
must precede both exclusive deadlines. Coverage starts at the latest of that
mutation and the two frozen coverage horizons. The end adds the invited
whole UTC days and must remain representable. The exact acceptance and
Gameboard interval take effect in one transaction. An accepted receipt can
be recovered with the original account's freshly verified address, including
after expiry and after a later invitation changes the Gameboard interval.
Internal rereads use the original UID, Personal Space and attempt digest.

The invite stays immutable while an attempt is pending. A provider dispatch
acceptance discovered during that interval stays recoverable in the dispatch
authority until the invitation can be updated safely. Only an exact persisted
late or unrepresentable reservation permits staging its release, in the same
transaction as clearing the companion fence. Partial, missing, changed, or
untrusted evidence cannot qualify a grant or clear a pending reservation.

### AC: hextlers-claim-recovery

- A timely TEST reservation can finalize using strong proof after both the
  invitation and identity windows expire. A failed companion transaction
  commits neither write. A lost commit reply recovers the original immutable
  receipt. Later coverage activity leaves its dates and account intact.

### AC: hextlers-claim-refusal

- Unauthorized, expired, late, mismatched and unproven attempts receive
  no grant or another claimant's receipt. A fenced old attempt cannot be
  finalized. Generic paths hide even a malformed record carrying only a
  private claim marker.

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
*This document follows the https://specscore.org/feature-specification*
