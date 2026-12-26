---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Space Archive

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-archive?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-archive?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-archive?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-archive?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

An owner or admin archives a Space to close it without deleting anything, and can restore it later. A personal Space can not be archived.

## Problem

A Space's last owner can not leave it or be removed until someone else is an owner (founder, 2026-12-26; enforced in `sneat-co/contactus`). Without another way out they would be stuck with a Space they no longer want: `delete_space` deletes only empty group Spaces, and the archive command had no HTTP route. The founder's answer of the same day: "Last owner can archive space", and "Can't archive personal private space".

## Behavior

1. `POST /v0/spaces/archive_space` and `POST /v0/spaces/restore_space` take `{"spaceID": "..."}` and answer 204 with no body. Both are `RootSpaceLifecycleAuthority.TransitionRootSpaceStatus` between `active` and `archived`, with a new lifecycle epoch per change. Repeating a call changes nothing.
2. Only a current owner or admin may call them (`dal4spaceus.ReadSpaceManagerInSession`), whether or not the Space has other members. Anyone else gets 403, and so does a missing Space.
3. Refused with 400, writing nothing:
   - archiving a personal Space, also one stored with the legacy type `private`;
   - archiving a Space that has an active child Space;
   - restoring a child Space whose parent is not active.

   Creating a child Space under a parent that is not active is refused too, so an active child is never under an archived parent.
4. Archiving keeps the Space, its data and its members. The members can still open it, so an owner can restore it. The Space's status and the `status` in every member's brief of it (`users/{uid}.spaces.{id}`) change in one transaction, and `my_spaces` leaves the Space out. A Space with more than 400 members has its briefs left to the brief backfill, as for the other brief fields.
5. A legacy Space without a lifecycle epoch gets its first one from its first archive through these routes. The internal command still refuses such a Space.
6. Someone who archived their family Space and creates a family Space again gets a new one. A lookup of a user's Space by type returns an archived Space only when there is no other.

## Acceptance Criteria

- **Archive and restore:** when an owner archives a family, group or company Space, the Space and each member's brief of it are `archived`, `userIDs` is unchanged, and `my_spaces` omits it; archiving again changes nothing; restoring makes the Space and the briefs `active` and lists it again.
- **Personal refused:** archiving a Space of type `personal` or `private` is refused with 400 and changes nothing.
- **Managers only:** an ordinary member and an outsider get 403 and change nothing.
- **Children:** a parent with an active child can not be archived; once the child is archived it can; the child can not be restored and no new child can be created while the parent is archived.
- **All or nothing:** when any read or write fails, neither the Space nor a brief has changed.
- **New family Space:** creating a family Space returns the existing one while it is active, and a new one after it was archived.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
