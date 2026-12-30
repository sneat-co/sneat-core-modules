---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Space Rename

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-rename?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-rename?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-rename?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-rename?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

An owner or admin gives a Space a new title, and every member sees it.

## Problem

A Space kept the title it was created with. `UpdateSpaceTitle` existed, but only Sportius called it, for its clubs and teams. The founder's own Space, which holds the public page `/ask/alex`, was titled "Business TEST 1010 0706", and a clean-up of test Spaces archived it on 2026-12-29. The founder's answer of 2026-12-30, when asked about a new title: "Rename it" (`sneat-co/backstage#1027`).

## Behavior

1. `POST /v0/spaces/update_space_title` takes `{"spaceID": "...", "title": "..."}` and answers 204 with no body. Sending the current title again only puts right a member's copy that differs from it.
2. Only a current owner or admin of the Space may call it, by the same check as [archiving](../space-archive/README.md) (`dal4spaceus.ReadSpaceManagerInSession`). A manager of the parent Space may not, unless they are one here too. Anyone else gets the same 403, and so does a missing Space.
3. Refused with 400, writing nothing:
   - an empty title, one with spaces around it, or one longer than 100 characters;
   - renaming a personal Space, also one stored with the legacy type `private`: apps name it by its type;
   - renaming a Space that is not active. An archived one is restored first;
   - renaming a Space with more than 400 members. One transaction writes every member's brief, and the batched update of [Space hierarchy and admission](../space-hierarchy-and-admission/README.md) (REQ `brief-status-sync`) is not built yet.
4. The title changes in the Space and in every member's brief of it (`users/{uid}.spaces.{id}`) in one transaction. The Space's ID, public slug and lifecycle epoch stay.
5. Copies made earlier keep the old title: invites already sent, and shared calendar windows until their next update.
6. Repeating the call that created a titled Space, with the same `requestID` and the old title, is refused with `request_id_reused` after a rename. Creating a Space compares the title in a repeated call with the current title, because linking a child and registering a Space write to the Space they get back. The first title is not stored, so the comparison can not tell a rename from a `requestID` used for another Space, and it does not catch a reuse whose title happens to match. A product that repeats a create call with a fixed `requestID` and title has to handle the refusal. A call without a title for a family Space does not look at the `requestID` while the person has an active family Space: it returns that Space, whatever its title is now.
7. The in-process `UpdateSpaceTitle` keeps its wider rules for products that manage their own Spaces: Sportius also lets a contributor rename a club.

## Acceptance Criteria

- **Rename:** when an owner or an admin renames a family, group or company Space, the Space and each member's brief of it have the new title.
- **Managers only:** a contributor, an ordinary member and an outsider get 403 and change nothing; a missing Space gives the same answer.
- **Refused Spaces:** a personal, legacy `private` or archived Space, and one with more than 400 members, is refused with 400 and changes nothing.
- **Title length:** 100 characters are accepted and 101 are refused, whatever the alphabet.
- **All or nothing:** when any read or write fails, neither the Space nor a brief has changed.
- **Same title:** saving the current title writes nothing, except a member's copy that differs from it.
- **Repeated create:** after a group Space is renamed, the create call with the original `requestID` and title is refused, and with the new title it returns the same Space. After a family Space created without a title is renamed, repeating that call still returns the person's active family Space, chosen as in [Space Archive](../space-archive/README.md) (point 6 there), which is the renamed one when it is their only one.
- **Sportius:** `UpdateSpaceTitle` still accepts a contributor.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
