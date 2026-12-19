---
format: https://specscore.org/feature-specification
status: Approved
---

# Feature: Invite Gift

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-gift?op=explore) | [Edit](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-gift?op=edit) | [Ask question](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-gift?op=ask) | [Request change](https://specscore.studio/app/github.com/sneat-co/sneat-core-modules/spec/features/invite-gift?op=request-change) |
**Status:** Approved
**Source Ideas:** —

## Summary

A product-owned Invitus invite can carry a money gift. Each person who accepts
it gets the gift once, as a promo credit in the product wallet of their
Personal Space, in the same transaction that records the acceptance.

## Problem

Products need vouchers that hold money, for example a €15 credit for a pilot
QnAStage host. Founder, 2026-11-14, verbatim: "Voucher code should be invitus
invite and the invite can be extended with extension data so it can hold
monetary value and whatever is needed." Today an invite can carry a discount
or a free-show grant, but no money.

## Storage (approved)

One optional field on the existing invite document
`ext/invitus/invites/{inviteID}` (`dbo4invitus.InviteDbo`):

```
gift: {                      # optional; most invites have none
  currency:    "EUR",
  amountMinor: 1500,         # €15.00; must be between €0.01 and €100
  expiresDays: 90            # optional: the credit expires 90 days after it's claimed
}
```

No other new storage. The credit is a promo credit in the Paymentus wallet of
the accepter's Personal Space (`spaces/{spaceID}/ext/paymentus/wallets/{product}:{CUR}`,
founder ruling 2026-12-05 "Yes, let put wallets and history under space"; it
replaced the profile wallet approved on 2026-11-27), with idempotency key
`invitus:gift:{inviteID}`, so a person gets a given gift at most once.

Founder approval, 2026-11-28, verbatim, in answer to "Do you approve this one
optional field on the existing invite document, `ext/invitus/invites/{inviteID}`?":
"Yes, approved."

## Behavior

1. **Shape.** `dbo4invitus.InviteGift{Currency string; AmountMinor int;
   ExpiresDays int}` is `InviteDbo.Gift *InviteGift` (`gift`, omitempty).
   Validation: `Currency` is `EUR` (the only currency for now, so the €100
   cap is exact); `1 <= AmountMinor <= 10000`; `0 <= ExpiresDays <= 365`
   (0 = never expires).
2. **Who can attach a gift.** `InviteDbo.Validate` refuses a gift unless the
   invite is a mass invite of a product-owned target type
   (`IsProductOwnedTargetType`) that the generic claim accepts (not a referral,
   discount or free-show code, which `claimInviteTx` refuses). Product-owned
   types are minted only in process through `CreateMassInviteWithID`, so the
   public create routes cannot attach a gift. `CreateMassInviteWithID` carries
   the gift through unchanged, and a reserved-ID replay treats it as an
   immutable field: a different gift is `ErrReservedInviteConflict`. A gifted
   invite must have `Limit >= 1`: an unlimited link would be a bearer token
   for money, collectable on as many accounts as someone creates.
3. **Grant on accept.** In `claimInviteTx`, a first acceptance (operation
   `accept`, user not yet in `AcceptedByUserIDs`) of an invite with a gift
   calls the installed gift granter after every claim read and before any
   claim write. The existing `Limit` check runs first, so a gift is granted
   at most `Limit` times. The granter grants a promo credit of
   `AmountMinor` in `Currency`, source `invite`, idempotency key
   `invitus:gift:{inviteID}`, expiring `ExpiresDays` days after the claim time
   (none when 0). Invite and credit commit together or not at all. Only
   `ClaimInvite` grants: a product must accept a gifted invite through it,
   never by recording the acceptance in its own transaction. The claimant must
   have a user record; otherwise the accept fails.
3a. **Gift space prepared before the transaction.** At launch money moves
   only through the accepter's Personal Space (founder ruling R-A,
   2026-12-05). Resolving it may create it, which needs its own transaction,
   so `ClaimInvite` resolves it before it opens the claim transaction: it
   reads the invite outside the transaction and, only when the claim may
   grant (an `accept` by a user not yet in `AcceptedByUserIDs`, of a gifted
   mass invite with a product, with a granter installed), calls the installed
   `InviteGiftSpaceResolver`. A decline, a repeat acceptance, an invite
   without a gift, and a claim already refused on the pre-read skip it.
   Resolution may provision the user's Personal Space even when the claim is
   then refused (for example another user takes the last slot meanwhile);
   that is intended, as a user gets one at their first money event anyway.
   The granter receives the space as `InviteGiftGrant.GiftSpaceID` and must
   re-read and verify it inside the claim transaction before any write. The
   transaction stays authoritative: each attempt checks the invite, including
   its expiry, at the attempt's own time after reading it; if it finds a gift
   to grant and no space was prepared, it refuses
   (`ErrInviteGiftSpaceNotPrepared`) and never resolves inside.
4. **Once per person.** A repeat accept by a user already in
   `AcceptedByUserIDs` does not call the granter, and a limited invite refuses
   a decline after acceptance (`ErrInviteAlreadyAccepted`), so the slot and the
   credit stay. Should a second grant ever be attempted, it hits the existing
   idempotency record and is a successful no-op, not an error. The gift depends
   only on whether this user accepted before, never on the invite's overall
   status.
5. **Fail closed.** If an invite has a gift and no granter is installed, the
   accept is refused with an error and nothing is written. The same holds when
   no gift space resolver is installed
   (`ErrInviteGiftSpaceResolverNotInstalled`) or it fails or returns no space;
   without a granter the resolver is not called. A declined invite
   is never granted. A granter error (for example the wallet already holds
   `MaxPromoCreditsPerCurrency` credits) aborts the claim. A gift found on a
   non-mass invite (a damaged record) refuses the accept
   (`ErrInviteGiftOnNonMassInvite`).
6. **Ports, not imports.** Invitus never imports the wallet. It declares
   `facade4invitus.InviteGiftGranter` and `SetInviteGiftGranter` (nil, the
   default, is "not installed"). The request type the granter receives lives
   in `contract4invitus`, so the wallet implements it importing only that
   contract. The host (sneat-go wiring) installs the wallet's implementation
   (Paymentus). Invitus also declares `InviteGiftSpaceResolver` and
   `SetInviteGiftSpaceResolver`; the core composition root (`CoreExtensions`)
   installs `facade4auth.ResolvePersonalSpace`, because invitus cannot import
   `facade4auth` itself.
   The granter returns an after-commit function that logs pruned promo
   credits; `ClaimInvite` runs it only after the transaction commits.
7. **A credit is not cash.** It is spendable on purchases only, never
   withdrawable and never refundable to a card; the existing promo-credit
   rules already guarantee this.

## Acceptance Criteria

- AC1: Validate accepts a valid gift on each generic-claimable product-owned
  mass type, and refuses: a gift on a personal invite, on a non-product-owned
  type, on a referral, discount or free-show type; currency other than `EUR`;
  amount 0, negative or 10001; expiresDays negative or 366; `Limit` below 1.
- AC2: Accepting a gifted single-use invite grants exactly one credit of the
  right amount, currency, source and expiry, and marks the invite accepted, in
  one transaction.
- AC3: A second user accepting a gifted `Limit: 1` invite is refused and gets
  no credit.
- AC4: A gifted `Limit: 3` invite grants three different users one credit each;
  a fourth is refused.
- AC5: A repeat accept by the same user grants nothing more; a decline after
  acceptance is refused and the credit stays; a wallet replay is a no-op.
- AC6: With no granter installed, accepting a gifted invite fails and writes
  nothing; accepting an invite without a gift is unaffected.
- AC7: A granter error, or a failure after the wallet wrote (for example the
  referral write), leaves the invite and the wallet unchanged.
- AC8: Every read in the claim transaction precedes every write, including the
  wallet's (asserted in a test with a transaction double that fails on a read
  after a write).
- AC9: The after-commit function runs once after commit, and never when the
  transaction fails.
- AC10: A reserved-ID replay with a different gift is `ErrReservedInviteConflict`.
- AC11: All new and changed Go code is 100% covered.
- AC12: The accepter's Personal Space is resolved before the claim
  transaction opens and passed to the granter as `GiftSpaceID`
  (`TestClaimPassesPreparedGiftSpace`); a decline, repeat acceptance or
  ungifted invite never resolves; a missing or failing resolver, or a
  transaction that finds a gift with no prepared space, refuses and writes
  nothing; a claim refused after resolution (the last slot taken, or the
  invite expired meanwhile) grants no gift and records no acceptance.

## Open Questions

- OQ1 (agent choice, founder may overrule): the approved shape allows any
  currency up to "€100". This build accepts EUR only and caps `expiresDays`
  at 365 days. Should other currencies or longer expiries be allowed?
- OQ2 (agent choice, founder may overrule): a gifted invite needs a limit of
  at least 1, but there is no cap on the limit itself, so a product could mint
  one link worth Limit × amount. Should there be a ceiling on one invite's total
  (for example €1,000)?

## Out of Scope

- Currencies other than EUR.
- Any UI or product that mints gifted invites (each product does that itself).
- Clawing back a gift.

---
*This document follows the https://specscore.org/feature-specification*
