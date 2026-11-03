# Replayable Invitus — independent R1 source review

**Review by gpt-6-astra@codex@/root/astra_specs_plan_r1**

Reviewed base: fa4d1b7328e83b7e720082a357ab1a052852520f plus the six uncommitted files below, in `/Users/alex/projects/.worktrees/ibetican-goal-creation/github.com/sneat-co/sneat-core-modules`. This is a provider-source milestone, not publication, consumer enablement or complete goal delivery. Review was read-only; no tests or builds were rerun. Elapsed review time and cost are unavailable.

## Findings

**Major (1): existing inline delivery breaks equal-request recovery.** `invitus/facade4invitus/reserved_mass_invite.go:83` compares `massInviteBinding`; at lines100–116 that function clears MessageID but retains InlineMessageID. Existing `invitus/facade4invitus/set_inviite_status.go:64–66` records InlineMessageID as part of the successful delivery/status transition. Reproduction: create a reserved pending mass invite with empty InlineMessageID; call the existing Service.SetInviteStatus(Pending, Sent, WithInlineMessageID("delivered-inline-id")); retry CreateMassInviteWithID with the original request. Authorization can succeed, yet comparison returns ErrReservedInviteConflict because the delivery-assigned field differs. The original envelope remains safe, but the advertised unknown-reply recovery fails after legitimate delivery. Exclude this mutable delivery field from binding, retain the stored value in the returned record, and add a regression using the real status method followed by exact replay. This contradicts the capability acceptance criterion promising recovery after delivery changes.

No additional blockers or minors found in this bounded pass.

## Assessment and evidence

The shared authorization body preserves trusted inviter normalization and current Space membership, role ceiling and product-gate checks before occupied-ID admission. Empty reserved ID delegates to the original fresh allocation path; the HTTP DTO is unchanged. The new API suppresses acknowledgements when the transaction reports failure, and immutable authority, recipient, target and expiry fields remain compared. Entropy generation and shape admission are correctly distinguished; timestamp precision is rejected rather than silently changed. This does not establish exactly-once notification delivery.

Inspected focused final test log reports PASS (package coverage12.5% is focused, not a whole-package coverage claim). The actual Firestore-emulator log reports TestReservedInviteFirestoreEmulatorOneEnvelope PASS in5.247s, including committed-but-lost reply recovery, competing equal/different insertions and terminal-state preservation. Its source uses actual SDK/DAL storage and compares SDK snapshot data before/after recovery. These are author-run local emulator results, not production IAM/provider or full authenticated consumer proof. The existing Space authorization scenarios are unit fixtures. Parent confirmed the emulator process terminated successfully and the owned container was removed; this review did not independently rerun Docker inventory. Existing broad Invitus regression success is author-reported; no full-suite rerun was performed here.

The spec accurately leaves consumer durable reservation, version/expiry codec roundtrip, referee consent, publication and actual host/browser journey open. The untracked lifecycle lock is not included in the source binding. Approval is withheld only for the concrete replay defect above, not for those explicitly future consumer gates.

## Exact source binding

Manifest `invitus-reserved-source-r1.json` SHA256: `2a4116eead1874689c5c21e075fa483e799a09ed476b003267f229d158952fa6`. All six current file hashes independently matched:

- `invitus/facade4invitus/create_mass_invite.go`: `0ab969f9834dd6ed062a143c8bee9a87d47ed2371a0bff06fb7beaeb35587d22`
- `invitus/facade4invitus/reserved_mass_invite.go`: `4fabaf7399c03f938bd1f0c2f4048de422529769864e486c8b0fc652f18f41fe`
- `invitus/facade4invitus/reserved_mass_invite_test.go`: `ca9f85a22024c71a09890d7525c23f180c0576935cd18ca1c1ab09cd3449c2e4`
- `invitus/facade4invitus/reserved_mass_invite_firestore_integration_test.go`: `4881bc26df299e2097bc1af1617e78623b2cf8a96c628ebbfcb280a8742ddf96`
- `spec/features/replayable-mass-invites/README.md`: `eed031754e616558026ed7fea666dd4185c0ce773d301d58dffdcf39ff0f8419`
- `spec/features/README.md`: `44e9ca40b4a1895e8fd59e407da130f6737c4e6801efbcc9d9da26cfb2882077`

VERDICT: blockers=0 majors=1 minors=0 land=no
