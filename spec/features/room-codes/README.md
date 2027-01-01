---
format: https://specscore.org/feature-specification
status: Implementing
---

# Feature: Room codes

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/room-codes?op=request-change) |
**Status:** Implementing
**Source Ideas:** —

## Summary

Each player who invites people to an online room has an Invitus invite with a short code. People type it, scan it or open it as a link, and the invite counts who came.

## Problem

On 31 December 2026 the owner asked Hextlers to use Invitus for its room invitations, with a code short enough for a child to type, and approved the stored record. Existing mass invites have long or guessable IDs and need a PIN.

On 1 January 2027 the owner added:

- "Get rid of custom invite codes and use invitus 100%": Invitus makes the code.
- "any joined authorised player can issue an invite and it's linked to user so we can track who invited and conversions": one code for each inviter, not one for the room.
- "Make sure the code is relatively short (under 10 for sure)".
- The existing fields hold the numbers: `limit` and `acceptedCount`. There is no new field.

## Behavior

### Record

The invite is an ordinary mass invite at `ext/invitus/invites/{code}` with `targetType` `hextlers_room`, `targetIDs` `[gameID]`, `product` `hextlers`, a limit and an expiry, and no PIN. `fromUserID` is the player who invites. The code has 6 random characters from `2-9` and `B-Z` without vowels and L, and never comes from the game ID. `limit` bounds the people who join with this code, and `acceptedCount` is their number. The invite never names the people who joined. A room code with any other field is invalid.

### Ownership

Only `roomcode4invitus` makes, reads, accepts and ends a room code, in process, for the product that owns the room. There is no HTTP route. The product checks that the inviter is signed in and in the room, and limits wrong guesses.

- **Open** returns the inviter's code. A code is good until it ends or expires, so a full one comes back too, marked as full. Open makes a code in three cases only:
  - The player never had one in this room.
  - The player replaces a good code. That one ends and the next is made in one transaction.
  - The player shares again and names the code that has ended or expired. It must still be their newest one, and no other may be good. It ends in the same transaction, because the clock of this server can be behind the one that called it expired.

  Otherwise the answer is the good code. If there is none, Open says that sharing has ended, and names the player's newest code. So a repeat, a lost answer and two tabs at the same moment give one code, and no late repeat shares the room again after the player ended that. Nobody can end or restart another player's code. Open checks the requested expiry only when it stores a code, so a repeat after that time still learns that sharing has ended. A code that expires while Open works is answered in the same way. A player has at most 20 codes for a room, and a room 100.
- **Look** says whether a code works, is full, has ended or has expired, and names the room in each case. The room asks it before it gives a seat, so an ended or expired code admits nobody. The room lets ending a code and a join wait for each other. The state is for the product and the inviter. A visitor gets one answer for every code that does not work.
- **Joined** is told after the room has stored the seat, with the number of people who have one through this code. The count goes up to that number, never down and never over the limit. Counting decides no join: when it fails, the person keeps the seat and the room tells the number again. News of a code that has ended, expired or is full still counts.
- **The room decides about its seats**, because all its codes lead to the same ones. The limit of a code is no promise of a seat. The room gives the same answer for a full room and a full code.
- **End** ends all codes of one player or of everybody, also the expired ones, for example when the game starts.
- **List** gives the codes of a room, or of one player in it, with both numbers. The product shows a player only their own.

`Create`, `Find`, `Accept` and `Revoke` stay for one version, unchanged, for the product that still calls them. A room of that product has one code for everybody, and its number goes on with `Joined`.

### Short codes

A code that people see or type has at most 9 characters (`dbo4invitus.MaxVisibleCodeLength`). Every new invite type of this kind uses these codes, never the 35 characters of `NewMassInviteID`, which remain for the products that had them before.

### No other way to ask

A code is short, so nothing else may confirm that one exists. Join info, reading an invite by ID, claiming it, setting its status and revoking it for a Space answer exactly as for a missing invite, with the same text and an equally empty record. Lists leave room codes out. A product that loads invites itself by an ID it was given reads through `facade4invitus.GetPersonalInviteByID`, or calls `facade4invitus.HideRoomCode` after the read and gives one fixed answer. A deployed service must contain this rule before a product hands out codes.

## Acceptance Criteria

### AC: life-of-a-code

**Given** a room with several inviters, **when** its product asks for their codes, repeats the requests also at the same moment, gives seats and tells their number also twice, late or in the wrong order, replaces one code and ends another, **then** each inviter has one working code, each count is the number of people who joined with that code and never falls or passes the limit, and an ended or expired code accepts nobody from then on. A player cannot end the code of another one. **When** a player has ended sharing and any earlier request comes again, **then** no code is made until the player shares again on purpose, and repeating that wish makes one code.

### AC: generic-doors

**Given** an existing room code and a code that does not exist, **when** somebody asks for each of them through every Invitus function and route, **then** both answers are the same in text, status and record, and nothing changes. A new function or route fails the test until somebody adds it there.

### Known limit

A wish to share again can arrive late, after the player has ended sharing once more. If the product says that the player saw the named code as expired, Open makes no code after that end. If the player saw it as ended, or the product does not say what they saw, Open cannot tell the late wish from a new one and makes a code. The next end closes it.

## Open Questions

None at this time.

---
*This document follows the https://specscore.org/feature-specification*
