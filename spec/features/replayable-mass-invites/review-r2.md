# Replayable Invitus — R2 corrective review

**Review by gpt-6-astra@codex@/root/astra_specs_plan_r1**

Reviewed base: `fa4d1b7328e83b7e720082a357ab1a052852520f` plus the seven frozen files below in the ibetican-goal-creation sneat-core-modules worktree. This binds uncommitted source, not a new committed head. Read-only source/evidence review; no tests, builds or provider actions executed. Elapsed time and cost unavailable.

R1 major closed; no remaining findings in this provider slice. At `invitus/facade4invitus/reserved_mass_invite.go:107`, comparison now additionally excludes InlineMessageID, the delivery field written by the existing status API. The stored record remains untouched and is returned intact. Immutable recipient/authority/target/expiry fields remain bound, and current authorization remains shared with fresh creation.

The new unit regression invokes actual SetInviteStatus(Pending, Sent, WithInlineMessageID), then retries the original request and compares the returned record with a cold read. The Firestore integration regression performs that same sequence and independently compares SDK snapshot.Data() before and after replay, including the saved inline ID. This closes the reported lifecycle recovery failure rather than bypassing the original comparison or resetting delivery state.

Inspected `invitus-inline-replay-red.log` shows the expected pre-fix conflict; `invitus-inline-replay-green.log` reports focused PASS. `invitus-emulator/qualification-r2.log` reports actual integration PASS in5.934s, including equal/different concurrent insert cases. These are author-run local SDK/DAL/emulator results; the reviewer did not rerun them. Broad Invitus regressions and vet were run before the one-field correction, as disclosed; the focused and emulator results follow it. The focused package coverage15.1% is not a whole-module coverage claim.

The sole CI change adds the exact TestReservedInviteFirestoreEmulatorOneEnvelope name to the existing anchored alternation. The existing command already includes the invitus facade package, integration build tag, uncached invocation and owned Firestore emulator; GCLOUD_PROJECT is a demo project. Prior selected tests and workflow guards remain unchanged. This is correct source wiring, not evidence that the new hosted CI job has already passed.

The feature Qualification record correctly distinguishes provider source/local emulator proof from production IAM/rules, consumer reservations, versioned expiry/target roundtrip, notification delivery and the full authenticated friend journey. No source issue requires delaying provider publication after normal exact-head CI and release gates; consumer/app enablement remains separately gated. No financial behavior or other product changes are approved by this report.

## Source binding

Manifest SHA256: `e1209065df4e03b502a797d806066f4fa7ea7099e39922d8a85a6056a656697d`.
All seven bytes-on-disk SHA256 values independently matched the supplied manifest:

- `invitus/facade4invitus/create_mass_invite.go`: `0ab969f9834dd6ed062a143c8bee9a87d47ed2371a0bff06fb7beaeb35587d22`
- `invitus/facade4invitus/reserved_mass_invite.go`: `e3d710199bb819ff8f90f258de7c7d8d96e7881b594e8ed0fe45265deb50306d`
- `invitus/facade4invitus/reserved_mass_invite_test.go`: `7cd70542e0fb6f8a9e9879fd07c96f1499f7b807f2d377b5db2defa70daa778e`
- `invitus/facade4invitus/reserved_mass_invite_firestore_integration_test.go`: `c33fa78b9c702f84cfebc681a4a713a1cc2cb24f3d588ff1c171846f6c09aa32`
- `spec/features/replayable-mass-invites/README.md`: `9e3e0d2507ef3a824636367092b63012656bb68af882f15d87e914f43e8f4328`
- `spec/features/README.md`: `44e9ca40b4a1895e8fd59e407da130f6737c4e6801efbcc9d9da26cfb2882077`
- `.github/workflows/ci.yml`: `2f61aa83218dc7740aa1210b0fbc6f8254b8a317f0b4da0a350765fd825cabbd`

VERDICT: blockers=0 majors=0 minors=0 land=yes
