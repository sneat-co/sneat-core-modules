---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Room codes

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

An online room has one Invitus invite with a short code. People type it, scan it or open it as a link.

## Problem

On 31 December 2026 the owner asked Hextlers to use Invitus for its room invitations, with a code short enough for a child to type, and approved the stored record. Existing mass invites have long or guessable IDs and need a PIN.

## Behavior

### Record

The invite is an ordinary mass invite at `ext/invitus/invites/{code}` with `targetType` `hextlers_room`, `targetIDs` `[gameID]`, `product` `hextlers`, a limit and an expiry, and no PIN. The code has 6 characters from `2-9` and `B-Z` without vowels and L. `acceptedCount` follows the seats of the room. The invite never names the people who joined. A room code with any other field is invalid.

### Ownership

Only `roomcode4invitus` creates, finds, accepts and revokes a room code, in process, for the product that owns the room. There is no HTTP route. A repeated creation returns the stored invite and never revives a revoked one. When two requests write the same code at once, the second gets the same invite or learns that the code is taken. The product limits wrong guesses.

The room asks `Accept` before it gives a seat. In one transaction it checks that the code is pending, not expired and not over its limit, and raises the count. A code that the host has revoked therefore admits nobody. The room decides about its seats, because two people can join at the same moment.

### No other way to ask

A code is short, so nothing else may confirm that one exists. Join info, reading an invite by ID, claiming it, setting its status and revoking it for a Space answer exactly as for a missing invite, with the same text and an equally empty record. Lists leave room codes out. A product that loads invites itself by an ID it was given reads through `facade4invitus.GetPersonalInviteByID`, or calls `facade4invitus.HideRoomCode` after the read and gives one fixed answer. A deployed service must contain this rule before a product hands out codes.

## Acceptance Criteria

### AC: life-of-a-code

**Given** a room, **when** its product creates a code, repeats the request, accepts people, and revokes the code, **then** one invite is stored, the count never falls or passes the limit, and the revoked or expired code is unknown and accepts nobody from then on, also when both happen at the same moment. A code of another room, host, limit or expiry is never taken over.

### AC: generic-doors

**Given** an existing room code and a code that does not exist, **when** somebody asks for each of them through every Invitus function and route, **then** both answers are the same in text, status and record, and nothing changes. A new function or route fails the test until somebody adds it there.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
