---
format: https://specscore.md/feature-specification
status: Implementing
---

# Feature: Space Delete and Invite Revoke

> [SpecScore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-delete-and-invite-revoke?op=request-change) |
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
2. Only a Space owner may call it: the actor must be in `Space.UserIDs` and
   their own Space brief must carry the `owner` role. Others get 403.
3. Only pending-like invites (`pending`, `sending`, `sent`) are revoked.
   Accepted, declined, expired and revoked invites are left untouched; naming
   one by ID is a no-op that reports `revokedCount: 0`. Naming an unknown
   invite, or one of another Space, is a 400.
4. Revoking sets `status` to `revoked`. The invite record is never deleted, so
   the audit trail survives.
5. One call revokes at most 100 invites in one transaction
   (`MaxInvitesRevokedPerTransaction`) and answers
   `{"revokedCount": n, "hasMore": bool}`; the caller repeats while `hasMore`.
6. Contract for other modules, `invitus/contract4invitus`:
   - `SpaceInviteRevoker.RevokePendingSpaceInvites(ctx facade.ContextWithUser, spaceID) (revoked int, err error)`
     revokes all pending invites acting as the authenticated owner in `ctx`.
     It repeats bounded batches up to 20 (2,000 invites) and then returns
     `ErrTooManyPendingInvites`; revoked batches stay revoked.
   - `PendingSpaceInvitesReader.HasPendingSpaceInvitesInSession(ctx, session, spaceID) (bool, error)`
     reads only through the supplied session.
   - `facade4invitus.NewSpaceInvites()` implements both; the host wires it
     into consumers (for example DataTug's backend port).

### Space delete (spaceus)

1. `POST /v0/spaces/delete_space` with body `{"spaceID": "..."}`. Success is
   204 with no body.
2. It refuses, writing nothing, unless every condition holds. Each refusal is
   a `*facade4spaceus.DeleteSpaceRefusal` whose message starts with its code:

   | Code | HTTP | Condition violated |
   |------|------|--------------------|
   | `space_delete_space_not_found` | 400 | the Space exists |
   | `space_delete_not_owner` | 403 | the caller is a member holding the `owner` role |
   | `space_delete_not_group` | 400 | the Space type is `group` (never personal, family, company or any other) |
   | `space_delete_other_users` | 400 | `Space.UserIDs == [caller]`; other members are removed first via contactus `remove_space_member` |
   | `space_delete_public_slug` | 400 | `PublicSlug == nil` |
   | `space_delete_module_without_cleanup` | 400 | every module holding data has a registered cleanup participant |
   | `space_delete_child_spaces` | 400 | no Space has `parentSpaceID` equal to this Space |
   | `space_delete_invites_unverified` | 400 | a pending-invites reader is registered (invitus registers one) |
   | `space_delete_pending_invites` | 400 | the Space has no pending, sending or sent invite |
   | `space_delete_too_many_core_records` | 400 | at most 100 capability reservation records exist under the Space |
   | `space_delete_module_data_remains` | 400 | every participant's prepared cleanup reports `IsEmpty` |

3. Modules holding data are `Space.Modules` plus `contactus`, because
   `CreateSpace` writes contactus records for every Space whether or not
   `contactus` is listed in `Space.Modules`.
4. Cleanup participant contract, `spaceus/contract4spaceus`:
   - `SpaceDataCleanupParticipant.PrepareSpaceDataCleanup(ctx, tx, SpaceDataCleanupRequest{SpaceID, ModuleID, ActorUserID}) (SpaceDataCleanup, error)`
     only reads.
   - `SpaceDataCleanup.IsEmpty() bool` is the "nothing would remain" check;
     `SpaceDataCleanup.DeleteSpaceData(ctx, tx) error` only writes.
   - A module registers its participant at startup with
     `facade4spaceus.RegisterSpaceDataCleanupParticipant(moduleID, participant)`.
5. In ONE read-write transaction, with all reads before the first write
   (Firestore's rule): load the Space and the caller's user record, check the
   refusals, query child Spaces, pending invites and capability reservations,
   and prepare every participant. Then write: run each participant's
   `DeleteSpaceData`, delete the capability reservations, remove the Space
   from the caller's user record (`spaces.{id}`, `spaceIDs`, and
   `defaultSpaceRef` when it pointed at this Space), and delete `spaces/{id}`.
   Any failure rolls the whole transaction back.
6. Invite records of the deleted Space are kept as audit history.

## Acceptance Criteria

- **Revoke:** an owner revokes every pending, sending and sent invite of the
  Space, or one named invite; non-pending invites and invites of other Spaces
  are unchanged; nothing is deleted; members and strangers get 403; batches
  over 100 report `hasMore`; the contract loop revokes them all within its
  bound and fails with `ErrTooManyPendingInvites` past it.
- **Delete, good path:** an owner who is the only user of a group Space with
  no children, slug or pending invites, whose modules all have empty
  participants, deletes it; the Space record, module ext records, capability
  reservations and the owner's Space brief are gone; other Spaces remain.
- **Delete, refusals:** each row of the table above refuses with its code and
  HTTP class and leaves every record unchanged.
- **Atomicity:** an injected fault in any read or write (including after a
  participant has already deleted its records) rolls back the whole deletion.
- **Verifies:** memory-DAL tests in `invitus/facade4invitus` and
  `spaceus/facade4spaceus` cover the above with 100% statement coverage of
  the new code; route and handler-count tests pin both routes.

## Open Questions

- The contactus module lives in `sneat-co/contactus`; it must register its
  `SpaceDataCleanupParticipant` for `contactus` before any Space can be
  deleted. Until then every deletion refuses with
  `space_delete_module_without_cleanup`.

---
*This document follows the https://specscore.md/feature-specification*
