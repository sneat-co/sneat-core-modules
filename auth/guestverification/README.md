# Account-free channel verification producer

This server-only producer implements the reviewed ImproveIt participation R3
shared-auth stage. It changes no existing signup, OAuth, Firebase identity,
default route, email queue or user-account behavior. It mounts no HTTP route.
ImproveIt owns consent, guest linkage/capability custody and operation policy;
Host's guest HTTP transport remains an independent held integration.

`New` requires a DAL database, current owning authenticator, floor reader and
operator. The authenticator must derive `Binding` from a genuine credential and
physical request, rereading current app/native/route/policy/installation custody
inside the supplied read session. It must reject public JSON facts and return
the same stable logical `Custody` on demonstrated same-session renewal. A fresh
session verifying an alias recovers its canonical subject but gets fresh Visitor
custody; equal contact never transfers another Visitor's conversation or consent.
Signed contact custody is the genuine current UID. No anonymous Firebase user
counts as a signed account. `Binding.ContactUntil` is the separately current app
retention ceiling (guest: also its absolute custody deadline), not an identity
expiry. This package does not implement or infer the consumer's consent.

Consumers import only `auth/contract4guestverification` and receive its `Producer`
interface from the application composition root. Use `Producer.Run` and contract
`Attempt`/opaque `PreparedPlan` for same-database composition; no consuming
extension needs the implementation's Service, Attempt or Plan types. The owning
Service.Transact remains an implementation seam. Prepare all consumer reads and
one auth command, then Apply and the consumer's prepared Set/Delete writes.
The exposed native-compatible transaction permits keyed Get/GetMulti and
Set/SetMulti/Delete/DeleteMulti; implicit updates/inserts/query readers are refused
so no helper can perform a hidden read after writes. Plans cannot be copied into
another attempt/database or applied twice; a matching public plan-version marker
cannot bypass the owning concrete-plan/attempt check. Publish results only after
known commit success. Convenience Begin/Resend/Confirm enforce this ordering.
An uncertain commit never sends an OTP: an exact retry recovers its receipt;
explicit resend after cooldown consumes another bounded send attempt.

For a new successful confirmation, `PreparedProof` gives the consumer trusted
authority to prepare linkage in that transaction. An exact accepted retry returns
original Outcome/ProofID plus `Replayed` and a separate safe `Current` snapshot;
it exposes no PreparedProof. The consumer recovers its own accepted receipt and
does not attach/increment/grant again, including after the original attachment
advanced generation or later withdrawal/replacement changed it. Source Current
is observed during preparation; the consumer assembles its own committed
consent/generation result. Current proof availability never grants consent.

Both email and phone implement the same real one-use eight-digit OTP algorithm,
10-minute deadline, five wrong attempts, three sends/60-second cooldown, stable
typed aliases and atomic subject allocation. Identity establishment/recovery can
use either channel with no requirement to supply the other. Current proof reads
recheck selected real proof, subject/session, generation, time, target and current
qualified channel. Begin/send success is not proof; verify_contact creates no
guest identity and no consent. Provider destinations/code bodies are encrypted
or ephemeral and never logged, queued as ordinary mail, returned in DTOs or used
as document IDs. Code verifiers are keyed; email and phone alias namespaces are
distinct. Account linking/merging or cross-channel human deduplication is absent.

For an existing subject, establish_identity recovers only an already-linked
alias. Adding an alias uses link_identity_channel, capturing subject/identity
generation and rechecking a current selected qualified proof at both begin and
consume. Before any new contact resend/decryption, current contact generation,
slot, value generation and expiry are reread. Withdrawal/replacement cannot send
again to an old destination. Already-linked phone reproof requires no email.
Pending identity resends/consumes and exact recovery also recheck current
IdentityAllowed remediation permission; the genuine identity fact remains
separate from that operation permission and from contact requirements.

The real email adapter is existing go-core `emails.Client`. Phone requires a real
`PhoneCodeDelivery` and independently qualified `Floor.PhoneQualified`; no Firebase
SMS API is invented. Owning fake-provider round trips prove the phone algorithm,
not production phone readiness. Email-first source publication does not complete
the mandatory phone/contact matrix or the whole participation feature.

All records live under existing `ext/auth/guestVerificationRealms/<realm>`:
aliases, subjects, sessions, proofs, challenges, contactValues, contactSlots,
receipts, limits, scopeRetirements, custodyRetirements, maintenance/floor and the
immutable versioned maintenance/lineage anchor.
All are server-private. Require actual broad-grant Firebase exclusions before
installing privacy readiness; the adjacent fragment is not deployed proof.
Index scoped envelope `id` and `expiresAt`; exclude payload `json` and all secret
fields. No raw contact index, collection-group scan, trigger or TTL is required.
Floor reader/writer/privacy/lifecycle/cleanup/replica fields are independent.
`DALFloorReader` rereads the actual operator-installed floor every action;
`InstallFloor` is an operator generation CAS. Driver qualification and deployment
evidence are the operator's responsibility, never derived from this source or
an owner/browser ready flag. In TEST and LIVE use separate realms and keys.

Bootstrap atomically anchors issuer and nonsecret stable alias/code-key
fingerprints. Current admissions and lifecycle operations compare lineage in
the same transaction. Accidental drift fails closed before using alias, receipt
or retirement namespaces. This version has no reset bypass. A future explicitly
qualified versioned dual-alias migration may advance lineage while preserving
canonical subjects/receipts/nonreuse; ordinary supported envelope-key rotation
remains independent.

Rotation constructs a new service with the unchanged stable AliasKey/CodeKey,
new active encryption key and all still-needed retiring encryption keys. Advance
the shared floor generation/ActiveKey only after compatible readers/writers and
privacy/lifecycle are installed; old-active binaries then refuse writes. Retain
old encryption keys through the maximum old session/receipt horizon (24 hours +
72 hours), including any longer-lived signed contact value encrypted by them.
Do not retire a key while any mutable retained value needs it. Drain sets Writers
false under operator CAS, retaining Readers/privacy/lifecycle/cleanup/keys until
all outstanding challenges become terminal/expired. Rollback cannot remove
readers for already written formats. Same subject identity/alias keys never rotate
implicitly with transport or envelope keys.

Operator `Revoke` uses exact scope and generation CAS for proof/session/subject
or permanent scope retirement. Aliases/subjects and closed-custody/scope markers
are nonreusable. `Sweep` is realm-scoped, closed-collection, at most100 records and
2000ms, with confidential collection/floor-generation/10-minute-bound cursors.
It first commits denial/redaction, then deletes expired finite records on a later
pass; permanent alias/subject/nonreuse markers remain. It creates no daemon and
does not authorize production deletion. Contact consent records and their longer
semantic receipts remain consumer-owned and must follow R3's mutable-parent
lifetime; this producer's signed contact slot/receipt tombstones are retained.

Signed contact retention maintenance uses the current exact signed slot and an
operator-authorized transaction. The product reads its current AppRef, linkage
and monotonic effective deadline or retirement in the same attempt. The contact
value envelope can carry an earlier deadline while the original contact expiry
and generation stay immutable for replay. A future shortening preserves the
ciphertext through the effective deadline and caps its terminal status marker.
A due trim or proved scope retirement redacts the collected ciphertext and the
marker together. The existing scoped value sweep redacts at the stored cutoff
on its next pass. The signed slot continues to fence replacement and reuse.

Signed proof reads and OTP preparation check the effective deadline. New signed
challenges and proofs cap their expiry there. Provider delivery rechecks the
exact contact, scope and session after commit. Existing challenge destinations
are independently encrypted and become due for redaction at their original
challenge deadline, at most ten minutes after creation. The scoped challenge
sweep performs that redaction. Shortening the collected value does not rewrite
older challenge rows. Enable maintenance only after the product has fenced
policy shortening and every deployed reader, writer and sweeper honors the
earlier envelope deadline.

Tests use actual protected DALgo transactions and fake delivery providers. They
must not be described as publication, actual channel delivery, deployed privacy,
held transport approval, genuine signed/guest acceptance or full feature proof.
The existing pinned Firestore-emulator CI job additionally runs
`TestGuestVerificationFirestoreAtomicContactReplay` under `integration`: exact
demo/loopback target guards precede client creation, proof plus consumer linkage
commit atomically, lost-ack replay has no extra effect, and two real native
contenders commit one additional linkage/proof. Local compile-only checks do not
establish that native execution; its actual CI result remains a release gate.
