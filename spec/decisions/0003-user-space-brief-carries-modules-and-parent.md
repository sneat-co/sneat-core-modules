---
format: https://specscore.md/decision-specification
status: Approved
---

# Decision: A member's space brief carries the space's modules and parent

**Status:** Approved
**Date:** 2026-12-10
**Owner:** alex
**Tags:** spaces,users,firestore,storage-layout
**Source Idea:** —
**Supersedes:** —
**Superseded By:** —
**Scope:** The brief of a space held on each member's user record, `users/{uid}.spaces.{spaceID}` (`dbo4userus.UserSpaceBrief`, which embeds `dbo4spaceus.SpaceBrief`).
**Related:** `spaceus/facade4spaceus/space_member_briefs.go`, `spaceus/facade4spaceus/backfill_member_space_briefs.go`, `sneat-co/sneat-work` `apps/work-app/src/app/home/work-spaces.ts`.
**Implementation:** Implemented on branch `space-brief-modules-sync` (2026-12-10).

## Context

Apps list a user's spaces from the user record alone — one Firestore read.
The Sneat.work home groups them as companies and teams, shows which product a
company was registered for (a GameTable venue, a Schoolus school), names a
team's parent company, and hides Sneat Club squads.

What it needs lives on the space record: `modules` (the extension ids that
registered or enabled the space, decision 0006 in `sneat-specs`) and
`parentSpaceID` (set on a team created inside an organisation). The brief
type already has both fields, but they were only filled when a member joined
by invite. A creator's brief is written by `CreateSpace` before
`RegisterSpace`, `CreateChildSpace` or a capability reservation sets them, so
creators never saw them.

## Decision

Every member's brief of a space carries the space's `modules` and
`parentSpaceID`, kept in step whenever they change:

- `RegisterSpace` — after the product's marker is added;
- `CreateChildSpace` — after the parent and the inherited modules are set;
- a capability reservation that adds a new marker.

Each path reads the members' user records before the transaction's first
write and updates only briefs that exist and differ (a field-path write to a
missing brief would create a partial brief that fails validation).
`BackfillMemberSpaceBriefs` brings existing spaces in step once: dry run by
default, one transaction per space, and safe to re-run.

Example, after the change:

```json
users/u1.spaces.cafe = {
  "title": "Board Game Cafe", "type": "company", "status": "active",
  "modules": ["gametable"],
  "userContactID": "c1", "roles": ["owner"]
}
users/u1.spaces.devs = {
  "title": "Developers", "type": "team", "parentSpaceID": "acme", ...
}
```

Reads and writes: listing spaces stays one read (the user record). A change
to a space's modules or parent costs one read and at most one write per
member. These changes are rare (registering a product, creating a team,
enabling a capability). Large spaces grow the transaction: a space with
several thousand members should move this fan-out to a delayed task before
it gets there.

## Approval

Founder, 2026-12-10, in answer to "Approve copying each space's `modules`
and `parentSpaceID` onto every member's `users/{uid}.spaces.{spaceID}`
entry?": **"1. yes"**.

## Rationale

The home of every Sneat app reads the user record already; putting the two
fields on the brief keeps that page at one read. Watching each space record
instead would cost one read per space on every visit.

## Declined Alternatives

### Read each space record on the home page

Rejected by the founder: listing spaces must be one Firestore read.

### Write the fields only for the acting user

Leaves other members' briefs stale when a capability marker is added later.

### Blind field-path writes without reading members

Would create a partial brief on any member whose record lacks the space,
breaking that record's validation.

## Consequences at Decision Time

- Apps can show product badges and team parents without extra reads.
- Every member's user record is written when a space's modules or parent
  change; the transaction grows with the member count.
- Briefs copied at invite time already matched; this makes creators match too.

## Observed Consequences

None yet.

**2026-12-10, independent review before landing (Gemini Carbon).** The
layout is unchanged; the implementation was refined:

- **Correction to "Reads and writes" above:** Firestore allows 500 writes per
  transaction, not "several thousand". A space with more than 400 members is
  not synced inline (the change itself still succeeds and a warning is
  logged); the backfill syncs it in transactions of 400 members. Until a
  delayed task does that fan-out, such spaces keep stale badges until the
  backfill runs again.
- Also kept in step: an in-transaction capability activation
  (`Plan*CapabilityActivationInTransaction`, then `Apply`) that adds a marker,
  and the brief's `countryID` (already on the brief). An extension activating
  a capability in its own transaction must not write the members' user
  records itself in that transaction.
- Member IDs are de-duplicated and a user record already read in the
  transaction (the acting user) is reused: Firestore allows one write per
  document per transaction.
- The backfill is a dry run unless called with `Apply`, scans spaces a page at
  a time, and skips spaces with an invalid ID or deleted since the scan.

**2026-12-10, second independent review (Gemini Carbon).** The layout is
unchanged; the implementation was refined:

- **`countryID` is no longer synced** (this supersedes the `countryID` part of
  the entry above). `SetUserCountry` sets a member's personal and family
  briefs' `countryID` without updating the space record, so copying the
  space's country would overwrite a known country with `--` or an empty one.
  Only `modules` and `parentSpaceID` are synced.
- The backfill can resume (`StartAfter`, with `LastSpaceID` reported) and
  isolates failures: a space that fails to sync is recorded in `FailedSpaces`
  and the run continues; a failed page read ends the run with the result so
  far. Its scan decodes only `modules`, `parentSpaceID` and `userIDs`, so an
  unrelated legacy field cannot fail it, and spaces with no members are
  skipped without a transaction. Its cursor guard refuses a repeated page end
  rather than assuming Go string order, which Datastore-style `__id<n>__`
  document IDs break. A large space is chunked by the set of members already
  synced, re-read in each transaction, so a member leaving between chunks
  cannot make another be skipped.
- Malformed member IDs (blank, `.`, `..`, containing `/`, `\` or control
  characters) are skipped with a warning.
- `CreateChildSpace` reads the parent again in the linking transaction. It
  re-checks that the parent exists, has no parent of its own and still lists
  the caller, and then copies the parent's modules from that read, not from
  the one taken before `CreateSpace`.

**2026-12-10, fix-round review (Gemini Neon).** Three edge cases closed:

- A cancelled or expired backfill run stops at once and returns the context
  error. `LastSpaceID` is then the last space fully handled, so resuming from
  it re-syncs the interrupted space rather than skipping the rest of its page,
  and an interruption is never recorded as a failed space.
- `CreateChildSpace` refuses a request ID that resolves to the parent space
  itself, so a space can never become its own parent.
- Replaying `CreateChildSpace` for a child already linked to that parent
  changes nothing: modules the parent gained since are not copied onto it.

**2026-12-10, final-gate review (Gemini Carbon).** The backfill checks for
cancellation before every space and every chunk, so `LastSpaceID` never moves
past a space after the run was cancelled. Its scan decodes `modules`,
`parentSpaceID` and `userIDs` untyped: a legacy value of the wrong type fails
only its own space (recorded in `FailedSpaces`), not the whole page.
Two issues it raised exist on `main` already and are left to their own change:
`UpdateSpaceTitle` writes every member's brief in one transaction (over the
500-write limit for spaces of 500 or more members), and `CreateChildSpace`
does not refuse to link a space that already has child spaces.

## Affected Features

- `sneat-co/sneat-work` work-app home (companies and teams, product badges).
