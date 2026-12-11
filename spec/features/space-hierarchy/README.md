---
format: https://specscore.md/feature-specification
status: Draft
---

# Feature: Space hierarchy: multi-level nesting and upward read access

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy?op=request-change) |
**Status:** Draft
**Source Ideas:** —

## Summary

Spaces nest to several levels (Acme › Engineering › Backend), and a direct
member of a team gets read-only access to its ancestors, never to its children.

This feature specifies:

- explicit parent-type rules;
- child creation and linking in one transaction, which fixes the replay
  re-link bug;
- a child marker and an ancestor list, written by get-by-ID;
- inherited **upward** read access, where a direct member of a team reads its
  ancestors but never the reverse;
- status sync of member briefs for archived spaces.

It is the platform prerequisite for Sneat Work pricing. The Sneat Work pricing
decision, decision 0008 in sneat-co/sneat-specs, records it as the founder's
2026-12-11 ruling "Yes, prerequisite". Umbrella issue:
[sneat-co/backstage#898](https://github.com/sneat-co/backstage/issues/898).

## Problem

Today's hierarchy has four gaps.

- **Depth is capped at one.** `CreateChildSpace` rejects a parent that has a
  parent (`spaceus/facade4spaceus/create_child_space.go`, `checkChildSpaceParent`).
  Acme › Engineering › Backend cannot be built.
- **Creation is not atomic.**
  - Creating and linking a child takes two transactions, and a parent's type is
    never checked.
  - A replayed request ID can resolve to a space that was not created as this
    parent's child, such as an existing root team that already has children. It
    then links that space, creating depth 2 by the back door.
- **Children are found by a query.** No child list or count exists, so children
  are found only by a `parentSpaceID ==` query, and `DeleteSpace` runs that query
  inside a transaction (`refuseIfHasChildSpaces`). This breaks the get-by-ID rule
  for transactions.
- **Access is direct only.** A parent member lists child titles but cannot enter
  them, and a child member cannot read the parent. Member briefs copy only
  `modules` and `parentSpaceID` (`space_member_briefs.go`), so `brief.status`
  goes stale when a space is archived. Spaces above 400 members are not synced
  inline at all.

## Behavior

### Nesting

#### REQ: multi-level-nesting

`CreateChildSpace` MUST accept a parent that itself has a parent. The depth is
limited to a maximum: the root is depth 0, and the maximum depth of a child is
PROPOSED as 4 (OQ-1). For example, company › division › department › team ›
sub-team. A request beyond the maximum is refused with a validation error naming
the limit.

#### REQ: parent-type-rules

- **Allowed parents.** A child may be created under a parent whose canonical
  type is `company`, `club` or `team`, and whose status is `active`.
- **Refused parents.** `family`, `personal`, `group`, `spot`, `system` and
  `space`, and an archived, draft or deleted parent, are refused.
- **Child type.** A child is always of type `team`. A department is a `team`
  that has children (PROPOSED, OQ-2), and no `department` type is added.
- **Modules.** The child inherits the parent's `modules`, as today. This also
  carries a product marker, such as Sneat Work's, down the tree.

#### REQ: atomic-child-creation

Creating a child MUST happen in **one** transaction that:

- creates the child with its `parentSpaceID` and `ancestorSpaceIDs`;
- reads the parent by ID;
- re-checks the parent rules and the depth;
- appends the child to the parent's `childSpaceIDs`;
- writes the creator's membership and brief.

A replayed request ID that resolves to an existing space:

- returns that space unchanged when its `parentSpaceID` is this parent (an
  idempotent replay);
- is refused with `requestID already used` in every other case, including a
  root space or a space under another parent. A request never links a space
  that it did not create as a child of this parent.

#### REQ: no-re-parenting

Moving a space to another parent, or making a child a root, stays refused, as
today. Because of this, `ancestorSpaceIDs` never changes after creation. Moving
and merging spaces are out of scope (OQ-5).

### Markers

#### REQ: ancestor-list

Every child space's record and every member's brief of it carry
`ancestorSpaceIDs`, the IDs from the root down to the parent. It is computed at
creation from the parent, read by ID: the parent's `ancestorSpaceIDs` plus the
parent's ID. A root space has none.

#### REQ: child-marker

A parent's record carries `childSpaceIDs`, its direct children:

- **Written by** `REQ atomic-child-creation`, and by deleting a child, which
  reads the parent by ID and removes the child from the list in the same
  transaction.
- **DeleteSpace** MUST refuse a space whose `childSpaceIDs` is non-empty. It
  MUST NOT run the `parentSpaceID ==` query inside a transaction. The query may
  remain in non-transactional listings.
- **Size.** The number of direct children per parent is limited, PROPOSED to
  1,000 (OQ-3). A creation beyond that is refused.

### Access

#### REQ: upward-read-access

A direct member of a space has **read-only** access to all of its ancestors.
Founder ruling, 2026-12-11: "I think 'A. Upwards only'".

- **What is readable:** the ancestor's space record and its module records.
  Each module keeps the private paths it already denies. Whether contact details
  of the ancestor's members are readable is OQ-4.
- **What stays denied:** writes and admin actions in an ancestor still need
  direct membership there.
- **How it resolves:** through `users/{uid}.inheritedSpaceIDs`, the union of
  `ancestorSpaceIDs` over the user's direct spaces, minus their direct spaces.
  - Firestore rules add `isInheritedReader(space)`, which checks that the space
    is in `get(users/{uid}).inheritedSpaceIDs`. It runs after the existing
    direct-member checks, so a direct member's read costs nothing extra.
  - Go read paths accept an inherited reader for reads only: `GetSpace`, and
    backend-only module reads such as meetingus.

#### REQ: no-downward-access

Membership of a parent never grants any access to a child. The existing
`list_child_spaces` title and type listing for parent members stays as it is.

#### REQ: inherited-readers-maintained-in-dbo

`inheritedSpaceIDs` MUST be recomputed inside the `UserDbo` methods that add or
remove a space brief: `SetSpaceBrief` and a new `RemoveSpaceBrief`. Because the
recomputation lives in those methods, no grant or removal path can forget it.

Two call sites write `spaces` and `spaceIDs` directly today and MUST move to
`RemoveSpaceBrief`:

- contactus `facade4contactus/remove_member.go`
  (`updateUserRecordOnSpaceMemberRemoved`);
- core `spaceus/facade4spaceus/delete_space.go` (user updates).

A guard test fails on any non-test write of the `spaces` or `spaceIDs` field
outside `dbo4userus`.

### Status

#### REQ: brief-status-sync

The member-brief sync MUST copy `status` and `ancestorSpaceIDs` as well as
`modules` and `parentSpaceID`. `TransitionRootSpaceStatus` (archive and
restore) MUST run that sync in the transition's transaction. For a space whose
member count exceeds the inline limit (400), the sync MUST be completed by
delayed Cloud Tasks over batches of at most 400 members. This replaces relying
on an unspecified backfill, and no polling or scheduled job is added.

#### REQ: archive-with-children

Archiving a space whose `childSpaceIDs` is non-empty is PROPOSED to be refused
until its children are archived (OQ-6). An archived space's children keep their
own status.

### Membership grant paths (re-verified 2026-12-11)

Verified fleet-wide by `git grep` at each clone's `origin/HEAD` across every
clone under `~/projects`. Every path that grants **direct space membership**
writes `spaces/{S}.userIDs` and calls `UserDbo.SetSpaceBrief`. That makes
`SetSpaceBrief` the place where `REQ inherited-readers-maintained-in-dbo`
reaches all of them.

| Path | Code |
|---|---|
| Create, register and create-child space | core `spaceus/facade4spaceus/create_space.go:319`; reached from `RegisterSpace`, `CreateChildSpace`, `auth/authority/space_journey.go` and ovdb `demo4ovdb/space_creator.go` |
| Personal invite claim (including "invite link for member", the DataTug `AllowGate` claim and the debtus bot claim) | core `invitus/facade4invitus/claim_personal_invite.go:594` (`userIDs`) and `:668` (brief) |
| EnsureSpaceMember | contactus `facade4contactus/ensure_space_member.go:149-175`; wired by sneat-go `pkg/modules/sportius/core_port.go` **and `pkg/modules/sso/membership.go` (SSO membership)** |
| ProvisionPrivateRoleSpace (group spaces) | contactus `contactusext/private_role_space.go:162-165` |

These hits are **not** space grants:

- **Derived contactus module `userIDs` indexes:**
  - `contactusext/invitus_contributor.go:104` (inside the invite claim);
  - `contactusext/spaceus_contributor.go:35` (inside create);
  - `dal4contactus/authority_events.go:111` (repair for an existing member).
- **Other records' own `userIDs`:**
  - listus `listitem_create.go:143` (a list);
  - calendarius `show_*_roles.go` (a happening);
  - logistus `set_logist_space_settings.go:153` (copies the space's `userIDs`
    onto its module record).
- **Test support:** datatug `testsupport4datatug`, sneat-go `walletwiringtest`.

Not found:

- **mergeus:** no write of `userIDs`, `spaces` or `spaceIDs` at `origin/HEAD`,
  so account merge does not move memberships.
- **join_space:** absent from `origin/HEAD`. It exists only in the stale
  `sneat-core-modules-wt-yardius` clone, commented out.

### Not doing: an admission port

An admission port was planned, as one policy hook at the membership-grant choke
point. It is **not specified**. The founder's ruling of 2026-12-11 made joining
unbillable and unlimited: "simply joining space is not collaboration … Unbillable:
Join/leave". Sneat Work pricing is enforced at billable writes instead (sneat-specs
`sneat-work-plans` REQ billable-gate-server-side). No caller needs an admission
policy today. If one does, the grant-path table above lists where it must
apply.

## Storage layout

**PROPOSAL, not approved.** Every field below needs the founder's approval
(backstage rule `storage-layout-needs-human-approval`) before it is built. So
does the one-off backfill of existing child spaces: today these are Sneat Club
squads at depth 1.

**Reuse considered.** `parentSpaceID` already exists on both the space and the
brief and is kept. `SpaceBrief` is embedded in the user brief, so a field added
to `SpaceBrief` reaches the brief with no new record. No new collection or
document is added.

| Field | On | Example | Written by | Size bound |
|---|---|---|---|---|
| `ancestorSpaceIDs` | `spaces/{S}` (in `SpaceBrief`, so also on `users/{uid}.spaces.{S}`) | `["s_acme", "s_eng"]` | atomic child creation; brief sync | ≤ max depth (4) |
| `childSpaceIDs` | `spaces/{P}` | `["s_backend", "s_frontend"]` | atomic child creation; child deletion | ≤ 1,000 per parent (OQ-3) |
| `inheritedSpaceIDs` | `users/{uid}` | `["s_acme", "s_eng"]` | `UserDbo.SetSpaceBrief` / `RemoveSpaceBrief` | the user's ancestors; tens |
| `status` | `users/{uid}.spaces.{S}` (exists, now synced) | `"archived"` | brief sync | — |

**Reads and writes:**

- **Create a child:** 1 parent read, which the second transaction already does
  today, and 1 extra parent write. One transaction instead of two.
- **Delete a space:** the in-transaction query is gone; deleting a child adds 1
  parent read and 1 parent write.
- **A client reads an ancestor space or its module records:** 1 extra rules
  `get` of `users/{uid}`, billed as a read. A direct member's read costs no
  extra.
- **Archive or restore:** 1 user write per member, inline up to 400 members,
  then in Cloud Task batches of 400.

**Large case.** A company with 1,000 teams has a `childSpaceIDs` of about 25 KB.
It is written only when a team is created or deleted, so there is no
concurrent-writer list. A user in 200 spaces under 20 organisations has 20 to 60
`inheritedSpaceIDs`.

**Approved by:** pending

## Acceptance Criteria

### AC: three-level-tree (verifies REQ:multi-level-nesting)

**Scenario:** company › department › team
**Given** a company space Acme and a member of Acme
**When** they create Engineering under Acme and then Backend under Engineering
**Then** both succeed, and Backend has `parentSpaceID` = Engineering and `ancestorSpaceIDs` = [Acme, Engineering]

### AC: depth-limit (verifies REQ:multi-level-nesting)

**Scenario:** too deep
**Given** a chain at the maximum depth
**When** a member creates a child under its deepest space
**Then** the request is refused with a validation error naming the depth limit

### AC: parent-type-refused (verifies REQ:parent-type-rules)

**Scenario:** a family cannot have sub-teams
**Given** a family space and a member of it
**When** the member requests a child space under it
**Then** the request is refused, and no space is created

### AC: archived-parent-refused (verifies REQ:parent-type-rules)

**Scenario:** an archived parent
**Given** an archived company space
**When** a member requests a child under it
**Then** the request is refused

### AC: create-and-link-atomic (verifies REQ:atomic-child-creation)

**Scenario:** one transaction
**Given** a parent space
**When** child creation fails after the child record is prepared
**Then** no child space, no brief and no `childSpaceIDs` entry exist

### AC: replay-returns-same-child (verifies REQ:atomic-child-creation)

**Scenario:** an idempotent replay
**Given** a child was created under Acme with request ID r1
**When** the same request with r1 is replayed
**Then** the same child is returned, and nothing changes

### AC: replay-never-links-foreign-space (verifies REQ:atomic-child-creation)

**Scenario:** the replay re-link bug
**Given** request ID r2 was used to create the root team T, which has its own child
**When** a child-creation request under Acme carries r2
**Then** it is refused with `requestID already used`, T keeps no parent, and Acme's `childSpaceIDs` is unchanged

### AC: delete-uses-marker (verifies REQ:child-marker)

**Scenario:** DeleteSpace without a query
**Given** a space with one child in `childSpaceIDs`
**When** its owner deletes it
**Then** deletion is refused for having children, and no query runs inside the transaction

### AC: deleting-child-updates-parent (verifies REQ:child-marker)

**Scenario:** deleting a child
**Given** Backend under Engineering
**When** Backend is deleted
**Then** Engineering's `childSpaceIDs` no longer contains Backend, in the same transaction

### AC: child-member-reads-ancestors (verifies REQ:upward-read-access)

**Scenario:** reading upward
**Given** Ana is a direct member of Backend only, under Engineering under Acme
**When** her client reads the Acme and Engineering space records and their module records from Firestore
**Then** the reads succeed, and her `inheritedSpaceIDs` is [Acme, Engineering]

### AC: inherited-reader-cannot-write (verifies REQ:upward-read-access)

**Scenario:** upward access is read-only
**Given** Ana is an inherited reader of Acme
**When** she calls any write endpoint for Acme
**Then** it is refused as for a non-member

### AC: parent-member-cannot-enter-child (verifies REQ:no-downward-access)

**Scenario:** no downward access
**Given** Bob is a direct member of Acme only
**When** his client reads Backend's space record or module records
**Then** the reads are denied, and Bob sees Backend only in the child-title listing

### AC: leaving-drops-inherited (verifies REQ:inherited-readers-maintained-in-dbo)

**Scenario:** removal updates inherited readers
**Given** Ana's only membership under Acme is Backend
**When** she leaves Backend, or Backend is deleted
**Then** Acme and Engineering are removed from her `inheritedSpaceIDs` in the same transaction, and her reads of Acme are denied

### AC: no-direct-brief-writes (verifies REQ:inherited-readers-maintained-in-dbo)

**Scenario:** the guard
**Given** the repositories that write user records
**When** the guard test runs
**Then** it finds no non-test write of the `spaces` or `spaceIDs` field outside `dbo4userus`

### AC: archive-syncs-brief-status (verifies REQ:brief-status-sync)

**Scenario:** archive
**Given** a space with 3 members
**When** it is archived
**Then** each member's brief shows `status: archived` after the transaction

### AC: large-space-archive-syncs-in-batches (verifies REQ:brief-status-sync)

**Scenario:** more than 400 members
**Given** a space with 1,000 members
**When** it is archived
**Then** 400 briefs are synced inline and the rest by delayed Cloud Tasks in batches of at most 400, with no scheduled job

### AC: archive-with-children-refused (verifies REQ:archive-with-children)

**Scenario:** archiving a parent
**Given** Engineering has an active child
**When** its owner archives Engineering
**Then** the request is refused, naming the active child

## Rehearse Integration

These ACs are Go-level behaviours against spaceus and contactus, plus Firestore
rules tests in sneat-firebase for `child-member-reads-ancestors` and
`parent-member-cannot-enter-child`. Rehearse stubs are deferred to plan time.
`specscore rehearse new` v0.65.6 reads an AC heading's "(verifies …)" suffix as
part of the AC ID, so it cannot scaffold a stub for these headings yet.

## Open Questions

- **OQ-1.** Maximum depth. Recommendation: 4 levels below the root.
- **OQ-2.** A `department` space type. Recommendation: none; a department is a
  `team` with children.
- **OQ-3.** Maximum direct children per parent. Recommendation: 1,000, which
  keeps `childSpaceIDs` under about 25 KB.
- **OQ-4.** Can an inherited reader see the ancestor's member contact details?
  Recommendation: member names and roles only, never contact channels. Needs a
  contactus read rule.
- **OQ-5.** Moving and merging spaces. Recommendation: out of scope. If added,
  recompute `ancestorSpaceIDs` for the moved subtree and its members'
  `inheritedSpaceIDs` in Cloud Task batches.
- **OQ-6.** Archiving a parent with active children. Recommendation: refuse
  until the children are archived.
- **OQ-7.** The backfill of existing depth-1 child spaces (Sneat Club squads).
  Recommendation: a one-off operator command that writes `ancestorSpaceIDs`,
  `childSpaceIDs` and `inheritedSpaceIDs`. It needs founder approval of the
  layout first.

---
*This document follows the https://specscore.md/feature-specification*
