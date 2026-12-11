---
format: https://specscore.md/feature-specification
status: Draft
---

# Feature: Space hierarchy and admission: nesting, upward membership and the admission port

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=request-change) |
**Status:** Draft
**Source Ideas:** —

## Summary

Spaces nest to several levels (Acme › Engineering › Backend). A direct member
of a team is automatically an inherited member of its ancestors, never of its
children. Every grant of direct membership passes one admission port, inside
its transaction, where a product can refuse it.

This feature specifies:

- explicit parent-type rules;
- child creation and linking in one transaction, which fixes the replay
  re-link bug;
- a child marker and an ancestor list, written by get-by-ID;
- upward membership propagation, derived rather than copied into ancestors;
- status sync of member briefs for archived spaces;
- the admission port, with a removal hook.

It is the platform prerequisite for Sneat Work pricing: sneat-co/sneat-specs
decision 0008 and feature `sneat-work-plans`. In the founder's words of
2026-12-11:

- on nesting: "Yes, prerequisite";
- on access: "I think 'A. Upwards only'";
- on counting: "If user added to backend and automatically propagated upwards
  the parent spaces does not count."

Umbrella: [sneat-co/backstage#898](https://github.com/sneat-co/backstage/issues/898).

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
  them, and a child member has no access to the parent.
- **No single grant choke point.** Four production paths in two repositories
  grant direct membership, each writing `userIDs` and the user's brief itself.
  A product therefore cannot apply a membership limit to all of them. Member briefs copy only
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

### Upward membership

#### REQ: upward-membership

A direct member of a space is automatically an **inherited member** of every
ancestor.

- **Rights.** An inherited member satisfies every "is a member" check for
  reading the ancestor's space record and module records (R5). PROPOSED (OQ-8):
  also for member-level module writes there, such as adding a retro item at
  company level.
  Inherited membership never grants admin actions: rename, invite, settings,
  roles, archive and delete need direct membership with the role (PROPOSED,
  OQ-8).
- **Derived, never stored on the ancestor.** Inherited membership is never
  written into the ancestor's `userIDs` or contacts. A company with thousands of
  inherited members keeps a small record.
- **How it resolves.** Through `users/{uid}.inheritedSpaceIDs`, the union of
  `ancestorSpaceIDs` over the user's direct spaces, minus the direct spaces:
  - **Firestore rules** add `isInheritedMember(space)`, which checks that the
    space is in `get(users/{uid}).inheritedSpaceIDs`. It runs after the
    existing direct-member checks, so a direct member's read costs nothing
    extra.
  - **Go membership checks** (`GetSpace`, the `dal4spaceus` space and module
    workers, and backend-only module reads such as meetingus) accept the user
    when the space is in their user record's `inheritedSpaceIDs`. The user
    record is read only when the user is not in `userIDs`.
- **Listing.** How an ancestor lists its inherited members (for example "312
  members through teams") is OQ-4.

#### REQ: no-downward-access

Membership of a parent never grants any access to a child. The existing
`list_child_spaces` title and type listing for parent members stays as it is.

#### REQ: inherited-members-maintained-in-dbo

`inheritedSpaceIDs` MUST be recomputed inside the `UserDbo` methods that add or
remove a space brief: `SetSpaceBrief` and a new `RemoveSpaceBrief`. Two call
sites write `spaces` and `spaceIDs` directly today and MUST move to
`RemoveSpaceBrief`:

- contactus `facade4contactus/remove_member.go`
  (`updateUserRecordOnSpaceMemberRemoved`);
- core `spaceus/facade4spaceus/delete_space.go`.

A guard test fails on any non-test write of the `spaces` or `spaceIDs` field
outside `dbo4userus`.

### Admission

#### REQ: admission-port

Every grant of direct membership MUST go through one spaceus function,
`GrantDirectMembership`. Inside the caller's transaction it:

1. calls the registered `AdmissionPolicy.Admit` with:
   - the user's record (with briefs);
   - the space's record (type, modules, `ancestorSpaceIDs`);
   - the grant path (`create`, `invite_claim`, `ensure_member`, `sso`,
     `private_role`);
   - the roles;
2. stops if the policy refuses. It returns a typed `ErrAdmissionRefused{Code}`,
   mapped to HTTP 403 with the code, and the whole transaction writes nothing;
3. otherwise applies the space's `userIDs`, the user's brief through
   `SetSpaceBrief`, and any record updates the policy returned (for example a
   product's member counters).

The policy is supplied by the product, through sneat-go wiring only (backstage
rule `sneat-go-wire-and-configure-only`). With no product policy registered,
every grant is admitted. The policy reads only records already read by the
grant, plus any it reads by ID. It never queries.

#### REQ: all-grant-paths-use-the-port

The four production grant paths in § Membership grant paths (and every caller of them)
MUST call `GrantDirectMembership` and
nothing else to grant membership. Two of them are in sneat-co/contactus, a
dependency of this feature outside this repository.

A guard test fails on any non-test call to the space's `AddUserID` or to
`UserDbo.SetSpaceBrief` outside `GrantDirectMembership` and the brief sync. A
derived module `userIDs` index (contactus) is not a grant and stays as it is.

#### REQ: refused-invite-stays-open

When `Admit` refuses an invitation claim, the claim's transaction writes
nothing. The invitation is neither consumed nor marked, and the user can claim
it again later, for example after upgrading.

#### REQ: removal-hook

Every removal of direct membership calls `AdmissionPolicy.Removed` in its
transaction, which can return record updates. This covers leaving, removal by
an admin, and deletion of a space. The hook never refuses. Leaving stays
governed only by the existing last-member rule.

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
clone under `~/projects`, including function-value wiring. Every path that
grants **direct space membership** writes `spaces/{S}.userIDs` and calls
`UserDbo.SetSpaceBrief`. These are the paths REQ all-grant-paths-use-the-port
moves onto the admission port.

| Path | Code |
|---|---|
| Create, register and create-child space | core `spaceus/facade4spaceus/create_space.go:319`; reached from `RegisterSpace`, `CreateChildSpace`, `auth/authority/space_journey.go` and ovdb `demo4ovdb/space_creator.go` |
| Personal invite claim (including "invite link for member", the DataTug `AllowGate` claim and project invites `host4datatug/project_invites.go`, sneat-go `pkg/modules/sportius/invitations.go`, and the debtus bot claim `debtusdal/invite_dal.go`) | core `invitus/facade4invitus/claim_personal_invite.go:594` (`userIDs`) and `:668` (brief) |
| EnsureSpaceMember | contactus `facade4contactus/ensure_space_member.go:149-175`; wired by sneat-go `pkg/modules/sportius/core_port.go` **and `pkg/modules/sso/membership.go` (SSO membership)** |
| ProvisionPrivateRoleSpace (group spaces) | contactus `contactusext/private_role_space.go:162-165`; called by sneat-go `pkg/modules/qnastageoperator/command.go` |

Space `userIDs` are written in exactly three places at `origin/HEAD`: the
`UserIDs: []string{creator}` literal in `create_space.go:168-169`, and
`AddUserID` in the invite claim and in EnsureSpaceMember. The only other write
is the removal in contactus `remove_member.go:202`. The guard test in REQ
all-grant-paths-use-the-port therefore covers three things: `AddUserID` calls,
`UserIDs` assignments or literals on `dbo4spaceus.SpaceDbo`, and
`UserDbo.SetSpaceBrief` calls, everywhere outside `GrantDirectMembership`, the
removal function and the brief sync.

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

- **mergeus:** the merge facade writes no `userIDs`, `spaces` or `spaceIDs`, and
  no `MergeRekeyer` is registered by any repository at `origin/HEAD` (a
  fleet-wide search for `RegisterMergeRekeyer`). Account merge does not move
  memberships today. A future rekeyer that moves memberships MUST grant through
  `GrantDirectMembership`, or a merge would bypass a product's limit.
- **join_space:** absent from `origin/HEAD`. It exists only in the stale
  `sneat-core-modules-wt-yardius` clone, commented out.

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
- **An inherited member reads an ancestor space or its module records:** 1
  extra rules `get` of `users/{uid}`, billed as a read. A direct member's read
  costs no extra.
- **An inherited member's write in an ancestor:** 1 extra get-by-ID of
  `users/{uid}` in the transaction.
- **A grant:** no extra reads from the port itself; the product policy states
  its own.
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

### AC: child-member-is-ancestor-member (verifies REQ:upward-membership)

**Scenario:** upward membership
**Given** Ana is a direct member of Backend only, under Engineering under Acme
**When** her client reads the Acme and Engineering space and module records, and (PROPOSED, OQ-8) she adds a retro item at Acme level
**Then** the reads succeed, the write succeeds if OQ-8 is accepted, her `inheritedSpaceIDs` is [Acme, Engineering], and Acme's `userIDs` does not contain her

### AC: inherited-member-cannot-administer (verifies REQ:upward-membership)

**Scenario:** no admin through inheritance
**Given** Ana is an inherited member of Acme
**When** she tries to rename Acme, invite to it, or change its settings
**Then** each request is refused as for a non-member

### AC: parent-member-cannot-enter-child (verifies REQ:no-downward-access)

**Scenario:** no downward access
**Given** Bob is a direct member of Acme only
**When** his client reads Backend's space record or module records
**Then** the reads are denied, and Bob sees Backend only in the child-title listing

### AC: leaving-drops-inherited (verifies REQ:inherited-members-maintained-in-dbo)

**Scenario:** removal updates inherited membership
**Given** Ana's only membership under Acme is Backend
**When** she leaves Backend, or Backend is deleted
**Then** Acme and Engineering are removed from her `inheritedSpaceIDs` in the same transaction, and her access to Acme ends

### AC: no-direct-brief-writes (verifies REQ:inherited-members-maintained-in-dbo)

**Scenario:** the guard
**Given** the repositories that write user records
**When** the guard test runs
**Then** it finds no non-test write of the `spaces` or `spaceIDs` field outside `dbo4userus`

### AC: policy-refuses-grant (verifies REQ:admission-port)

**Scenario:** a product refuses a grant
**Given** a registered policy that refuses user U for space S with code `pro_required`
**When** U accepts an invitation to S
**Then** the response is 403 `pro_required`, and neither S's `userIDs` nor U's record changes

### AC: policy-updates-applied-atomically (verifies REQ:admission-port)

**Scenario:** a policy's own writes
**Given** a policy that returns an update to its counter record
**When** a grant is admitted
**Then** the membership, the brief and the counter update commit in one transaction, or none of them does

### AC: no-policy-admits (verifies REQ:admission-port)

**Scenario:** the default policy
**Given** no product policy is registered
**When** any grant runs
**Then** it is admitted as today

### AC: every-grant-path-calls-port (verifies REQ:all-grant-paths-use-the-port)

**Scenario:** no bypass
**Given** a recording policy
**When** each grant path runs once (create, create child, register, personal invite claim, EnsureSpaceMember, SSO membership, private role space)
**Then** the policy is called once for each, and the guard test finds no other non-test grant call

### AC: refused-claim-keeps-invite (verifies REQ:refused-invite-stays-open)

**Scenario:** an invitation survives a refusal
**Given** a refused personal invite claim
**When** the user claims it again after the policy would admit them
**Then** the claim succeeds

### AC: removal-hook-called (verifies REQ:removal-hook)

**Scenario:** bookkeeping on leave
**Given** a recording policy
**When** a member leaves, is removed, or their space is deleted
**Then** `Removed` is called once in that transaction, and its updates commit with it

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
rules tests in sneat-firebase for `child-member-is-ancestor-member` and
`parent-member-cannot-enter-child`. Rehearse stubs are deferred to plan time.
`specscore rehearse new` v0.65.6 reads an AC heading's "(verifies …)" suffix as
part of the AC ID, so it cannot scaffold a stub for these headings yet.

## Open Questions

- **OQ-1.** Maximum depth. Recommendation: 4 levels below the root.
- **OQ-2.** A `department` space type. Recommendation: none; a department is a
  `team` with children.
- **OQ-3.** Maximum direct children per parent. Recommendation: 1,000, which
  keeps `childSpaceIDs` under about 25 KB.
- **OQ-4.** How does an ancestor show its inherited members, and can they see
  its direct members' contact details? Recommendation: show "N members through
  teams" from the product's counters, and show names and roles only, never
  contact channels. This needs a contactus read rule.
- **OQ-5.** Moving and merging spaces. Recommendation: out of scope. If added,
  recompute `ancestorSpaceIDs` for the moved subtree and its members'
  `inheritedSpaceIDs` in Cloud Task batches.
- **OQ-6.** Archiving a parent with active children. Recommendation: refuse
  until the children are archived.
- **OQ-7.** The backfill of existing depth-1 child spaces (Sneat Club squads).
  Recommendation: a one-off operator command that writes `ancestorSpaceIDs`,
  `childSpaceIDs` and `inheritedSpaceIDs`. It needs founder approval of the
  layout first.
- **OQ-8.** The rights of inherited members. Recommendation: read, plus
  member-level module writes such as retro items, standups and lists; never
  admin actions.

---
*This document follows the https://specscore.md/feature-specification*
