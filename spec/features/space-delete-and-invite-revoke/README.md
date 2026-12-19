---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Space Delete and Invite Revoke

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

Owner-only revoke of a Space's pending invites, and fail-safe deletion of an emptied group Space with module cleanup participants.

## Problem

DataTug deletes a Space-backed project together with its dedicated Space. Core
had no way to retire a Space's outstanding invites, nor to delete a Space at
all. Deleting must never destroy a Space other people still use, and must
never orphan or silently destroy data a module stored in the Space.

## Behavior

### Invite revoke (invitus)

1. `POST /v0/invites/revoke_space_invites` with body
   `{"spaceID": "...", "inviteID": "..."}`. `inviteID` is optional; without
   it the call revokes every pending invite of the Space.
2. Only a current Space owner may call it, checked by the shared
   `dal4spaceus.ReadSpaceOwnerInSession`: the Space lists the actor in
   `UserIDs`; the actor's user record is active, not merged
   (`MergedIntoUserID == ""`), lists the Space in `spaceIDs`, and its Space
   brief carries the `owner` role. Anyone else gets 403, and so does a
   missing Space, so the answer never reveals whether a Space exists.
3. Pending-like invites are revoked: `pending`, `sending`, `sent`, and the
   legacy live statuses `active` and empty (`""`) that older versions wrote
   and the claim path still honours. Accepted, declined, expired and revoked
   invites are left untouched; naming one by ID is a no-op that reports
   `revokedCount: 0`. Naming an unknown invite, or one of another Space, is a
   400.
4. Revoking sets `status` to `revoked` and stamps the `revoked` time. The
   record is never deleted, so the audit trail survives. `InviteDbo` has no
   field for who revoked it.
5. One call revokes at most 100 invites in one transaction
   (`MaxInvitesRevokedPerTransaction`) and answers
   `{"revokedCount": n, "hasMore": bool}`; the caller repeats while `hasMore`.
6. The Space-wide path does not remove the contacts' invite briefs. The
   contactus port (`ContactusAccess`, implemented in `sneat-co/contactus`)
   only offers one contact per transaction, so the single-invite replace flow
   is the only one that calls `AppendContactDeleteInviteBrief`.
7. Contracts:
   - `invitus/contract4invitus.SpaceInviteRevoker.RevokePendingSpaceInvites(ctx facade.ContextWithUser, spaceID) (revoked int, err error)`
     revokes all pending invites acting as the authenticated owner in `ctx`.
     It repeats bounded batches up to 20 (2,000 invites) and then returns
     `ErrTooManyPendingInvites`; revoked batches stay revoked.
   - `spaceus/contract4spaceus.PendingSpaceInvitesReader.HasPendingSpaceInvitesInSession(ctx, session, spaceID) (bool, error)`
     is owned by its consumer, Core Spaces, and reads only through the
     supplied session.
   - `facade4invitus.NewSpaceInvites()` implements both. `invitus.Extension()`
     registers it as Core Spaces' reader; the host wires the revoker into its
     consumers (for example DataTug's backend port).

### Space delete (spaceus)

1. `POST /v0/spaces/delete_space` with body `{"spaceID": "..."}`. Success is
   204 with no body.
2. It refuses, writing nothing, unless every condition holds. Each refusal is
   a `*facade4spaceus.DeleteSpaceRefusal` whose message starts with its code:

   | Code | HTTP | Condition violated |
   |------|------|--------------------|
   | `space_delete_not_owner` | 403 | the caller is a current owner (same check as invite revoke); also returned for a missing Space |
   | `space_delete_not_group` | 400 | the Space type is `group` (never personal, family, company or any other) |
   | `space_delete_other_users` | 400 | `Space.UserIDs == [caller]`; other members are removed first via contactus `remove_space_member` |
   | `space_delete_public_slug` | 400 | `PublicSlug == nil` |
   | `space_delete_host_extensions_undeclared` | 400 | the host has called `facade4spaceus.DeclareHostExtensions` |
   | `space_delete_invites_unverified` | 400 | a pending-invites reader is registered (invitus registers one) |
   | `space_delete_too_many_core_records` | 400 | at most 100 `ext` records and at most 100 capability reservations exist under the Space |
   | `space_delete_module_without_cleanup` | 400 | every module that may hold data has a registered cleanup participant |
   | `space_delete_child_spaces` | 400 | no Space has `parentSpaceID` equal to this Space |
   | `space_delete_pending_invites` | 400 | the Space has no pending-like invite (including legacy `active` and `""`) |
   | `space_delete_module_data_remains` | 400 | every participant's prepared cleanup reports `IsEmpty` |

3. **Which modules are asked.** `Space.Modules` is not a record of where data
   lives: modules write `spaces/{id}/ext/{module}` without registering
   there, and Firestore can hold "phantom" ext parents (subcollections under
   a missing `ext/{module}` document) that no query finds. The set is
   therefore the union of:
   - every extension the host declared with
     `facade4spaceus.DeclareHostExtensions(configs...)`. There is no global
     extension registry in sneat-go-core, so the host composition root
     declares the full `[]extension.Config` it registers. Until it does,
     every delete refuses;
   - every module required by `facade4spaceus.RequireSpaceDataCleanup`.
     `sneat_core_modules.RegisterCoreSpaceDataCleanup`, called by
     `CoreExtensionsWithOptions`, requires all of this repository's modules;
   - every document ID a bounded keys-only query of `spaces/{id}/ext` finds;
   - `Space.Modules`, which can only add requirements.
4. **Every host module must register** either a real participant or the
   explicit no-data declaration `contract4spaceus.NoSpaceData()` with
   `facade4spaceus.RegisterSpaceDataCleanupParticipant(moduleID, participant)`.
   `contract4spaceus.RefuseWhileDataExists(probe)` serves a module that can't
   yet clean its data safely. This repository registers:

   | Module | Participant |
   |--------|-------------|
   | `linkage` | deletes an empty `ext/linkage`; refuses while any Space link remains (links are mirrored on the other Space) |
   | `sso` | refuses while `ext/sso` exists (global `ext/sso` domain and host routes point at the Space) |
   | `windows` | refuses while `ext/windows` or any window, grant or subject record exists |
   | `auth`, `oauth`, `generic`, `invitus`, `userus`, `spaceus` | `NoSpaceData`: invites are root records kept as audit history; user briefs and Core's capability reservations are cleaned by DeleteSpace itself |

   Modules in other repositories (contactus, listus, assetus, calendarius,
   budgetus, datatug, ...) must each register theirs before a delete can
   succeed in a host that loads them. contactus's records exist in every
   Space, so it is needed by every host that loads contactus.
5. Participant contract, `spaceus/contract4spaceus`:
   - `SpaceDataCleanupParticipant.PrepareSpaceDataCleanup(ctx, tx, SpaceDataCleanupRequest{SpaceID, ModuleID, ActorUserID}) (SpaceDataCleanup, error)`
     only reads.
   - `SpaceDataCleanup.IsEmpty() bool` is the "nothing would remain" check;
     `SpaceDataCleanup.DeleteSpaceData(ctx, tx) error` only writes.
6. In ONE read-write transaction, with all reads before the first write
   (Firestore's rule, enforced in tests by a guard that fails any read after
   a write): authorize; check the refusals; query `ext`, child Spaces,
   pending invites and capability reservations; and prepare every
   participant. Then write: run each participant's `DeleteSpaceData`, delete
   the capability reservations, remove the Space from the caller's user
   record (`spaces.{id}`, `spaceIDs`, and `defaultSpaceRef` when it pointed
   at this Space), and delete `spaces/{id}`. Any failure rolls the whole
   transaction back.
7. Invite records of the deleted Space are kept as audit history.

## Acceptance Criteria

- **Revoke:** an owner revokes every pending-like invite of the Space
  (including legacy `active` and `""`), or one named invite, stamping the
  `revoked` time; non-pending invites and invites of other Spaces
  are unchanged; nothing is deleted; members, strangers, inactive or merged
  users and callers naming a missing Space get 403; batches
  over 100 report `hasMore`; the contract loop revokes them all within its
  bound and fails with `ErrTooManyPendingInvites` past it.
- **Delete, good path:** an owner who is the only user of a group Space with
  no children, slug or pending invites, in a host that declared its
  extensions and whose modules all have empty participants, deletes it,
  including the data of a module found only through its `ext` record; the Space record, module ext records, capability
  reservations and the owner's Space brief are gone; other Spaces remain.
- **Delete, refusals:** each row of the table above refuses with its code and
  HTTP class and leaves every record unchanged. That includes a host
  extension without a participant (phantom data) and `ext` data of a module
  that is neither declared nor in `Space.Modules`.
- **Atomicity:** an injected fault in any read or write (including after a
  participant has already deleted its records) rolls back the whole deletion;
  both features' happy paths pass under the reads-before-writes guard, and a
  participant that reads in `DeleteSpaceData` fails under it.
- **Verifies:** memory-DAL tests in `invitus/facade4invitus` and
  `spaceus/facade4spaceus` cover the above with 100% statement coverage of
  the new code; route and handler-count tests pin both routes.

## Open Questions

- The host (sneat-go) must call `facade4spaceus.DeclareHostExtensions` exactly
  once, before serving, with every extension it registers; a second call
  panics. Until then every delete refuses with
  `space_delete_host_extensions_undeclared`.
- The declared set must cover every module that writes Space data anywhere in
  the deployment, not only the modules this host loads: a module writing
  `spaces/{id}/ext/{module}/...` from another service sharing the database is
  added with `facade4spaceus.RequireSpaceDataCleanup` before declaring.
  Otherwise its data under a phantom `ext/{module}` parent (one with no
  document, which the ext scan cannot see) would be orphaned.
- contactus (`sneat-co/contactus`) and every other non-core module the host
  loads must register a participant; until then a delete refuses with
  `space_delete_module_without_cleanup`.

---
*This document follows the https://specscore.org/feature-specification*
