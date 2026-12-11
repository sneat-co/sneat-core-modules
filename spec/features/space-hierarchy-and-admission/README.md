---
format: https://specscore.md/feature-specification
status: Draft
---

# Feature: Space hierarchy and admission: nesting, upward membership and the admission port

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/space-hierarchy-and-admission?op=request-change) |
**Status:** Draft
**Source Ideas:** —

## Summary

Spaces nest to any depth (Acme › Engineering › Backend). In a tree that opts
in, a direct member of a team is automatically an inherited member of its
ancestors, never of its children. Every grant of direct membership, and every
change that makes an existing membership count again, passes one admission
port where a product can refuse it.

This feature specifies:

- explicit parent-type rules and unlimited depth;
- space registration and child creation, each in one transaction, which fixes
  the replay re-link bug;
- child counters and an ancestor list, written by get-by-ID;
- upward membership: derived, opt-in per tree, and limited to reading and
  collaboration modules;
- status sync of member briefs;
- the admission port: prepare (reads) before apply (writes), a removal hook, a
  status hook with write-budgeted, resumable batches, and failing closed when a
  product's policy is missing;
- the write-gate port: a product's two-phase hook in every guarded module
  write, with write classification and replay results;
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
  `TransitionRootSpaceStatus` (archive and restore) has no HTTP route.
- **Access is direct only.** A child member has no access to the parent.
- **Member-only workers have no role checks.** `SetSpaceTimezone`, `AddMetric`
  and `RemoveMetrics` check only `RunSpaceMemberWorker`. Widening "member" to
  inherited members would let a team member change the company's settings.
- **No single grant choke point.** Four production paths in two repositories
  grant direct membership, each writing `userIDs` and the user's brief itself.
  `ClaimPersonalInvite` also writes (`updateMemberRecord`, line 205) before
  updating the user record (line 209), so a policy that reads inside the grant
  would fail with Firestore's read-after-write error.
- **Archiving a contact leaves membership in place.** contactus
  `archive_contact` drops the `member` role but leaves `userIDs` and the user's
  brief, so the person keeps access, and a product counts them as a member.
- **Briefs go stale.** Member briefs copy only `modules` and `parentSpaceID`
  (`space_member_briefs.go`), so `brief.status` is stale after archiving.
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
- **Who may create.** A direct member of the parent with the `owner` or `admin`
  role. Inherited membership never allows creating a child.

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

Every child space's record, and every member's brief of it, carries:

- `ancestorSpaceIDs`: the IDs from the root down to the parent;
- `ancestors`: `[{id, title, type}]` in the same order, so a home page can show
  the parent names without reading the parents.

Both are computed at creation from the parent, read by ID: the parent's lists
plus the parent itself. A root space has neither.

When an ancestor is renamed, the `ancestors` titles on its descendants and
their members' briefs are updated by delayed Cloud Tasks in batches of at most
400. The tasks list descendants with an `ancestorSpaceIDs array-contains`
query, outside any transaction. A stale title is cosmetic: no decision reads
it.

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

In a tree whose root has `inheritUpward: true`, a direct member of a space is
automatically an **inherited member** of every ancestor.

- **Opt-in per tree.** Sneat Work sets `inheritUpward` on the roots it creates.
  Trees without it, such as Sneat Club squads under their club, keep today's
  direct-only access, and the backfill of `ancestorSpaceIDs` changes nothing
  in what their members can see.
- **Derived, never stored on the ancestor.** Inherited membership is never
  written into the ancestor's `userIDs` or contacts. A company with thousands
  of inherited members keeps a small record.
- **How it resolves.** Through `users/{uid}.inheritedSpaceIDs`: the union of
  `ancestorSpaceIDs` over the user's direct spaces in opted-in trees, minus the
  direct spaces.

#### REQ: inherited-rights-allowlist

Inherited membership is accepted **only** where it is listed. Everything else
stays direct-member-only, which is the fail-closed default.

- **Go.** `dal4spaceus` space and module workers stay direct-only by default.
  These opt in:
  - `GetSpace` and the space read endpoint;
  - the module workers of collaboration modules: meetingus (scrumus and
    retrospectus) and listus.

  A product decides whether an inherited member's write in an opted-in module
  is allowed. Sneat Work's billable gate refuses Free actors there (R26).
- **Firestore rules** (sneat-firebase). `isInheritedMember(space)` checks
  `get(users/{uid}).inheritedSpaceIDs`. It runs after the direct-member checks,
  so a direct member's read costs nothing extra. It is allowed on:
  - `spaces/{S}`;
  - `spaces/{S}/ext/meetingus/**`;
  - `spaces/{S}/ext/listus/**`.

  It is never allowed on `contactus` (contacts hold emails and phone numbers),
  `invitus`, `paymentus` or `work`.
- **Never through inheritance.** Settings (time zone, metrics), roles, invites,
  renaming, creating children, archiving, deleting, and every contact detail of
  any member.

A guard test lists every `dal4spaceus` worker call and fails on one that
accepts inherited members without being on the allowlist.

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

#### REQ: user-record-size

A user record holds one brief per direct space: about 0.5 KB, plus about 60
bytes per ancestor. Firestore's document limit is 1 MiB, which is roughly 1,500
direct spaces at depth 3.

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
     in-memory updates when a composite operation (REQ switch-team) has
     prepared any;
   - returns a prepared grant.
2. **`ApplyGrant(ctx, tx, prepared)`** writes only:
   - the space's `userIDs`;
   - the user's brief, through `SetSpaceBrief`;
   - the `status` of any other brief of the user that the policy converged
     from an unfinished transition (REQ status-hook);
   - every record update the policy returned.

`Admit` receives:

- the user record (with briefs);
- the space record;
- the grant path (`create`, `invite_claim`, `ensure_member`, `sso`,
  `private_role`, `switch_team`, `backfill`);
- the roles;
- the requesting user.

A refusal returns a typed `ErrAdmissionRefused{Code}`, mapped to HTTP 403 with
the code, and the transaction writes nothing.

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
(`Maintenance() error`, read from host configuration). While it does, in a
space carrying its marker, spaceus refuses with that error, before any write:

- every grant;
- every removal (leaving, admin removal, contact archive, space deletion);
- every archive and restore. A transition already running continues, because
  its later batches only converge members to a status that has committed.

This is the only refusal open to the removal and status hooks. It exists so a
product can recompute its records from a still source (Sneat Work's cutover).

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

#### REQ: status-hook

Archiving or restoring a space changes whether its memberships count. Both
`TransitionRootSpaceStatus` and child archive/restore MUST call
`AdmissionPolicy.StatusChanged(space, from, to, member)` for every direct
member. The hook may read records by ID and returns that member's record
updates; it never writes.

**Every read before any write.** The transition's own transaction:

1. reads the space, the parent (for its counter, and for the restore rule in
   REQ child-counters), the first members' user records, and every record
   the policy asks for those members;
2. only then writes: the space's `status` and `statusTransition`, the parent
   counter, and the first batch.

The space, parent and policy-record writes count toward the first batch's
budget.

**Batches are bounded twice: by writes and by size.** The transition runner
prepares members in `userID` order, and cuts the batch before the member that
would take it past either bound:

- **450 writes**, counting each distinct document once;
- **4 MiB of encoded mutations**, estimated from the documents being written.

Firestore's quotas page lists no per-transaction document cap (checked
2026-12-11). Its hard limits are 10 MiB per request and 270 seconds per
transaction. Both bounds keep each batch well inside them, and stay valid on
dalgo backends that keep a 500-write cap. A batch that still fails on request
size or deadline is retried with half as many members, down to one.

The first batch runs in the transition's own transaction. The rest run as
unnamed Cloud Tasks, one transaction each.

**Progress is persisted, and batches are idempotent.**

- The space record carries `statusRev`, a monotonic counter raised by every
  transition, and `statusTransition {to, rev, afterUserID}`. Every batch
  advances `afterUserID` in its own transaction.
- **A follower batch acts only on committed state.** It re-reads the space:
  - `statusRev` below the task's rev: the transition is not yet visible. The
    task retries, and exits only once it is older than 5 minutes (a
    transaction cannot commit after 270 seconds). It never exits as done
    before then;
  - `statusRev` above the task's rev: a newer transition owns the members, and
    the batch does nothing;
  - equal, and `afterUserID` behind the task's cursor: the previous batch is
    not yet visible, and it retries the same way;
  - equal, and `statusTransition` cleared: the transition is complete, and it
    does nothing;
  - otherwise it runs.
- A running batch re-reads each member's user record and the policy's
  records, and writes only for members whose brief or policy state does not
  yet match the space's status. A retried batch writes nothing twice.
- Each batch enqueues the next batch's task before its own commit. The last
  batch clears `statusTransition`.

A product can therefore detect an unfinished transition: a member's brief
`status` differs from the space record's `status`. Its `Admit` may read the
space records it needs and decide on a corrected view in memory (REQ
admission-port). A refused grant writes nothing; the transition's own batch
persists the correction. An allowed grant may persist it with the grant.

**Archived spaces refuse content.** From the archive's commit on, the space
record's `status` is authoritative, whatever the batches have reached. A
product's write gate and policy read it (Sneat Work refuses writes and grants
in an archived space).

The hook never refuses a transition, except for maintenance, which refuses the
transition's start (REQ policy-required-for-marked-spaces). Restoring cannot be
blocked by one member's plan. The product decides what a restored membership means for its users, for
example suspending a Free user's extra team.

#### REQ: switch-team

A product may offer an atomic switch. `SwitchTeam{inviteID, leaveSpaceID}` runs
in one transaction, with **every read before the first write**:

1. **Read.** The invitation, both spaces and the user.
2. **Prepare the removal.** Call `Removed` for `leaveSpaceID`. Its reads happen
   here, and its updates are kept in memory.
3. **Prepare the grant against the post-removal view.** `PrepareGrant` gets a
   transaction view: the user record with the old brief removed, plus a record
   cache. Any record that `Removed` updated is returned from the cache with
   that update applied, and any other record is read by ID.

   `Admit` therefore sees the user without the old team. All its reads,
   including the invitation's, happen here.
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
  one for `work`. **Every participant is bounded:** in the delete transaction
  it reads and writes a fixed number of documents by ID (typically a
  tombstone) and runs no query. It enqueues an unnamed, delayed task before
  the commit, and that task deletes the content in batches once it sees the
  tombstone. A reader that sees a tombstone with content left re-enqueues the
  task. `DeleteSpace`'s refusal of non-`group` spaces is lifted for
  `company` and `team` spaces with exactly one member;
- **archive it**, through a new HTTP route for `TransitionRootSpaceStatus` and
  a child archive route, subject to REQ child-counters.

The last-member rule for leaving stays as it is.

### Status

#### REQ: brief-status-sync

The member-brief sync MUST copy `status`, `ancestorSpaceIDs` and `ancestors`,
as well as `modules` and `parentSpaceID`. Archive and restore MUST run the sync
in the same write-budgeted, persisted and idempotent batches as REQ
status-hook. A member's brief sync and their policy updates go in the same
batch, and a write to that member's user record counts once. No polling or
scheduled job is added.

A product decision that must not depend on sync lag uses the product's own
records, maintained by REQ status-hook, not brief `status`.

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
   - the client's mutation ID and a hash of the payload.

   It returns one of:
   - a refusal, mapped to HTTP 403 with its code;
   - a replay, carrying the stored `WriteResult`;
   - an allow, carrying the decision.
2. **`ApplyWrite(ctx, tx, decision, result)`** runs **after the worker**. It
   only writes, so the gate's reads (in phase 1) and the worker's reads all
   happen before any write.

**The guarded runners.** The gate runs in every `dal4spaceus` runner that can
write:

- `RunModuleSpaceWorkerWithUserCtx`;
- `RunModuleSpaceWorkerTx`;
- `RunModuleSpaceWorkerNoUpdates` (when a gate is registered, it always loads
  the space record, +1 read);
- `RunSpaceItemWorker`;
- `RunGuardedWrite`, a new runner for a module write that does not fit a
  worker, such as a reorder across items.

**The rules.**

- **Refusal.** The runner writes nothing: the worker does not run.
- **Replay.** The runner returns the stored `WriteResult` without running the
  worker.
- **`WriteResult`.** The worker reports a result through
  `params.SetWriteResult`, at most 1 KiB: the IDs it created, keyed by role
  (for example `{item: "i1"}`). A create endpoint builds its response from
  `WriteResult` both on the first call and on a replay.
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

**PROPOSAL, not approved.** Every field below needs the founder's approval
(backstage rule `storage-layout-needs-human-approval`) before it is built. So
does the one-off backfill of existing child spaces (today these are Sneat Club
squads at depth 1); their trees get no `inheritUpward`.

**Reuse considered.** `parentSpaceID` already exists on both the space and the
brief and is kept. `SpaceBrief` is embedded in the user brief, so a field added
to `SpaceBrief` reaches the brief with no new record. No new collection or
document is added.

| Field | On | Example | Written by | Size |
|---|---|---|---|---|
| `ancestorSpaceIDs` | `spaces/{S}`, in `SpaceBrief`, so also `users/{uid}.spaces.{S}` | `["s_acme", "s_eng"]` | creation; brief sync | about 20 B per level |
| `ancestors` | same | `[{id:"s_acme", title:"Acme", type:"company"}, …]` | creation; rename tasks | about 60 B per level |
| `inheritUpward` | `spaces/{root}` | `true` | creation by an opted-in product | 1 B |
| `childCount`, `activeChildCount` | `spaces/{P}` | `12`, `11` | child create, archive, restore, delete | 2 integers |
| `inheritedSpaceIDs` | `users/{uid}` | `["s_acme", "s_eng"]` | `SetSpaceBrief` / `RemoveSpaceBrief` | the user's ancestors in opted-in trees |
| `status` | `users/{uid}.spaces.{S}` (exists, now synced) | `"archived"` | brief sync | — |
| `statusRev` | `spaces/{S}` | `3`, raised by every archive or restore | archive and restore | 1 integer |
| `statusTransition` | `spaces/{S}` | `{to:"active", rev:3, afterUserID:"u_k"}`, cleared when done | archive and restore, and each batch | about 60 B, only while a transition runs |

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
- **An inherited member reads an ancestor space or an allowed module
  record:** 1 extra rules `get` of `users/{uid}`, billed as a read. A direct
  member's read costs no extra.
- **An inherited member's write in an allowed module:** 1 extra get-by-ID of
  `users/{uid}`, in the transaction.
- **Archive or restore:** 1 user write per member plus the product's
  status-hook writes, in batches of at most 450 writes and 4 MiB; the first
  batch is inline, after all its reads. Each batch reads the space, each
  member's user record and the product's records. Restoring a child adds no
  read: the parent is read for its counter already.
- **A guarded module write:** whatever the product's `PrepareWrite` reads, plus
  1 space read in `RunModuleSpaceWorkerNoUpdates`; then the product's
  `ApplyWrite` writes.
- **Rename of an ancestor:** 1 write per descendant space and per member brief
  below it, by tasks.

**Approved by:** pending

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

**Scenario:** creating children needs direct admin rights
**Given** Ana is a direct member of Backend only, under Acme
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
**Then** the reads succeed, her `inheritedSpaceIDs` is [Acme, Engineering], and Acme's `userIDs` does not contain her

### AC: club-tree-unchanged (verifies REQ:upward-membership)

**Scenario:** opt-in only
**Given** a Sneat Club squad under its club, after the backfill
**When** a squad member reads the club's space record
**Then** the read is denied, as before

### AC: inherited-member-cannot-administer (verifies REQ:inherited-rights-allowlist)

**Scenario:** no admin and no contacts through inheritance
**Given** Ana is an inherited member of Acme
**When** she sets Acme's time zone, adds a metric, renames it, invites to it, or reads `spaces/{acme}/ext/contactus/contacts/*`
**Then** each request is refused as for a non-member

### AC: worker-allowlist-guard (verifies REQ:inherited-rights-allowlist)

**Scenario:** fail-closed workers
**Given** the repositories that call `dal4spaceus` workers
**When** the guard test runs
**Then** every worker that accepts inherited members is on the allowlist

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
**Then** `StatusChanged(archived → active)` is called once per member; no transaction writes more than 450 documents; `statusTransition` is cleared after the last batch; and the restore itself is never refused

### AC: status-batch-retry-idempotent (verifies REQ:status-hook)

**Scenario:** a retried or superseded batch
**Given** a restore of a 1,000-member space whose second Cloud Task batch committed but whose response was lost, and a second space that was archived again while its restore batches were queued
**When** the second batch is delivered again, and the stale restore batches of the second space run
**Then** the retried batch writes nothing, and the stale batches write nothing because the space's `statusRev` is above theirs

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

### AC: last-member-delete-refused-without-participant (verifies REQ:last-member-can-close)

**Scenario:** a module with no cleanup participant
**Given** a single-member team whose `modules` include a module with no registered `SpaceDataCleanupParticipant`
**When** its member deletes it
**Then** the deletion is refused naming that module, and nothing is deleted

### AC: archive-syncs-brief-status (verifies REQ:brief-status-sync)

**Scenario:** archive
**Given** a space with 3 members
**When** it is archived
**Then** each member's brief shows `status: archived` after the transaction

### AC: large-space-archive-syncs-in-batches (verifies REQ:brief-status-sync)

**Scenario:** a large space
**Given** a space with 1,000 members and a policy that writes 1 extra document per member
**When** it is archived
**Then** every brief shows `status: archived` once the batches finish; each member's brief and policy updates commit in the same transaction; no transaction writes more than 450 documents; and no scheduled job exists

### AC: write-gate-two-phase (verifies REQ:write-gate-port)

**Scenario:** reads before writes in a guarded write
**Given** on the Firestore emulator, a registered gate whose `PrepareWrite` reads two records by ID and whose `ApplyWrite` writes one, and a listus worker that reads an item and then writes it
**When** a member edits a list item in a marked space, once allowed and once refused
**Then** the allowed edit commits the item and the gate's record together, with every read before the first write; the refused edit returns 403 with the gate's code, and the worker did not run and nothing was written

### AC: write-gate-replay-returns-result (verifies REQ:write-gate-port)

**Scenario:** a lost response to a create
**Given** a list-item create that committed with `WriteResult` `{item: "i1"}`, whose response was lost
**When** the client retries with the same mutation ID and payload
**Then** the response carries item ID `i1`, the worker did not run again, and no second item exists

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

### AC: status-follower-waits-for-commit (verifies REQ:status-hook)

**Scenario:** a follower batch runs early
**Given** archiving a space with 900 members, where the transition's transaction is slow to commit
**When** the second batch's task runs before that commit is visible, and again after it
**Then** the first run retries without writing and does not finish the task; the later run applies batch 2; no batch read a record after the transition's first write; and every batch stayed within 450 writes and 4 MiB

### AC: status-batch-halves-on-size (verifies REQ:status-hook)

**Scenario:** an oversized batch
**Given** a transition batch whose request is refused as too large (emulator fault injection)
**When** the runner retries
**Then** it retries with half the members, and all members are converged exactly once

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
  members through teams" from the product's counters, and names only (no
  contact channels) through a listing that reads briefs by an
  `ancestorSpaceIDs array-contains` query outside any transaction.
- **OQ-3.** Moving and merging spaces. Recommendation: out of scope. If added,
  recompute `ancestorSpaceIDs` for the moved subtree, and its members'
  `inheritedSpaceIDs`, in Cloud Task batches, and call the products' status hook.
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

---
*This document follows the https://specscore.md/feature-specification*
