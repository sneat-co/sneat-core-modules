# Feature Specification: Native Account Identity Guard (T07 Bounded Slice)

## Overview
This specification details the opt-in trusted-composition external UID guard introduced in GoCore v0.78.0 and wired into `sneat-core-modules` (T07/P19 slice).

When configured, the guard strictly prevents externally presented or linked credentials from binding to, adopting, or operating upon reserved external UIDs.

## Opt-In Setup and Policy Lifecycle
- **Unconfigured Default**: A process without an installed policy operates in legacy unconfigured mode (no external UIDs are reserved; ordinary behavior is preserved).
- **Trusted Composition Installation**: The application entrypoint or composition layer calls `accountguard.InstallPolicy(policy *sneatauth.ReservedExternalUIDPolicy)`.
- **Validation**:
  - Explicit `nil` or zero-value policy installation fails closed with `sneatauth.ErrInvalidExternalAuthConfig`.
  - Same-pointer installation is idempotent.
  - A different policy pointer is rejected with an error wrapping `sneatauth.ErrInvalidExternalAuthConfig` and cannot replace or clear an existing policy.
- **Immutability & Safety**:
  - No exported reset, disable, backdoor, HTTP header, request DTO, environment variable, or administrative bypass exists.
  - Isolated instances (`accountguard.NewHolder()`) allow testing installation and concurrency without modifying global state.
  - No runtime policy is automatically installed by library import.

## Exact Covered Paths
1. **User Creation & Initialization**:
   - `auth/facade4auth.CreateUserRecords`: Checks actor UID before reading auth user info or running workers.
   - `auth/facade4auth.CreateUserRecordsForApp`: Guards target and actor UIDs before catalog app registration.
   - `auth/facade4auth.CreateUserRecordsFromClient`: Untrusted client body claims guarded before processing.
   - `auth/facade4auth.CreateUserRecordsTxWorker` and `CreateUserRecordsTxWorkerForApp`: Guards target `params.User.ID` and resolved `userInfo.UID` before record creation, spaces initialization, or registration events.
   - `userus/api4userus.httpInitUserRecordForApp`: HTTP boundary verifies and guards actor UID before request body parsing and before invoking the `createUserRecordsFromClient` callback override.
2. **Personal Space Resolution**:
   - `auth/facade4auth.ResolvePersonalSpace`: Guards actor UID before transaction resolution and post-commit owner verification.
   - `auth/facade4auth.preparePersonalBootstrap`: Guards actor UID and resolved auth principal UID before constructing bootstrap creation DTOs.
   - `auth/facade4auth.resolvePersonalSpaceTx`: Guards `params.User.ID` inside the worker transaction across existing, missing, and bootstrap user paths.
3. **Enterprise Single Sign-On (SSO)**:
   - `auth/sso/facade4sso.Service.completeLogin`: Guards linked identity UID, `FindByEmail` results, and `Users.Create` results before calling `LinkExternalIdentity`, `Ensure`, or `EnsureMember`. Empty lookup results correctly branch to user creation rather than being treated as valid required identities. Blank or malformed created IDs are rejected.
   - `auth/sso/facade4sso.Service.Exchange`: Guards persisted `exchange.UserID` before minting custom tokens.
   - `auth/sso/dal4sso.Store.LinkExternalIdentity`: Guards input UID and stored UID inside transactional retry.
   - `auth/sso/dal4sso.Store.ConsumeExchange`: Guards persisted UID inside transaction before deleting single-use exchange record.
4. **User Merges**:
   - Direct lifecycle entries: `ProposeMerge`, `ConfirmMerge`, `AbortMerge`, `ExecuteMerge`, and `WriteMergeAudit` guard both user IDs early, including equal-ID and idempotent branches, prior to native mutations.
   - `ProposeMerge`, `ConfirmMerge`, `AbortMerge`, and `ExecuteMerge` recheck stored proposal `UserA` and `UserB` fields within the owning transaction before state transitions.

## Given / When / Then Scenarios

### Scenario 1: Propose Merge with Reserved Actor UID
- **Given**: A reserved external UID policy reserving UID `"reserved-sys-01"` is installed.
- **When**: An actor attempts to propose a merge with `userID1 = "reserved-sys-01"`.
- **Then**: `ProposeMerge` immediately returns an error satisfying `errors.Is(err, sneatauth.ErrReservedExternalUID)` without initiating a database transaction or executing native writes.

### Scenario 2: Equal-ID Merge Request with Reserved UID
- **Given**: A policy reserving `"admin-service"` is installed.
- **When**: A caller submits a merge proposal with `userID1 = "admin-service"` and `userID2 = "admin-service"`.
- **Then**: The call is rejected with `sneatauth.ErrReservedExternalUID` before any bad-request self-merge validation occurs.

### Scenario 3: SSO Login Resulting in Reserved UID Creation
- **Given**: A policy reserving `"reserved-tenant-user"` is installed.
- **When**: An IdP user completes SSO login, is not previously linked, and the directory's `Create` callback returns `"reserved-tenant-user"`.
- **Then**: `completeLogin` rejects the result with `sneatauth.ErrReservedExternalUID`, refusing to link the external identity or issue an exchange token, without claiming prior rollback of opaque effects.

### Scenario 4: HTTP User Init Callback Override with Reserved Token
- **Given**: A policy reserving `"root-user"` is installed and a custom `createUserRecordsFromClient` mock callback is configured.
- **When**: An HTTP request authenticated as `"root-user"` reaches `httpInitUserRecord`.
- **Then**: The handler rejects the request before invoking the callback, leaving callback invocation counters at 0.

## Explicit Limits & Remaining Unclosed Slices
This change implements **only** the bounded T07/P19 slice described above. The following remain unclosed and are deferred to follow-up slices:
- Legacy authentication endpoints (legacy auth code/PIN, legacy email confirmation, disconnect flows).
- OAuth credential linking and provider disconnection outside the guarded SSO service.
- Password reset, recovery tokens, and email change verification flows.
- Product authority and permission claim boundaries (`contract4authority` authority principals are not modified by this change).
- Custom storage adapters and direct/raw SDK bypass paths outside the guarded facades.
- Firestore native security rules, native system bootstrap mechanics, and human consent/privacy workflows.
- CM activation: No global P19/R2 completeness or automated runtime activation is claimed. Future composition must bind the matching policy into both Host and Core prior to exposure.
