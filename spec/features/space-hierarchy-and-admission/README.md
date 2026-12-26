---
format: https://specscore.org/feature-specification
status: Draft
---

# Feature: Space hierarchy and admission: nesting, upward membership and the admission port

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=request-change) |
**Status:** Draft
**Source Ideas:** —

## Summary

Spaces nest to any depth (Acme › Engineering › Backend). In a tree that opts
in, joining a team also makes the user an ordinary member of each ancestor,
through the standard add-member path of spaceus and contactus, with the
`member` role; never of its children. Every grant of direct membership, and every
change that makes an existing membership count again, passes one admission
port where a product can refuse it.

This feature specifies:

- explicit parent-type rules and unlimited depth;
- space registration and child creation, each in one transaction, which fixes
  the replay re-link bug;
- child counters and an ancestor list, written by get-by-ID;
- upward propagation: ordinary membership of each ancestor, opt-in per tree,
  with the `member` role, and role checks on settings;
- status sync of member briefs;
- the admission port: prepare (reads) before apply (writes), a removal hook, a
  status hook with write-budgeted, resumable batches, and failing closed when a
  product's policy is missing;
- the write-gate port: a product's two-phase hook in every guarded module
  write, with write classification;
- deletion and archiving of a space by its last member.

It is the platform prerequisite for Sneat Work pricing: sneat-co/sneat-specs
decision 0008 and feature `sneat-work-plans`. In the founder's words of
2026-12-11:

- on nesting: "Yes, prerequisite";
- on access: "I think 'A. Upwards only'";
- on counting: "If user added to backend and automatically propagated upwards
  the parent spaces does not count."

Umbrella: [sneat-co/backstage#898](https://github.com/sneat-co/backstage/issues/898).

## Problem

Today's hierarchy has these gaps (verified at `origin/HEAD`):

- **Depth is capped at one.** `CreateChildSpace` rejects a parent that has a
  parent (`checkChildSpaceParent` in `spaceus/facade4spaceus/create_child_space.go`).
- **Creation is not atomic.**
  - `RegisterSpace` runs two transactions: `createSpaceWithCreatorRoles`
    creates the space with no modules and grants the creator membership, then
    `configureRegisteredSpace` appends the product's modules
    (`register_space.go`). A product policy keyed on a module marker therefore
    sees an unmarked space at the grant.
  - Creating and linking a child also takes two transactions, and a replayed
    request ID can link a space that was not created as this parent's child.
- **Children are found by a query.** `DeleteSpace` runs a `parentSpaceID ==`
  query inside a transaction (`refuseIfHasChildSpaces`), which breaks the
  get-by-ID rule for transactions.
- **A last member is stuck.** `DeleteSpace` refuses every space that is not a
  `group` (`ErrDeleteSpaceNotGroup`, `delete_space.go:156`), the last member
  cannot leave (contactus `remove_member.go:148`), and
  `TransitionRootSpaceStatus` (archive and restore) had no HTTP route until
  feature [space-archive](../space-archive/README.md) added one for owners and
  admins (2026-12-26).
- **Access is direct only.** A child member has no access to the parent.
- **Member-only workers have no role checks.** `SetSpaceTimezone`, `AddMetric`
  and `RemoveMetrics` check only `RunSpaceMemberWorker`. Widening "member" to
  inherited members would let a team member change the company's settings.
- **No single grant choke point.** Four production paths in two repositories
  grant direct membership, each writing `userIDs` and the user's brief itself.
  `ClaimPersonalInvite` also writes (`updateMemberRecord`, line 205) before
  updating the user record (line 209), so a policy that reads inside the grant
  would fail with Firestore's read-after-write error.
- **Archiving a contact left membership in place.** contactus
  `archive_contact` dropped the `member` role but left `userIDs` and the user's
  brief, so the person kept access, and a product counted them as a member.
  Since contactus v0.16.0 (2026-12-26) archiving ends the membership.
- **Briefs go stale.** Member briefs copy only `modules` and `parentSpaceID`
  (`space_member_briefs.go`), so `brief.status` was stale after archiving
  (synced since [space-archive](../space-archive/README.md)).
  Spaces above 400 members are not synced inline at all.

## Behavior

### Nesting

#### REQ: multi-level-nesting

`CreateChildSpace` MUST accept a parent that itself has a parent, at any depth.
There is no product depth limit. The brief asks for unlimited depth, and the
founder ruled that lifting the cap is a prerequisite. The cost of depth is
linear: `ancestorSpaceIDs` and the ancestor titles on a brief grow by about
60 bytes per level.

#### REQ: parent-type-rules

- **Allowed parents.** A child may be created under a parent whose canonical
  type is `company`, `club` or `team`, and whose status is `active`.
- **Refused parents.** `family`, `personal`, `group`, `spot`, `system` and
  `space`, and an archived, draft or deleted parent, are refused.
- **Child type.** A child is always of type `team`. A department is a `team`
  that has children, and no `department` type is added.
- **Modules.** The child inherits the parent's `modules`, as today. This also
  carries a product marker, such as Sneat Work's `work`, down the tree.
- **Who may create.** A member of the parent with the `owner` or `admin`
  role. A propagated membership has only `member`, so it never allows creating
  a child.

#### REQ: one-transaction-registration

`RegisterSpace`, `CreateSpace` with a registration profile, and
`CreateChildSpace` MUST each complete in **one** transaction. That transaction:

- reads, by ID, the parent if there is one, and every record any admission
  policy needs (REQ admission-port, prepare phase);
- creates the space with its final `modules`, `parentSpaceID`,
  `ancestorSpaceIDs` and `inheritUpward` flag, so the admission policy sees the
  product marker;
- increments the parent's `childCount` and `activeChildCount`;
- grants the creator's membership through `GrantDirectMembership`.

This is what decision 0006 (unified space registration) intended.

A product module that carries a policy marker (Sneat Work's `work`) can be set
only at creation. Adding it to an existing space through any user-facing API is
refused. The only exception is the operator backfill of the product, which
admits every current member and seeds the product's records (sneat-specs
`sneat-work-plans` REQ cutover).

A replayed request ID that resolves to an existing space:

- returns that space unchanged when its `parentSpaceID` is this parent (an
  idempotent replay);
- is refused with `requestID already used` in every other case, including a
  root space or a space under another parent. A request never links a space
  it did not create as a child of this parent.

#### REQ: no-re-parenting

Moving a space to another parent, or making a child a root, stays refused, as
today. Because of this, `ancestorSpaceIDs` never changes after creation. Moving
and merging spaces are out of scope (OQ-3).

### Markers

#### REQ: ancestor-list

The hierarchy belongs to spaceus (R33: "Spaces hiearchy belongs to speceus. It
has no place on user record"). Every child **space record** carries:

- `ancestorSpaceIDs`: the IDs from the root down to the parent;
- `ancestors`: `[{id, title, type}]` in the same order, so a page that has
  loaded the space can show its parent chain without reading the parents.

Both are computed at creation from the parent, read by ID: the parent's lists
plus the parent itself. A root space has neither.

**User briefs carry no ancestors.** The only hierarchy fields on a brief
(`users/{uid}.spaces.{id}`) are `parentSpaceID` and `modules` (R34: "Keep
it"). A transaction that needs only the direct parent may use the brief's
`parentSpaceID`. Any ancestor beyond the parent comes from the space records,
read by ID.

When an ancestor is renamed, the `ancestors` titles on its descendant space
records are updated by delayed Cloud Tasks in bounded batches, listing
descendants with an `ancestorSpaceIDs array-contains` query outside any
transaction. No user record is touched. A stale title is cosmetic: no decision
reads it.

#### REQ: child-counters

A parent's record carries two integers instead of a list of children:

- `childCount`: children that are not deleted;
- `activeChildCount`: children whose status is `active`.

They are updated in the same transaction that creates, archives, restores or
deletes a child. That transaction reads the parent by ID. Listings ("show
Acme's departments") use a `parentSpaceID ==` query outside any transaction,
with a single-field index on `parentSpaceID`.

- **Delete.** `DeleteSpace` MUST refuse a space with `childCount > 0`. It MUST
  NOT run the `parentSpaceID ==` query inside a transaction.
- **Archive.** Archiving a space with `activeChildCount > 0` is refused, naming
  the condition. A parent whose children are all archived can be archived.
- **Restore.** Restoring a child whose parent is not `active` is refused with
  `parent_not_active`. The restore transaction reads the parent anyway, for
  its counter. Restore the parent first. A tree is therefore never an active
  child under an archived parent.

There is no limit on the number of children.

### Upward membership

#### REQ: upward-membership

In a tree whose root has `inheritUpward: true`, a user granted membership of a
space also becomes a **member of every ancestor** (R35: "Spaceus has standard
way to add memebers to space - we should use that. It's not concern of sneat
work how it's done"; "Spaceus and contactius probably").

- **Ordinary membership.** Propagation uses the standard add-member path,
  owned by spaceus and contactus, in the grant's own transaction: the
  ancestor's `userIDs`, the user's brief of it (with `parentSpaceID` and
  `modules`, R34), and the member contact with its roles. The entry points are
  contactus `EnsureSpaceMember` (`facade4contactus/ensure_space_member.go`)
  and the invite claim (`invitus/facade4invitus/claim_personal_invite.go`),
  both through `GrantDirectMembership` (REQ admission-port). There is no
  separate "inherited" record, and existing membership rules give the access.
- **Role.** A propagated membership gets the contact role `member`
  (`const4contactus.SpaceMemberRoleMember`) and nothing else. A user already
  a member of the ancestor keeps their roles.
- **Each propagated grant passes the admission port** with grant path
  `propagate`, so a product sees it like any grant. Its reads (the ancestor's
  space record and contactus record, from the child's `ancestorSpaceIDs`)
  happen before any write.
- **Leaving.** A propagated membership is ordinary: leaving a child keeps the
  ancestors. Leaving an ancestor while a member of one of its descendants is
  refused with `leave_descendants_first`, naming them, so the tree stays
  consistent. (Former OQ-7: (Recommended) default, founder pre-approval,
  2026-12-11.)
- **Opt-in per tree.** Sneat Work sets `inheritUpward` on the roots it creates.
  Trees without it, such as Sneat Club squads under their club, keep today's
  behaviour.
- **Scale.** A company record holding hundreds of `userIDs` is acceptable.
  Known bug, a prerequisite: `UpdateSpaceTitle` updates every member's brief
  in one transaction and fails above 500 members. It moves to bounded batches
  (plan task 22 in sneat-specs `sneat-work-pricing`).

#### REQ: inherited-rights-allowlist

A propagated member has the `member` role, so every manager action that checks
`owner`, `admin` or `contributor` stays closed to them. Today some
member-level workers do no role check at all, and with propagation every team
member would reach the company's settings through them:

- `SetSpaceTimezone`, `AddMetric`, `RemoveMetrics`, `ClaimPublicSlug` and
  `RenamePublicSlug` check only `RunSpaceMemberWorker`. They MUST require
  `owner` or `admin`.
- Roles, invites, renaming, creating children, archiving and deleting already
  require a manager role.

A guard test lists every `dal4spaceus` worker that changes space settings and
fails on one with no role check.

**Contact details** (former OQ-8: (Recommended) default, founder
pre-approval, 2026-12-11). Members can read the space's contacts today; with
propagation, every team member would read the company's. In a tree with
`inheritUpward`:

- **Names and roles for everyone.** Every member of a space sees its member
  contacts' names and roles.
- **Phone, email and other details** (the contact documents, and brief
  fields beyond name and roles, such as date of birth and accounts) are
  shown to a reader only where they are a manager (`owner` or `admin`), or
  where the space is one of the reader's own teams: one of their lowest
  memberships in the tree, the same test R27 counting uses. A member
  propagated into Acme from Backend sees Acme's names and roles; in
  Backend, her team, she sees her teammates' details as today.
- **Enforcement.** Firestore rules cannot filter fields or scan briefs, so
  in such a tree a non-manager's direct reads of the space's contactus
  record and contact documents are denied, and contactus serves the member
  list through its backend with the rule above (one call per members page
  instead of a direct listener). Only the root carries `inheritUpward`, so
  for a child the rule reads it from the root, `ancestorSpaceIDs[0]` (root
  first; +1 rules `get`), and the app routes the members page by the root's
  flag too. Trees without `inheritUpward` keep today's rules.

#### REQ: no-downward-access

Membership of a parent never grants any access to a child. The existing
`list_child_spaces` title and type listing for parent members stays as it is.

#### REQ: inherited-members-maintained-in-dbo

User briefs MUST be added and removed only through `UserDbo` methods:
`SetSpaceBrief` and a new `RemoveSpaceBrief`. Two call sites write `spaces` and
`spaceIDs` directly today and MUST move to `RemoveSpaceBrief`:

- contactus `facade4contactus/remove_member.go`
  (`updateUserRecordOnSpaceMemberRemoved`);
- core `spaceus/facade4spaceus/delete_space.go`.

A guard test fails on any non-test write of the `spaces` or `spaceIDs` field
outside `dbo4userus`.

#### REQ: user-record-size

A user record holds one brief per direct space: about 0.5 KB, with no
ancestor data (R33). Firestore's document limit is 1 MiB, which is roughly
1,800 direct spaces.

`GrantDirectMembership` refuses a grant with `user_record_full` when the
encoded user record would exceed 900 KiB (PROPOSED, OQ-6). This is a storage
ceiling, not a commercial limit. The user sees "You are in too many spaces;
leave some to join this one", and nothing is written.

### Admission

#### REQ: admission-port

Every grant of direct membership MUST go through one spaceus function pair:

1. **`PrepareGrant(ctx, tx, req)`** runs before the transaction's first write.
   It:
   - reads, by ID, the user record and the space record (with type, modules
     and `ancestorSpaceIDs`), unless the caller has already read them;
   - calls the policy's `Admit`, which may read further records by ID and may
     refuse. It reads through a transaction view, which returns pending
     in-memory updates when a composite operation has prepared any: a grant
     with its propagated grants (REQ upward-membership), prepared child
     first and then each ancestor upward, or a switch (REQ switch-team);
   - returns a prepared grant.
2. **`ApplyGrant(ctx, tx, prepared)`** writes only:
   - the space's `userIDs`;
   - the user's brief, through `SetSpaceBrief`;
   - every record update the policy returned, with updates to the same
     document from the grant and its propagated grants merged into one
     write.

   A grant never writes the `status` of another brief: only the fan-out does
   (REQ status-hook), so the fan-out never skips a member whose product
   records still need converging.

`Admit` receives:

- the user record (with briefs);
- the space record;
- the grant path (`create`, `invite_claim`, `ensure_member`, `sso`,
  `private_role`, `switch_team`, `propagate`, `backfill`);
- the roles;
- the requesting user.

A refusal returns a typed `ErrAdmissionRefused{Code, Details}`, mapped to HTTP
403 with the code and the optional product payload `Details`, and the
transaction writes nothing.

`ClaimPersonalInvite` MUST move its `PrepareGrant` call before
`updateContactusSpaceRecord` and `updateMemberRecord`. Every other grant path
reads first as well.

The policy never queries.

#### REQ: policy-required-for-marked-spaces

A product registers its policy for its marker module (for example `work`):

- A grant into a space that carries a registered marker, when no policy is
  registered for it, is refused with `admission_unavailable`. It is never
  admitted by default.
- A host whose configuration mounts a product that declares a marker, but has
  no policy for it, fails at startup. The same holds for a product that
  declares a write gate (REQ write-gate-port): the host fails at startup
  without it.
- Spaces with no marker module use the default policy, which admits as today.

**Maintenance.** A policy may report that its product is in maintenance
(`Maintenance() error`, read from host configuration), and may name unmarked
space trees it is about to mark (by root ID). While it does, in a space
carrying its marker **or in a named tree**, spaceus refuses with that error,
before any write, except for the product's own cutover job (below):

- every grant;
- every removal (leaving, admin removal, contact archive, space deletion);
- every archive and restore. A transition already running continues, because
  its later batches only converge members to a status that has committed;
- every guarded content write (REQ write-gate-port), even where no gate is
  resolved yet, so an approved but not yet marked space takes no unaudited
  write.

This is the only refusal open to the removal and status hooks. It exists so a
product can recompute its records from a still source (Sneat Work's cutover).

**The cutover job's exemption.** The product's operator-only cutover job runs
its grants (the upward propagation of existing memberships) through the
standard grant path with a maintenance pass, `MaintenancePass{Product,
RootIDs}`, set only in that job's server-side context, never from a request.
A grant carrying the pass is exempt only in the trees it names, and only
while maintenance is on; every other grant in those trees is still refused.
The same pass exempts the job's guarded writes from the product gate's
maintenance refusal (REQ write-gate-port).

#### REQ: all-grant-paths-use-the-port

The grant paths in § Membership grant paths, and every caller of them, MUST
grant only through `PrepareGrant` and `ApplyGrant`. Two of them are in
sneat-co/contactus, a dependency of this feature outside this repository.

A guard test fails on any non-test:

- call to the space's `AddUserID`;
- assignment or literal of `UserIDs` on `dbo4spaceus.SpaceDbo`;
- call to `UserDbo.SetSpaceBrief`;

outside `ApplyGrant`, the removal function and the brief sync. The brief sync
may only update briefs that already exist. It never creates a brief, so it can
never create a membership.

A derived module `userIDs` index (contactus) is not a grant and stays as it is.

#### REQ: refused-invite-stays-open

When `Admit` refuses an invitation claim, the claim's transaction writes
nothing. The invitation is neither consumed nor marked, and the user can claim
it again later, for example after upgrading.

#### REQ: removal-hook

Every removal of direct membership calls `AdmissionPolicy.Removed` in its
transaction, before the transaction's first write. `Removed` may read further
records by ID, like `Admit`, and returns record updates that the removal
applies with its own writes. These count as removals:

- leaving;
- removal by an admin;
- deletion of a space;
- **archiving a member's contact.** contactus `archive_contact` MUST, for a
  contact with a user, remove the direct membership through the removal
  function: `userIDs`, `RemoveSpaceBrief`, then `Removed`. Today it keeps
  access by design; this changes that behaviour in contactus.

The hook never refuses, except for maintenance (REQ
policy-required-for-marked-spaces). Leaving stays governed by the last-member
rule.

**The removal path** (`leave`, `admin_remove`, `archive_contact`,
`delete_space`) is passed to `Removed`, so a product can tell a deletion,
where its cleanup participant deletes the space's records, from a removal.

**Which tree.** Only the root carries `inheritUpward`, so for a child space
the removal function and `SwitchTeam` read the root,
`spaces/{ancestorSpaceIDs[0]}`, by ID in their read phase (unless already
read) to learn whether the tree is `inheritUpward`.

**Descendants first.** In an `inheritUpward` tree, the removal function
refuses to remove a user from a space while they remain a member of one of its
descendants: `leave_descendants_first` when leaving,
`remove_from_descendants_first` for an admin removal or a contact archive,
naming the descendants. Every ancestor of a membership therefore stays a
membership, which products rely on to find a brief's ancestors through
`parentSpaceID`.

#### REQ: status-hook

Archiving or restoring a space changes whether its memberships count. Both
`TransitionRootSpaceStatus` and child archive/restore MUST call
`AdmissionPolicy.StatusChanged(space, from, to, member)` for every member. The
hook may read records by ID and returns that member's record updates; it never
writes.

**Invariants.** The protocol is implementation, specified and tested in plan
task `brief-fanout-batched` (sneat-specs `sneat-work-pricing`):

- **The transition commits alone.** Its transaction reads everything first,
  then writes the space's `status`, a raised `briefRev`, `briefFanout` with
  the new revision, an empty cursor and `affectsRank` (true for an archive
  or a restore, false for a rename, which cannot change anyone's place;
  Sneat Work R51; a brief change that supersedes an unfinished chain whose
  `affectsRank` is true keeps it true, so a rename during a restore keeps
  the restore's guard until the new chain finishes) (so a product sees a fan-out in
  progress from the commit on, until the chain clears it; and a task whose
  revision equals `briefRev` but finds `briefFanout` cleared knows its chain
  finished, and writes nothing), and the parent's
  counters. From that commit on, the space record is authoritative.
- **Members are converged by the brief fan-out** (REQ brief-status-sync), one
  task chain per space and revision: each member's brief sync and policy
  updates commit together, in bounded batches.
- **One view per batch.** A batch transaction reads its members' user
  records, then calls `StatusChanged` for each member, in turn, through one
  shared transaction view (REQ admission-port): a record that an earlier
  member's call updated is returned with that update applied. Every read
  happens before the batch's first write, and updates to the same document,
  such as the space's or an ancestor's shared counter, are merged into one
  write.
- **Every revision calls the hook.** A newer revision stops an unfinished
  chain, so a rename can supersede an archive or restore before it reached
  every member, and a member's brief `status` alone cannot show whether
  their product records still need converging (a grant may have corrected
  them meanwhile). Every fan-out, a rename's included, therefore calls
  `StatusChanged` for every member with the space record's current status;
  the policy's own skip check makes the call a no-op where its records
  already match.
- **Exactly once in effect.** Batches are idempotent, resumable after an
  interruption, never act before the transition's commit is visible, and do
  nothing once a newer revision exists.

A product detects an unfinished transition where a member's brief `status`
differs from the space record's. Its `Admit` and write gate decide on a view
corrected in memory; a refusal writes nothing, and the fan-out persists the
correction.

The hook never refuses a transition, except for maintenance, which refuses the
transition's start (REQ policy-required-for-marked-spaces). Restoring cannot be
blocked by one member's plan.

#### REQ: switch-team

A product may offer an atomic switch. `SwitchTeam{inviteID, leaveSpaceID}` runs
in one transaction, with **every read before the first write**:

1. **Read.** The invitation, both spaces (whose `ancestorSpaceIDs` the
   policy and the propagation use), the root of the old tree (for
   `inheritUpward`, REQ removal-hook) and the user; then, once the leaving set
   is known from `leaveSpaceID`'s ancestors and the user's briefs, the
   space and contactus records of each leaving ancestor, by ID.
2. **Prepare the removal.** In an `inheritUpward` tree, a `leaveSpaceID`
   that is an ancestor of another of the user's memberships is refused with
   `leave_descendants_first` (REQ removal-hook), as a plain leave would be.
   The leaving set is `leaveSpaceID` and, in an
   `inheritUpward` tree, each ancestor of it that is not the target space,
   not an ancestor of the target, and not an ancestor of another of the
   user's memberships. The product names those spaces in its switch prompt.

   A transaction view is created here: the user record with every brief of
   the leaving set removed, and the leaving spaces with the user removed
   from `userIDs`, plus a record cache. `Removed` is then called for each
   space of the set, top-down (the highest leaving ancestor first,
   `leaveSpaceID` last), through that view, and each call's updates are
   applied to the cache before the next call. Because the whole set is
   already removed in the view, no ancestor in it is briefly counted again
   for the user; and because a remaining member's lower team still shadows
   each ancestor while that ancestor turns solo, none is briefly counted
   for them either, so their active space never moves.
   Their reads happen here, and their updates are kept in memory.
3. **Prepare the grant against the post-removal view.** `PrepareGrant` gets
   the same transaction view. Any record that `Removed` updated is returned
   from the cache with that update applied, and any other record is read by
   ID.

   `Admit` therefore sees the user without the old team or its left
   ancestors. All its reads, including the invitation's, happen here.
4. **Apply.** Write the removal's and the grant's updates. Two updates to the
   same document, such as the user record or a shared counter, are merged into
   one write.

If any step fails (the invitation expired or was revoked, the user is the last
member of the old team, or `Admit` refuses), nothing is written, and the user
keeps the old team.

### Last member

#### REQ: last-member-can-close

The last direct member of a `company` or `team` space can:

- **delete it**, if it has no children (`childCount == 0`) and every module in
  it has a registered `SpaceDataCleanupParticipant`. `DeleteSpace` already
  refuses a space with any module that has none (`delete_space.go`
  `participantsFor`). Today listus and meetingus register none, so every
  module stamped on a Sneat Work space MUST register one. Sneat Work registers
  one for `work`.

  **A deferred outcome.** Today a prepared cleanup must report `IsEmpty()`,
  and core refuses deletion otherwise (`contract4spaceus/space_data_cleanup.go`
  `SpaceDataCleanup.IsEmpty`, `delete_space.go` `prepareDeleteSpace`). A
  module with history cannot honestly say `true`. The contract gains a third
  outcome, **deferred**: the participant writes a tombstone in the delete
  transaction and enqueues a delayed, unnamed task that deletes the rest in
  batches once it sees the tombstone. Core accepts deferred as it accepts
  empty. A participant that is neither empty nor deferred still refuses the
  deletion. **Every participant is bounded:** in the delete transaction it
  reads and writes a fixed number of documents by ID and runs no query. A
  reader that sees a tombstone with content left re-enqueues the task. `DeleteSpace`'s refusal of non-`group` spaces is lifted for
  `company` and `team` spaces with exactly one member;
- **archive it**, through the `archive_space` route of
  [space-archive](../space-archive/README.md), subject to REQ child-counters.

**Authorisation.** For a `company` or `team` space whose `userIDs` is exactly
the actor, `DeleteSpace` and both archive routes authorise that last member
whatever their role (a propagated `member` included), since no one else
remains who could. With more members, the current checks stay: `owner` to
delete, `owner` or `admin` to archive; other space types are unchanged.

The last-member rule for leaving stays as it is.

### Status

#### REQ: brief-status-sync

A member's brief (`users/{uid}.spaces.{id}`) copies `title`, `status`,
`parentSpaceID` and `modules` from the space, and nothing else of the
hierarchy (R33, R34).

**Brief updates are a batched task** (R36: "Updateding members with space
brief should be a task that run bach updates"). Any change to a space's brief
fields, including a rename, an archive or a restore, commits on the space
record with a raised revision. A Cloud Task chain then updates the members'
briefs in bounded batches: idempotent per space and revision, resumable from a
cursor, and superseded by a newer revision. Archive and restore use the same
chain, which also carries the policy's status-hook updates. No space
transaction writes member briefs inline, so `UpdateSpaceTitle` no longer fails
above 500 members. Plan task `brief-fanout-batched` specifies and tests it.

Other members may briefly see an old title or status on their home pages.
Every decision that depends on status (admission, the write gate) reads the
space record by ID.

### Module writes

#### REQ: write-gate-port

A product may need to decide, audit or refuse a module's content write in its
spaces (Sneat Work's billable gate). spaceus offers one port for this, with two
parts.

**`WriteClassifier`.** Each module registers every write operation it exposes,
with a kind the product defines. Sneat Work's kinds are `standup`, `retro`,
`list`, `task` and `unbillable`.

**`WriteGate`.** A product registers it for its marker module. It has two
phases:

1. **`PrepareWrite(ctx, tx, req)`** runs after the space record is loaded and
   **before the module's worker**. It may read records by ID, and it never
   writes. `req` carries:
   - the space record;
   - the operation and its classification;
   - the **authenticated** `actorID`;
   - the client's mutation ID.

   It returns one of:
   - a refusal: a typed `ErrWriteRefused{Code, HTTPStatus, Details}`, where
     `Details` is an optional product payload returned in the response body
     (Sneat Work's refusal sheet data). The runner
     answers with that status and code (for example 400 for a missing
     mutation ID, 403 for a plan refusal,
     503 for maintenance). A refusal without a status is 403;
   - an allow, carrying the decision.
2. **`ApplyWrite(ctx, tx, decision)`** runs **after the worker**. It
   only writes, so the gate's reads (in phase 1) and the worker's reads all
   happen before any write.
   It may also publish an idempotent external record with a bounded timeout
   (Sneat Work's BigQuery audit, keyed so that a rerun of the transaction
   function publishes a record with the same identity, such as Sneat
   Work's `action_id`, though values sampled per attempt, like a
   timestamp, may differ). An `ApplyWrite` error aborts the
   transaction, and the runner answers with its typed status.

**The guarded runners.** The gate runs in every `dal4spaceus` runner that can
write:

- `RunModuleSpaceWorkerWithUserCtx`;
- `RunModuleSpaceWorkerTx`;
- `RunSpaceWorkerWithUserContext` and `RunSpaceWorkerTx`, which
  `RunSpaceMemberWorker` wraps (space settings, renames, public slugs: all
  classified `unbillable`, so they pass the maintenance and archive steps
  and nothing else);
- `RunModuleSpaceWorkerNoUpdates` (when a gate is registered, it always loads
  the space record, +1 read);
- `RunSpaceItemWorker`;
- `RunGuardedWrite`, a new runner for a module write that does not fit a
  worker, such as a reorder across items.

Runners nest: `RunSpaceItemWorker` wraps `RunModuleSpaceWorkerWithUserCtx`,
which runs `runSpaceWorkerTx`. Within one transaction, the gate runs once, at
the outermost guarded runner: it calls `PrepareWrite` and `ApplyWrite` once
and marks the transaction context as gated, and a nested runner that sees the
mark calls neither.

**The rules.**

- **Refusal.** The runner writes nothing: the worker does not run.
- **Mutation ID to the worker.** The runner passes the mutation ID, when the
  request has one, to the module's worker, which derives the IDs of the
  items it creates from it (a request without one, possible only outside
  marked spaces, keeps the module's current IDs), so
  a retried create finds its items and changes nothing. The port stores no
  result.
- **Replay outcome.** A worker that recognises a replay (every item it would
  create already exists, the item it would delete is already gone, or its
  update would change no persisted value) returns `Replayed`, with the
  existing IDs. The runner then does not call
  `ApplyWrite`: a replay adds no product record and no audit row, and the
  response carries the existing IDs. A worker that changed anything never
  returns `Replayed`. The shared `dal4spaceus.DeleteSpaceItem` returns
  `Replayed`, writing nothing (module briefs included), when the item is
  already absent.
- **Fail closed.** In a marked space, an operation with no classification is
  refused with `operation_unclassified`.
- **Gate required.** A host that mounts a product declaring a write gate
  fails at startup without it (REQ policy-required-for-marked-spaces). If the
  gate for a space's marker cannot be resolved at write time, a content write
  is refused with `write_gate_unavailable`, and nothing is written.
- **Resource access.** A module may let a non-member write a resource shared
  with them (a shared list), by a `ResourceAccess` check in place of the
  membership rule. The gate still receives the authenticated `actorID`, never
  a substituted ID.

**No write outside a guarded runner.** A guard test lists every read-write
transaction in the modules mounted on a host that registers a gate. It fails
on any transaction that writes under `spaces/{S}` and is not opened by a
guarded runner. Excluded are the runners themselves and an explicit list of
transactions that write no space content, each listed with its reason.

Today these MUST move onto a guarded runner (verified at `origin/HEAD`,
2026-12-11):

- **listus.** `facade4listus/listitem_reorder.go:31` and
  `facade4listus/item_date_task.go:40` open their own transactions. Other list
  writes already use a runner, through `RunListWorker`.
- **meetingus.** None of its writes uses a `dal4spaceus` runner. Its own
  `RunMeetingWorker` (`facade4meetingus/db_helpers.go:72`) carries every
  scrumus task write, `toggle_timer` and the retro helper. It MUST become a
  guarded runner by calling `RunGuardedWrite`. These open their own
  transactions through the `runReadwriteTransaction` alias:
  - scrumus `reorder_task.go` and `get_scrum.go` (which writes);
  - retrospectus `add_retro_item.go`, `delete_retro_item.go`,
    `move_retro_item.go` and `fix_counts.go`.

The meetingus room, consent and feed transactions are classified by the
product. They join the exclusion list only if they write no space content.

### Membership grant paths (re-verified 2026-12-11)

Verified fleet-wide by `git grep` at each clone's `origin/HEAD` across every
clone under `~/projects`, including function-value wiring.

| Path | Code |
|---|---|
| Create, register and create-child space | core `spaceus/facade4spaceus/create_space.go` (the `UserIDs: []string{creator}` literal at lines 168-169, the brief at line 319); reached from `RegisterSpace` (`register_space.go`), `CreateChildSpace`, `auth/authority/space_journey.go` and ovdb `demo4ovdb/space_creator.go` |
| Personal invite claim (including "invite link for member", the DataTug `AllowGate` claim and project invites `host4datatug/project_invites.go`, sneat-go `pkg/modules/sportius/invitations.go`, and the debtus bot claim `debtusdal/invite_dal.go`) | core `invitus/facade4invitus/claim_personal_invite.go:594` (`userIDs`) and `:668` (brief) |
| EnsureSpaceMember | contactus `facade4contactus/ensure_space_member.go:149-175`; wired by sneat-go `pkg/modules/sportius/core_port.go` **and `pkg/modules/sso/membership.go` (SSO membership)** |
| ProvisionPrivateRoleSpace (group spaces) | contactus `contactusext/private_role_space.go:162-165`; called by sneat-go `pkg/modules/qnastageoperator/command.go` |

Space `userIDs` are written in exactly three places: the `create_space.go`
literal, and `AddUserID` in the invite claim and in EnsureSpaceMember. They are
removed only in contactus `remove_member.go:202`.

These hits are **not** space grants:

- **Derived contactus module `userIDs` indexes:**
  - `contactusext/invitus_contributor.go:104` (inside the invite claim);
  - `contactusext/spaceus_contributor.go:35` (inside create);
  - `dal4contactus/authority_events.go:111` (repair for an existing member).
- **Other records' own `userIDs`:**
  - listus `listitem_create.go:143` (a list);
  - calendarius `show_*_roles.go` (a happening);
  - logistus `set_logist_space_settings.go:153`.
- **Test support:** datatug `testsupport4datatug`, sneat-go `walletwiringtest`.

Not found:

- **mergeus:** the merge facade writes no `userIDs`, `spaces` or `spaceIDs`, and
  no repository registers a `MergeRekeyer` (fleet-wide search for
  `RegisterMergeRekeyer`). A future rekeyer that moves memberships MUST grant
  through the port.
- **join_space:** absent from `origin/HEAD`. It exists only in the stale
  `sneat-core-modules-wt-yardius` clone, commented out.

## Storage layout

**Approved (R50 of Sneat Work decision 0008, 2026-12-11).** The founder
approved these fields from the Sneat Work storage review (backstage rule
`storage-layout-needs-human-approval`). The one-off backfill of existing child
spaces (today these are Sneat Club squads at depth 1) writes only these
fields; their trees get no `inheritUpward`.

**Reuse considered.** `parentSpaceID` already exists on both the space and the
brief and is kept (R34). The hierarchy lives on space records only (R33).
Upward access is ordinary membership (R35), so no access record is added. No
new collection or document is added, and no new field on `users/{uid}`.

| Field | On | Example | Written by | Size |
|---|---|---|---|---|
| `ancestorSpaceIDs` | `spaces/{S}` only | `["s_acme", "s_eng"]` | creation | about 20 B per level |
| `ancestors` | `spaces/{S}` only | `[{id:"s_acme", title:"Acme", type:"company"}, …]` | creation; rename tasks | about 60 B per level |
| `inheritUpward` | `spaces/{root}` | `true` | creation by an opted-in product | 1 B |
| `childCount`, `activeChildCount` | `spaces/{P}` | `12`, `11` | child create, archive, restore, delete | 2 integers |
| `status` | `users/{uid}.spaces.{S}` (exists, now synced) | `"archived"` | brief sync | — |
| `briefRev` | `spaces/{S}` | `3`, raised by every change to brief fields (rename, archive, restore) | the space transaction | 1 integer |
| fan-out progress | `spaces/{S}` | `briefFanout: {rev:3, afterUserID:"u_k", affectsRank:true}`, cleared when done; `affectsRank` true for an archive or restore, false for a rename (Sneat Work R51) | the brief-change commit (empty cursor), then the fan-out task chain | about 40 B, only while it runs |

New index: single-field on `spaces.parentSpaceID`, for listings outside
transactions. The `ancestorSpaceIDs` array-contains index is used by the rename
and backfill tasks.

**Reads and writes:**

- **Create a child:** 1 parent read and 1 parent write, in one transaction
  instead of two, plus whatever the product's policy reads.
- **Delete or archive a child:** 1 parent read and 1 parent write. The
  in-transaction query is gone.
- **A grant:** the user and the space are read by every path today. The port
  adds only what the product's policy reads.
- **A grant in an opted-in tree:** per ancestor the user is not yet in, the
  ancestor's space and contactus records (+2 reads) and its `userIDs`, brief
  and contact (+2 to 3 writes: the space record, the contactus record, and the
  user record shared with the child's brief).
- **A propagated member's reads and writes** cost what any member's do: no
  extra rules `get`.
- **Archive, restore or rename:** the space transaction writes only the
  space (and the parent's counters). The fan-out then reads and writes each
  member's user record once, plus the product's status-hook records, in
  bounded batches.
- **A guarded module write:** whatever the product's `PrepareWrite` reads, plus
  1 space read in `RunModuleSpaceWorkerNoUpdates`; then the product's
  `ApplyWrite` writes.
- **Rename of an ancestor:** 1 write per descendant space (its `ancestors`),
  by tasks; member briefs carry no ancestor titles.

**Approved by:** founder, 2026-12-11, "Approve layout" (Sneat Work decision
0008, R50), for the space record fields above, as shown in section 1 of the
Sneat Work storage review.

## Acceptance Criteria

### AC: three-level-tree (verifies REQ:multi-level-nesting)

**Scenario:** company › department › team
**Given** a company space Acme and an admin of Acme
**When** they create Engineering under Acme and then Backend under Engineering
**Then** both succeed; Backend has `parentSpaceID` = Engineering, `ancestorSpaceIDs` = [Acme, Engineering] and `ancestors` with both titles

### AC: deep-tree-allowed (verifies REQ:multi-level-nesting)

**Scenario:** no depth limit
**Given** a chain of 8 nested spaces
**When** an admin of the deepest creates a child under it
**Then** it succeeds

### AC: parent-type-refused (verifies REQ:parent-type-rules)

**Scenario:** a family cannot have sub-teams
**Given** a family space and a member of it
**When** the member requests a child space under it
**Then** the request is refused, and no space is created

### AC: inherited-member-cannot-create-child (verifies REQ:parent-type-rules)

**Scenario:** creating children needs a manager role
**Given** Ana joined Backend, under Acme, and was propagated into Acme with the `member` role
**When** she requests a child space under Acme
**Then** the request is refused

### AC: registration-one-transaction (verifies REQ:one-transaction-registration)

**Scenario:** the policy sees the product marker
**Given** a registered policy for the `work` marker that records what it was called with
**When** a user registers a Sneat Work company
**Then** the policy was called once, with a space whose `modules` contain `work`, and the space, membership and policy writes committed in one transaction

### AC: marker-not-addable-later (verifies REQ:one-transaction-registration)

**Scenario:** no late marking
**Given** an existing company space without `work`
**When** a member requests to add the `work` module through any user-facing endpoint
**Then** the request is refused

### AC: replay-never-links-foreign-space (verifies REQ:one-transaction-registration)

**Scenario:** the replay re-link bug
**Given** request ID r2 was used to create the root team T, which has its own child
**When** a child-creation request under Acme carries r2
**Then** it is refused with `requestID already used`, T keeps no parent, and Acme's counters are unchanged

### AC: delete-uses-counter (verifies REQ:child-counters)

**Scenario:** DeleteSpace without a query
**Given** a space with `childCount` 1
**When** its owner deletes it
**Then** deletion is refused for having children, and no query runs inside the transaction

### AC: archive-after-children-archived (verifies REQ:child-counters)

**Scenario:** archiving a parent
**Given** Engineering has two children
**When** its owner archives Engineering while one child is active, and again after archiving both children
**Then** the first request is refused, naming the active child count, and the second succeeds

### AC: child-member-is-ancestor-member (verifies REQ:upward-membership)

**Scenario:** upward membership in an opted-in tree
**Given** Ana is a direct member of Backend only, under Engineering under Acme, and Acme has `inheritUpward`
**When** her client reads the Acme and Engineering space records and their meetingus and listus records
**Then** the reads succeed; Acme's and Engineering's `userIDs` contain her; her briefs of both exist with `parentSpaceID`; her contact in each has only the `member` role; and each propagated grant passed the admission port with path `propagate`

### AC: club-tree-unchanged (verifies REQ:upward-membership)

**Scenario:** opt-in only
**Given** a Sneat Club squad under its club, after the backfill
**When** a squad member reads the club's space record
**Then** the read is denied, as before

### AC: inherited-member-cannot-administer (verifies REQ:inherited-rights-allowlist)

**Scenario:** no admin and no contacts through inheritance
**Given** Ana was propagated into Acme with the `member` role
**When** she sets Acme's time zone, adds a metric, renames it, or invites to it
**Then** each request is refused for lacking a manager role

### AC: propagated-member-sees-names-only (verifies REQ:inherited-rights-allowlist)

**Scenario:** contact details under propagation
**Given** in an `inheritUpward` tree, Ana is a member of Backend and was propagated into Acme; Carl, Acme's admin, and Ben, Ana's teammate in Backend, have phone numbers
**When** Ana opens Acme's members and Backend's members, and her client reads Acme's and Engineering's (a non-root department she was propagated into) contactus records directly
**Then** in Acme she sees names and roles only; in Backend she sees Ben's phone; both direct reads are denied, the department's by the root's flag; and Carl sees every Acme member's details

### AC: worker-allowlist-guard (verifies REQ:inherited-rights-allowlist)

**Scenario:** fail-closed workers
**Given** the repositories that call `dal4spaceus` workers
**When** the guard test runs
**Then** every worker that changes space settings checks a manager role

### AC: parent-member-cannot-enter-child (verifies REQ:no-downward-access)

**Scenario:** no downward access
**Given** Bob is a direct member of Acme only
**When** his client reads Backend's space record or module records
**Then** the reads are denied, and Bob sees Backend only in the child-title listing

### AC: leaving-keeps-ancestors (verifies REQ:upward-membership)

**Scenario:** leaving a child
**Given** Ana joined Backend and was propagated into Engineering and Acme
**When** she leaves Backend, and later tries to leave Acme while still in Engineering
**Then** she stays a member of Engineering and Acme; leaving Acme is refused with `leave_descendants_first`, naming Engineering

### AC: no-direct-brief-writes (verifies REQ:inherited-members-maintained-in-dbo)

**Scenario:** the guard
**Given** the repositories that write user records
**When** the guard test runs
**Then** it finds no non-test write of the `spaces` or `spaceIDs` field outside `dbo4userus`

### AC: full-user-record-refused (verifies REQ:user-record-size)

**Scenario:** storage ceiling
**Given** a user record whose encoded size is 899 KiB
**When** a grant would add a 2 KiB brief
**Then** it is refused with `user_record_full`, and nothing is written

### AC: policy-refuses-grant (verifies REQ:admission-port)

**Scenario:** a product refuses a grant
**Given** a registered policy that refuses user U for space S with code `pro_required`
**When** U accepts an invitation to S
**Then** the response is 403 `pro_required`, and S's `userIDs`, U's record, the contact, the policy's counters and the invitation are all unchanged

### AC: claim-reads-before-writes (verifies REQ:admission-port)

**Scenario:** no read-after-write
**Given** a policy whose `Admit` reads one record by ID
**When** a personal invitation is claimed on the Firestore emulator
**Then** the claim succeeds, with every read before the first write

### AC: policy-updates-applied-atomically (verifies REQ:admission-port)

**Scenario:** a policy's own writes
**Given** a policy that returns an update to its counter record
**When** a grant is admitted
**Then** the membership, the brief and the counter update commit in one transaction, or none of them does

### AC: missing-policy-fails-closed (verifies REQ:policy-required-for-marked-spaces)

**Scenario:** wiring forgotten
**Given** a host where the `work` marker is declared but no policy is registered
**When** the host starts, or (in a test host that skips startup checks) a grant into a `work` space runs
**Then** startup fails, or the grant is refused with `admission_unavailable`

### AC: unmarked-space-admits (verifies REQ:policy-required-for-marked-spaces)

**Scenario:** the default policy
**Given** a family space
**When** a member is added
**Then** it is admitted as today

### AC: maintenance-refuses-membership-changes (verifies REQ:policy-required-for-marked-spaces)

**Scenario:** a product in maintenance
**Given** a marked space whose policy reports maintenance
**When** a user accepts an invitation, a member leaves, an admin archives the space, and the last member deletes it
**Then** each is refused with the policy's maintenance error, nothing is written, and the invitation stays open

### AC: every-grant-path-calls-port (verifies REQ:all-grant-paths-use-the-port)

**Scenario:** no bypass
**Given** a recording policy
**When** each grant entry point runs once (create, create child, register, personal invite claim, its replay, EnsureSpaceMember, SSO membership, private role space)
**Then** the policy is called once for each, and the guard test finds no other non-test grant call

### AC: refused-claim-keeps-invite (verifies REQ:refused-invite-stays-open)

**Scenario:** an invitation survives a refusal
**Given** a refused personal invite claim
**When** the user claims it again after the policy would admit them
**Then** the claim succeeds

### AC: removal-hook-called (verifies REQ:removal-hook)

**Scenario:** bookkeeping on leave
**Given** a recording policy
**When** a member leaves, is removed, has their contact archived, or their space is deleted
**Then** `Removed` is called once in that transaction, the membership is gone in every case, and the policy's updates commit with it

### AC: restore-calls-status-hook (verifies REQ:status-hook)

**Scenario:** restore is admission-relevant
**Given** an archived space with 1,000 members and a recording policy
**When** it is restored
**Then** `StatusChanged(archived → active)` takes effect once per member, in the fan-out; the restore transaction writes no member brief; and the restore itself is never refused

### AC: status-batch-retry-idempotent (verifies REQ:status-hook)

**Scenario:** a retried or superseded batch
**Given** a restore of a 1,000-member space whose second Cloud Task batch committed but whose response was lost, and a second space that was archived again while its restore batches were queued
**When** the second batch is delivered again, and the stale restore batches of the second space run
**Then** the retried batch writes nothing, and the stale batches write nothing because a newer revision exists

### AC: switch-team-atomic (verifies REQ:switch-team)

**Scenario:** switch rolls back
**Given** Ana is a member of Backend, with an invitation to Frontend that was revoked a moment ago
**When** she switches from Backend to Frontend
**Then** the switch is refused, and she is still a member of Backend

### AC: switch-team-reads-before-writes (verifies REQ:switch-team)

**Scenario:** a switch that changes two other users' state
**Given** on the Firestore emulator, Ana and Chloe are the only members of Backend, Frontend's only member is Erin, Ana has an open invitation to Frontend, and a policy whose `Removed` and `Admit` each read records by ID
**When** Ana switches from Backend to Frontend
**Then** it succeeds with every read before the first write; Backend becomes single-member and Frontend multi-member in the same commit; and `Admit` saw Ana without Backend

### AC: last-member-deletes-team (verifies REQ:last-member-can-close)

**Scenario:** closing a solo team
**Given** Ana is the only member of the team Frontend, which has no children and holds listus and meetingus data
**When** she deletes it
**Then** it is deleted; the listus, meetingus and `work` cleanup participants ran; and her record no longer lists it

### AC: last-member-closes-whatever-role (verifies REQ:last-member-can-close)

**Scenario:** the last member is not an owner
**Given** Acme has one child, Backend; Ben joined Backend as `member`, propagated into Acme as `member`, and every other member of both has left
**When** he deletes Backend, then archives Acme
**Then** both are allowed

**Scenario:** another member remains
**Given** the same tree, with Backend deleted (so Acme has no active child) and Ana, Acme's owner, still a member
**When** Ben archives Acme
**Then** it is refused for lack of a manager role

### AC: last-member-delete-refused-without-participant (verifies REQ:last-member-can-close)

**Scenario:** a module with no cleanup participant
**Given** a single-member team whose `modules` include a module with no registered `SpaceDataCleanupParticipant`
**When** its member deletes it
**Then** the deletion is refused naming that module, and nothing is deleted

### AC: archive-syncs-brief-status (verifies REQ:brief-status-sync)

**Scenario:** archive
**Given** a space with 3 members
**When** it is archived
**Then** the archive transaction writes no member brief, and each member's brief shows `status: archived` once the fan-out has run

### AC: large-space-archive-syncs-in-batches (verifies REQ:brief-status-sync)

**Scenario:** a large space
**Given** a space with 1,000 members and a policy that writes 1 extra document per member
**When** it is archived
**Then** every brief shows `status: archived` once the fan-out finishes; each member's brief and policy updates commit in the same transaction; and no scheduled job exists

### AC: archive-batch-shares-one-view (verifies REQ:status-hook)

**Scenario:** a batch updates one shared counter
**Given** a space with 10 members in one fan-out batch, and a policy whose `StatusChanged` adds or subtracts 1 on a counter document shared by all members
**When** the space is archived and then restored
**Then** each batch transaction makes every read before its first write and writes the shared counter once; after the archive the counter has dropped by exactly 10, and after the restore it is back to its starting value

### AC: rename-supersedes-archive (verifies REQ:status-hook)

**Scenario:** a rename before the archive's fan-out finishes
**Given** a space with 5 members in batches of 2, and a policy whose `StatusChanged` adds or subtracts 1 on a shared counter, skipping a member whose own record already matches
**When** the space is archived, the fan-out is paused after its first batch, and the space is renamed
**Then** the rename's chain calls `StatusChanged` for every member; the first two are skipped; every brief ends `archived` with the new title; and the counter has dropped by exactly 5

### AC: rename-large-space (verifies REQ:brief-status-sync)

**Scenario:** a rename above 500 members
**Given** a space with 1,200 members
**When** an admin renames it, the fan-out is interrupted after one batch, and the space is renamed again before it resumes
**Then** the rename transaction succeeds and writes no member brief, and every brief ends with the second title

### AC: write-gate-two-phase (verifies REQ:write-gate-port)

**Scenario:** reads before writes in a guarded write
**Given** on the Firestore emulator, a registered gate whose `PrepareWrite` reads two records by ID and whose `ApplyWrite` writes one, and a listus worker that reads an item and then writes it
**When** a member edits a list item in a marked space, once allowed and once refused
**Then** the allowed edit commits the item and the gate's record together, with every read before the first write; the refused edit returns 403 with the gate's code, and the worker did not run and nothing was written

### AC: replay-skips-apply (verifies REQ:write-gate-port)

**Scenario:** a recognised replay
**Given** a test gate that counts `ApplyWrite` calls, and a list-item create with mutation ID m1 that committed
**When** the create is retried with m1
**Then** the worker returns `Replayed` with the existing item ID, `ApplyWrite` is not called, nothing is written, and the response carries that ID

### AC: replayed-delete-skips-apply (verifies REQ:write-gate-port)

**Scenario:** a retried delete
**Given** a test gate that counts `ApplyWrite` calls, and a list delete with mutation ID m2 that committed
**When** the delete is retried with m2
**Then** `DeleteSpaceItem` finds the item absent and returns `Replayed`, `ApplyWrite` is not called, and nothing is written, module briefs included

### AC: nested-runners-gate-once (verifies REQ:write-gate-port)

**Scenario:** nested guarded runners
**Given** a test gate that counts `PrepareWrite` and `ApplyWrite` calls
**When** a member creates a list item through `RunSpaceItemWorker`, which nests two guarded runners
**Then** each gate method is called exactly once

### AC: cutover-job-passes-maintenance (verifies REQ:policy-required-for-marked-spaces)

**Scenario:** the cutover's own grants
**Given** maintenance is on for Sneat Work naming the root Acme, and Ana is in Backend but not yet in Acme
**When** the cutover job grants Ana's missing Acme membership with its maintenance pass, and a user request grants Bob into Acme
**Then** Ana's grant commits through the standard path; Bob's is refused with the maintenance error; and a grant outside Acme with the pass is refused

### AC: grant-with-propagation-one-view (verifies REQ:admission-port)

**Scenario:** a grant and its propagated grants
**Given** Ana alone set up Acme › Engineering › Backend, all solo for her, in an `inheritUpward` tree
**When** Chloe accepts an invitation to Backend
**Then** core prepares Backend, then Engineering, then Acme through one transaction view; each `Admit` sees the updates prepared before it; Ana's records are written once each; and no other brief's `status` is written

### AC: admin-removal-descendants-first (verifies REQ:removal-hook)

**Scenario:** removing a middle membership
**Given** Ana is in Acme, Engineering and Backend in an `inheritUpward` tree
**When** an admin removes her from Engineering, and separately archives her Engineering contact
**Then** both are refused with `remove_from_descendants_first`, naming Backend, and nothing is written

### AC: switch-leaves-old-ancestors (verifies REQ:switch-team)

**Scenario:** switching to another company
**Given** Ana is in Acme › Engineering › Backend, and has an invitation to Globex › Data
**When** she switches from Backend to Data
**Then** she leaves Backend, Engineering and Acme, joins Data and Globex, in one transaction; each `Removed` call and `Admit` sees her without any brief of the leaving set; a test policy's counter on Engineering and Acme ends exactly 1 lower, never raised in between; a switch to Acme › Product › Design leaves only Backend and Engineering; when Chloe is the only other member of all three, with Backend active, she ends with all three solo and Backend still active; and a switch naming Engineering as `leaveSpaceID` while she is still in Backend is refused with `leave_descendants_first`, writing nothing

### AC: re-parenting-refused (verifies REQ:no-re-parenting)

**Scenario:** moving a space
**Given** Backend under Engineering under Acme
**When** an admin tries to move Backend under Product, or to make it a root
**Then** both are refused as today, and Backend's `ancestorSpaceIDs` is unchanged

### AC: ancestor-rename-updates-titles (verifies REQ:ancestor-list)

**Scenario:** renaming an ancestor
**Given** Acme has 1,200 descendant spaces
**When** an admin renames Acme to "Acme Corp"
**Then** the rename commits on Acme alone; delayed tasks update `ancestors` titles on every descendant space record in bounded batches, writing no user record for that propagation; Acme's own members' briefs get the new title through the normal brief fan-out (REQ brief-status-sync); and a descendant created afterwards copies the new title

### AC: write-gate-apply-error-aborts (verifies REQ:write-gate-port)

**Scenario:** an apply-phase error
**Given** a test gate whose `ApplyWrite` returns `ErrWriteRefused{Code:"audit_unavailable", HTTPStatus:503}` on its first call
**When** a list-item create runs through the runner, and then is retried with the same mutation ID
**Then** the first call answers 503 with that code and commits nothing; the retry commits the item; and the worker received the mutation ID both times

### AC: write-gate-actor-is-authenticated (verifies REQ:write-gate-port)

**Scenario:** a non-member editing a shared resource
**Given** a list shared with Zoe, who is not a member of the space, and a module that grants her `ResourceAccess`
**When** Zoe edits it
**Then** `PrepareWrite` receives Zoe's authenticated user ID as `actorID`

### AC: own-transaction-write-fails-guard (verifies REQ:write-gate-port)

**Scenario:** no module write bypasses the gate
**Given** the modules mounted on the Sneat Work host, including listus `ReorderListItem` as it is at `origin/HEAD`
**When** the guard test runs
**Then** it fails, naming every read-write transaction that writes under `spaces/{S}` outside a guarded runner and not on the exclusion list

### AC: unclassified-write-refused (verifies REQ:write-gate-port)

**Scenario:** fail closed
**Given** a marked space and a module operation with no registered classification
**When** it is called through a guarded runner
**Then** it is refused with `operation_unclassified`, and nothing is written

### AC: restore-child-under-archived-parent-refused (verifies REQ:child-counters)

**Scenario:** restoring out of order
**Given** Acme and its child Engineering are both archived
**When** an admin restores Engineering
**Then** the restore is refused with `parent_not_active`, nothing is written, and after Acme is restored the same request succeeds

### AC: gate-refusal-status (verifies REQ:write-gate-port)

**Scenario:** typed refusals through the real runner
**Given** a test gate that refuses with 400, 403 and 503
**When** a list-item create runs through `RunModuleSpaceWorkerNoUpdates` with each
**Then** the responses carry 400, 403 and 503 with their codes, and nothing is written

### AC: gate-required-at-startup (verifies REQ:write-gate-port)

**Scenario:** a host without the gate
**Given** a host that mounts Sneat Work with its policy and classifier but no write gate; and, separately, a running host whose gate lookup fails for a marked space
**When** the first host starts, and the second receives a list-item reorder in that space
**Then** the first refuses to start; the second refuses the reorder with `write_gate_unavailable`, and the item order is unchanged

## Rehearse Integration

These ACs are Go-level behaviours against spaceus and contactus, on the
Firestore emulator, plus Firestore rules tests in sneat-firebase for
`child-member-is-ancestor-member`, `club-tree-unchanged`,
`inherited-member-cannot-administer` and `parent-member-cannot-enter-child`.
Rehearse stubs are deferred to plan time. The `(verifies …)` heading suffix is
the repository's convention. Note that `specscore rehearse new` v0.65.6 cannot
resolve an AC heading that carries it; the scaffolding task converts the AC to
the upstream body form (`**Requirements:**`) first, as `sneat-work-plans` did.

## Open Questions

- **OQ-1.** A `department` space type. Recommendation: none; a department is a
  `team` with children.
- **OQ-2.** How an ancestor shows its inherited members. Recommendation: "N
  members" as today, since propagated members are ordinary members.
- **OQ-3.** Moving and merging spaces. Recommendation: out of scope. If added,
  recompute `ancestorSpaceIDs` for the moved subtree, propagate memberships
  into the new ancestors in Cloud Task batches, and call the products' status
  hook.
- **OQ-4.** The backfill of existing depth-1 child spaces (Sneat Club squads).
  Recommendation: a one-off operator command that writes `ancestorSpaceIDs`,
  `ancestors` and the child counters, sets no `inheritUpward`, and so changes
  nobody's access.
- **OQ-5.** Archiving a contact removes membership (REQ removal-hook). This
  changes contactus behaviour that is currently intentional ("not leave the
  space"). Recommendation: yes. A person who should keep access is not
  archived.
- **OQ-6.** The user-record ceiling. Recommendation: refuse at 900 KiB, about
  1,500 direct spaces. Cost of the alternative: moving briefs to a
  subcollection would cost every home page more than one read.

Closed at their (Recommended) defaults by the founder's pre-approval
(2026-12-11, Sneat Work decision 0008): OQ-7 (leaving an ancestor while in a
descendant is refused; REQ upward-membership) and OQ-8 (names and roles for
every member, details for managers and the person's own teams; REQ
inherited-rights-allowlist).

---
*This document follows the https://specscore.org/feature-specification*
