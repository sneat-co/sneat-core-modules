# Dormant product delegation checkpoint

`facade4oauth.NewProductService` and `api4oauth.NewProductHandler` are additive,
explicit constructors. Existing service/route registration remains legacy.
No production host mounts the product handler as part of this change.

The product issuer uses `/product-delegation/v1` and the existing OAuth suffixes
under that base path. Both device and authorization-code exchange use a
canonical `pd1_` credential containing 32 CSPRNG bytes. Its complete prefixed
value is hashed with SHA-256, encoded as lowercase hex by the shared
`sneatauth.ProductDelegationDigest` helper. Only its digest and typed binding
are persisted at `ext/auth/productDelegations/{digest}`.

New source records retain family, issuer and Firebase project. Tenants are
refused. Each service refuses the other family's sources. The v1 service has
no Firebase token issuer and no refresh-token protocol. The provisional
maximum credential lifetime is one hour; source/code polling expiry is separate.

Exchange generates one candidate before transaction callbacks. The store
atomically consumes the approved source and creates its unique credential.
Callback retries reuse the candidate. Only a known successful commit returns
the bearer. If the commit or HTTP response is lost, a later exchange finds the
consumed source and requires browser authorization again. It never recovers
or creates a second bearer for that approval. An undelivered committed
credential remains bounded by its original expiry and revocation.

Userinfo requires current, active state and preserves family/project facts.
Revoke deliberately accepts expired, already revoked and unknown canonical
product credentials without conferring access. Store failures remain errors;
there is no Firebase exchange, refresh or revocation fallback.

The injected Firebase identity verifier is a trusted host port. The service
checks its realm and original timestamps, but those facts alone do not prove
independent human consent or repair legacy account factors. No eligibility
record, operator boolean, protected decision route or recovery mechanism is
implemented here. Production mounting remains gated on independent recovery,
route policy, compatible clients and reviewed cutover evidence.

Tests use a contention-aware in-memory DALgo database and fixture identity
facts. They prove protocol/state behavior, not Firebase signature verification,
deployed Firestore behavior, production migration or end-to-end MVP acceptance.
