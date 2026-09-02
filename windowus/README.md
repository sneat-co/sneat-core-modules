# windowus — scoped non-member access to an organisation's Space

A **Window** is a durable, revocable, audited grant that lets one person see
specified data **about one other person** inside an organisation Space they are
**not a member of**: a parent seeing their own child's lessons on their own
family calendar, without ever joining the school's Space.

Design: [`backstage/WINDOW-MODEL.md`](https://github.com/sneat-co/backstage/blob/main/WINDOW-MODEL.md).
Plan: `sneat-co/schoolus` `spec/plans/family-window-v1.md`.

## The invariant everything rests on

> An organisation Space's membership holds its **staff**, forever.

A window holder's uid is never appended to `spaces/{S}.userIDs`, and `S` is never
appended to `users/{uid}.spaceIDs`. A window is **not a role**: roles say what
someone *is* in a Space; a window says what one specific person may see about one
specific other person. Conflating them is how "member of the school Space" came
to mean "may read the whole school subtree".

## Storage

| What | Where | Who can read it |
|---|---|---|
| **The record** (authoritative) | `spaces/{S}/ext/windows/windows/{windowID}` | host-Space **staff** only |
| **Per-subject state** (the safeguarding-lock seat) | `spaces/{S}/ext/windows/subjects/{unguessableID}` | host-Space **staff** only |
| **The mirror** (derived) | `spaces/{F}/ext/windows/grants/{windowID}` | members of the **home** Space |

`windowID` is **deterministic** from `(subjectContactID, holderContactID)`, so a
re-grant is an upsert and several holders of one subject coexist. The per-subject
document's id is **unguessable** instead, because a derivable path would turn
"does this child carry a safeguarding lock?" into a question anyone holding the
contact id could ask by probing for the document.

The mirror's last path segment is `grants`, **not** `windows`: sharing a
collection group with the host records would make the composite indexes declared
for one silently cover the other.

The Go package family is `windowus`; the storage module id is `windows`
(`const4windowus.ExtensionID`). The path was ratified before the package was
named, and a storage path costs far more to change.

## The read-gate invariant

`firestore.rules` grants a read on a document under `/spaces/**` when the caller
is in the Space's `userIDs`, **or** when the document's **own** `userIDs` lists
them; the catch-all adds "the document's own `spaceIDs` intersects the caller's".
A holder is not in the host Space, so the membership grants are shut — and the
two that remain are properties of the record itself.

**So `WindowDbo` carries neither a `userIDs` nor a `spaceIDs` array, and embeds
neither `dbmodels.WithUserIDs` nor `dbmodels.WithSpaceIDs`.** `holderUserID` and
`hostSpaceID` are scalars, which grant nothing.

`dbo4windowus/serialised_keys_test.go` asserts this by **enumerating** every
serialised key against an expected set rather than by checking two names, so the
next embedded mixin is caught too. `sneat-firebase`'s emulator rules suite
asserts the other half with real reads — including one deliberate *success*
showing that a window record carrying `userIDs` **would** be readable by its
holder.

## Packages

| Package | Contents |
|---|---|
| `const4windowus` | module id, collection names, the one linkage role pair windowus owns |
| `dbo4windowus` | `WindowDbo`, `SubjectStateDbo`, `WindowGrantMirrorDbo`, and the closed `scope` / `status` / `relation` vocabularies |
| `dal4windowus` | the deterministic window id, the unguessable subject-state id, keys and typed entries — all **validating**, never panicking, on a malformed id |
| `facade4windowus` | the authority port, the mirror, the Space-link authorizer, the mint |

## The authority port

`WindowAuthority.WindowsFor(hostSpaceID, callerUserID)` and
`AuthorizeSubjects(request)` are the single way any reader asks what a caller may
see. Four rules, each of them a test:

- **Scope is derived server-side.** A client-supplied contact id is a *filter*
  intersected with what the caller's windows permit — never an authority. An id
  outside the set is **refused**, not silently emptied.
- **Refusals are `403`**, never `401`: a 401 signs an SPA out on what is really a
  policy refusal.
- **Refusals are uniform.** "No such student" and "not your student" are
  byte-identical. The difference between them is an enumeration oracle over the
  school roll.
- **Every read path consults the record**, never the mirror. A stale derived copy
  can cause a missing display, never an unauthorised one.

`billing` and `documents` are in the closed vocabulary so it never has to change,
but nothing stores a fee or a document, so the port denies them — *before* any
subject is resolved, so the refusal discloses nothing.

## The mint

`WindowMinter` is the one place a window comes into existence, and its
`AccessAuthority` is a **required constructor parameter**, not a docstring. Two
checks, both of them tests:

1. **Host side** — the acting user must currently hold `owner` on the host Space.
   The school grants the window, so the school must be asking.
2. **Home side** — the *holder* must be a member of `homeSpaceID`, read inside the
   mint's own transaction. This is what makes WINDOW-MODEL §3's *"the holder's
   own Space"* true rather than aspirational. Without it, a holder naming an
   arbitrary Space id gets a mirror written there, an edge written there, and —
   once the projector ships — a child's timetable projected into a Space nobody
   involved has any relationship with. `homeSpaceID` is destined to be
   client-supplied on the claim path, so this is not hypothetical.

**Record, mirror and edge commit in ONE transaction.** Every read is hoisted
above every write, which works because `SpaceLinkFacade.ApplyTx` does all of its
own reads before any of its own writes, so calling it before this module's writes
keeps the whole transaction read-before-write:

```
R  window record · mirror · home Space record
R  both linkage records   (inside ApplyTx)
W  both linkage records   (inside ApplyTx)
W  window record · mirror
```

The edge is authorized against the record the transaction already holds
(`preparedWindowSpaceLinkAuthorizer`, unexported, constructed only by the mint) —
the same read-is-a-precondition-of-the-write shape `GrantMirrorSync` uses. There
is no partial state to converge: a role-pair collision on the two Spaces aborts
the whole mint rather than leaving a live grant whose edge can never be applied.

## The Space edge

The school-Space ↔ home-Space edge reuses `linkage`'s `SpaceLinkFacade`, which
gains its first product consumer here. The reuse is not free: the only shipped
authorizer requires `owner` on **both** endpoint Spaces, and a family enrolling at
a school holds `owner` on neither. `WindowSpaceLinkAuthorizer` is the price —
and windowus constructs **its own facade instance** rather than swapping the
authorizer on the shared one, because that instance backs the public route
`POST /linkage/apply_space_link` and swapping it would hand the window path's
rules to every caller of that route. `linkage/api4linkage` carries the test.

**The `windowHost` / `windowHome` role pair is reserved in `linkage` itself**
(`const4linkage.ReservedSpaceLinkRoles`), and the Core authorizer refuses it
before it looks at owner roles. Otherwise a caller who happens to own two Spaces
could mint a windowus-looking edge through the public route with no window record
behind it.

> **The edge is never authority. Only the record is.** The edge says two Spaces
> are connected; every read path goes through the authority port, which consults
> the window record. A consumer that treats the presence of a `windowHost` edge
> as evidence of a grant has misread this module.

**Known ceiling, inherited not invented:** `SpaceLinkFacade` stores every edge of
a Space in the single document `spaces/{S}/ext/linkage` (~289 bytes per edge, so
Firestore's 1 MiB limit lands at roughly 3,600 families), and every mint is a
read-modify-write on it. That is a property of the ratified reuse decision, not
of this module; it is recorded as a named follow-up in the plan.
