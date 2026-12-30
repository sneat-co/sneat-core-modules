# Currency defaults for Sneat and connected assistants

Draft for review. An event follows the Space in which it was saved.

## Resolve the currency

1. Keep an explicit event currency, including a draft selection after reload. Pin the displayed currency as soon as the person starts to enter an amount. Reloading defaults never reinterprets the amount or clears a manual override.
2. Use `spaces/{spaceID}.primaryCurrency`, then `users/{uid}.primaryCurrency`. `lastCurrencies` remains a history of recent choices.
3. If both primary currencies are empty, suggest the first usable tender from the selected Space's `countryID`, then the user's `countryID`. A known country with no supported tender still allows the other country to supply a suggestion. The pinned, [embedded Unicode CLDR data](../../userus/internal/currencytender/README.md) supplies date-effective tenders recognized by the shared money package. Let the person confirm or change the proposed code.
4. If neither country is known, ask once in the current setup when a currency is needed. Offer a country picker, **Choose currency**, and **Skip**. Country selection supplies a suggestion and saves no preference. If a country is already known and no supported tender is available, offer manual currency selection.

If the choice or suggestion is unsupported, explain the supported options and allow manual selection or skipping. Preserve the existing preference and entered amount. Currency selection performs no conversion.

## Registration and assistant onboarding

Keep Sneat's post-sign-in country selector. Once country is available, offer **Use {currency} as my default** with an override. A profile can use recognized active ISO tender such as BRL. Only the saved-event card limits the choice to EUR, GBP, and USD. Changing an existing primary currency requires an explicit preference edit.

Offer the same choice on the trusted Sneat consent page. The preference action uses the authenticated browser session to confirm one validated currency for its user. **Allow access**, **Skip**, and closing the page leave the profile as it was. Keep an onboarding country answer local to setup so it never propagates to Spaces or contacts. The connection grant carries no preference write authority. Space-wide edits require a separately authorized Space settings action.

Bind confirmation to the active authenticated user's ID and the existing user record revision `v` displayed at review. Check both in the transaction before changing `primaryCurrency` and advancing the revision. Reject a missing, inactive or merged profile. A repeated request for the value already stored succeeds without a write after authorization. A retry after the preference went from A to B and back to A requires fresh confirmation because the revision advanced. Switching accounts invalidates any confirmation rendered for the previous account. A country change advances the same revision in one transaction. An earlier currency confirmation stays stale even if the country later returns to its original value.

## Saved event card

After saving the event, show participant and expected-cost controls without another chat turn. Participants can go straight to review. **No cost** or **Skip** leaves expected cost unset. Keep the suggested currency separate from draft state so a preselected currency still allows a participants-only save. For a cost, accept a positive total in EUR, GBP, or USD within the existing exact minor-unit limits for one eligible occurrence.

Resolve defaults for the grant owner and exact authorized event Space. Send the suggestion and source label in private card data. Keep raw country and profile data out of model responses, grants and receipts. The transaction still checks Calendar edit and general write. Participant changes also require Contacts read.

The review shows the exact amount and currency. Save proof binds them to the event, account, Space, review state and request ID. Receipt recovery and retries use those same values even if a default changes. Stale or expired changes need fresh review. The estimate is a Calendar fact. [Paymentus scope of ownership](https://github.com/sneat-co/paymentus/blob/main/spec/features/wallet-money-movements/README.md#scope-of-ownership)

## Read and write cost

- Registration can reuse an authenticated user snapshot that includes the revision after saving the country. Otherwise, a fresh authenticated GET for the currency review adds one keyed user read and one round trip. Loading the optional currency step on the assistant consent page takes one keyed user read for the active user and revision. Country inference uses the local lookup.
- Calendarius reads Space, event and day records by key as needed. Reuse its authorized Space snapshot and first verify that the card can offer a cost. Only when the Space primary currency and a trusted user snapshot are both absent, load the grant owner's user record by key. That adds one billed document read and one round trip. A Space primary currency, unavailable cost setup, participant-only review and receipt retries need no currency lookup.
- Opening, suggesting, skipping or reviewing writes no preference. An explicit profile confirmation takes one keyed user read and at most one field update per transaction attempt. Event saves use the existing reviewed write and receipt. The design reuses existing fields and requires no migration, grant copy, index or new stored record.
