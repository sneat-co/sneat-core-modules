---
format: https://specscore.md/decision-specification
status: Approved
---

# Decision: Auth identities become keyed records at auth/{provider}/identities/{id}

**Status:** Approved
**Date:** 2026-08-10
**Owner:** alex
**Tags:** auth,firestore,identity,security
**Source Idea:** —
**Supersedes:** —
**Superseded By:** —
**Scope:** The `provider identity → app user` mapping for every auth provider: Google, Facebook, Telegram, and the portal providers (CrazyGames, itch.io). Model lives here; `sneat-go` only wires it.
**Related:** `auth/models4auth/user_google.go`, `auth/facade4auth/user_fb_dal.go`, `sneat-go/pkg/bots/botauth/facade4botauth`, `sneat-go/pkg/modules/chess/web_api.go`.
**Implementation:** Not yet implemented as of 2026-08-10.

## Context

A review of the Chess Raiders portal work on 2026-08-10 found that
`linkExternalIdentity` in `sneat-go` carries an account-takeover guard that
cannot fire.

The mechanism: two code paths attach an external identity, and they disagree
about where the identity lives.

- **Sign-in** (`resolveExternalUser` → `EnsureAppUserForExternalIdentityTx`)
  treats the identity as *identity-defining*: it derives the app user's primary
  key from `provider + externalUserID` via `deterministicAppUserID` and
  provisions a user record at that ID.
- **Linking** (`linkExternalIdentity`) treats the identity as an *attribute*:
  it calls `AddAccount(accountKey)` on the already-authenticated caller's own
  user record.

The guard sits on the seam. It reads the sign-in model's location — the user
record at the deterministic ID — while the write uses the link model's
location. Linking never creates anything at the deterministic ID, so the guard
probes a record nothing writes.

Two consequences follow, both reachable through the opt-in linking flow that
ADR-adjacent chessraiders decision 0013 describes:

1. **The guard is inert for any identity that has never signed in.** User A
   links a portal identity; nothing is written at the deterministic ID. User B
   links the same identity; the read still returns not-found, the guard passes,
   and both users hold the same account key. Two app users claim one identity
   and nothing detects it.
2. **The link does not make the identity resolvable.** A later sign-in with
   that identity finds nothing at the deterministic ID and provisions a *third*
   user, honouring neither link.

The codebase already has the right shape in three places, each done
differently:

| Provider | Where the mapping lives | Key |
|---|---|---|
| Google | collection `"UserAccountEntry"` | external ID |
| Facebook | collection `"UserFb"` | `appOrPageID:userOrPageScopeID` |
| Telegram | `botUser` record, `SetAppUserID(...)` | platform + bot user ID |
| Portal (CrazyGames, itch.io) | **nowhere** — derived into the user's own ID | — |

Telegram is closest to correct: a record per identity holding an app-user
reference, with `disconnect.go` clearing it via `SetAppUserID("")` so an
identity can be re-bound. But it is a *bot* record, and portal identities are
not bots. `appuser.AccountDataBase` already carries `GetAppUserID()` /
`SetAppUserID()`, and its `AppUserID` field is commented *"intentionally indexed
& do NOT omitempty (so we can find records with empty AppUserID)"* — the
mapping table was anticipated; it was simply never given one home.

## Decision

Every auth provider identity becomes a **keyed record**:

```
auth/{provider}/identities/{externalUserID}
```

holding at minimum `{provider, externalUserID, appUserID}`, with `appUserID`
indexed and empty-queryable.

Two rules make it work:

1. **The uniqueness guard is a keyed `Get`, never a query.** Claiming an
   identity happens in the same transaction that adds the account key to the
   user: read the identity record by its full path; if it exists and points at
   a different app user, refuse; otherwise write both. Unlinking clears
   `appUserID` and leaves the record, mirroring Telegram's `disconnect`.
2. **The leaf collection is always named `identities`**, for every provider.

## Rationale

**The guard must be keyed, because Firestore transactions do not lock query
results.** A transaction gives atomicity on a known document key; it does not
prevent a concurrent insert from satisfying a query you just ran. "Find the
record where provider=X and externalID=Y, refuse if it belongs to someone else"
is therefore not a uniqueness guard — two simultaneous links both read empty and
both write. This single constraint eliminates every shape where the identity is
discovered rather than addressed, and it is exactly the property whose absence
caused the defect.

**The uniform leaf name is what makes the reverse lookup survive new
providers.** "Which identities does this user have?" is needed for account
settings, for unlinking, and for explaining a refused link. Firestore collection
groups are defined by *collection ID*, so per-provider collection names
(`user_google`, `user_fb`) cannot be spanned by one query — you would write one
query per provider and add a line for each new one. That is the same
"list re-derived in a second place" defect this codebase keeps producing, merely
relocated into the data model. With `identities` uniform, a single
collection-group query on `appUserID` answers it forever.

**Putting the provider in the path removes the separator problem rather than
managing it.** A flat `{provider}:{externalUserID}` composite key requires a
separator that appears in neither part — and `itch-io` already contains a
hyphen, while Facebook's identity is itself a colon-joined pair. Here the leaf
ID is just the external user ID, so there is nothing to parse and nothing to
collide.

**The `auth/{provider}` document earns its keep**: per-provider configuration
has a home, security rules become path-scoped, and listing supported providers
is a directory listing rather than a constant in code.

## Declined Alternatives

### Per-provider collections — `user_google/{id}`, or `ext/auth/google/{id}`

Both are valid Firestore paths and both guard correctly by keyed `Get` — the
provider is in the path either way. Declined for the reverse lookup only: the
leaf collection ID differs per provider, so listing one user's identities takes
N queries and a code change per provider. `user_google/{id}` is additionally the
status quo that produced three conventions for three providers.

### Flat collection with a composite key — `authIdentities/{provider}:{id}`

Works, and was the leading candidate for most of the discussion. Declined
because the separator is a permanent hazard for zero benefit once the provider
can live in the path: `itch-io` contains the obvious separator, `:` is already
spoken for by Facebook's own composite, and any parse of the key is a bug
waiting for a provider ID we do not control.

### Identities as a subcollection of the user — `users/{uid}/authIdentities/{...}`

Inverts the problem: the reverse lookup becomes a trivial subcollection listing,
but the guard breaks, because the identity cannot be addressed without already
knowing which user owns it — and not knowing that is precisely what the guard
exists to determine.

### Migrate to `github.com/dal-go/dalgo4auth`

`auth/models4auth/user_google.go` carries a TODO suggesting this. Declined:
the repository contains one commit from 2023-05-24 with a `.gitignore` and a
62-byte README, no Go code, and no tags. There is nothing to migrate to.
Building it is a separate, deliberate effort, not a step in this one.

### Reuse the Telegram `botUser` record for portal identities

Closest working model, and the source of this design. Declined because a bot
user record carries bot-shaped concerns (`BotIDs`, platform user data) that
portal identities do not have, and overloading it would generalise the wrong
type.

## Consequences at Decision Time

- **Two Firestore requirements that fail silently if missed**, both to be
  handled as deployment steps rather than discovered in production:
  - The collection-group index on `identities.appUserID` must be enabled
    **explicitly**. Firestore's automatic single-field indexes are
    collection-scoped, not collection-group-scoped, so the reverse query fails
    at runtime with an index error while passing against an emulator that does
    not enforce it.
  - The `auth/{provider}` parent document must be **written explicitly**.
    Firestore permits a subcollection under a missing document, so without it
    the provider is invisible to a listing of `auth` and there is nowhere to put
    the config.
- **No data migration is required, and that is a temporary property.** The
  owner confirmed on 2026-08-10 that there are no users yet, so the existing
  `"UserAccountEntry"`, `"UserFb"` and `botUser` mappings can be replaced rather
  than migrated, and the portal path can move to a stored mapping rather than a
  derived user ID in a single change. **This window closes with the first real
  account.** One thing to confirm before relying on it: the Telegram bots are
  deployed, so if any carries real users, that provider's move is not free.
- `sneat-go`'s `deterministicAppUserID` stops being the identity's home. It may
  survive as an ID-generation helper, but resolution goes through the mapping.
- The misnamed constant `UserGoogleCollection = "UserAccountEntry"` and its
  misplaced neighbour `UserFacebookCollection` — both currently declared in
  `user_google.go`, with `user_fb.go`'s own accessor commented out — disappear
  with the collections they name.
- Providers stay open-ended: adding one is a new document plus a subcollection,
  with no schema change and no change to the reverse query.

## Observed Consequences

None observed yet. As of 2026-08-10 this decision is Accepted but not yet
implemented.

## Affected Features

None at this time.

## Open Questions

*(No equivalent section exists in the Decision format; kept as its own section
because the source ADR carries open questions that must survive the port.)*

- Whether Telegram moves in the same change as the portal providers, or after —
  it is the only provider whose current mapping already works.
- Whether `deterministicAppUserID` is retired outright or kept for ID generation.

---
*This document follows the https://specscore.md/decision-specification*
