# Currency tender data

`currencyData.json` and `LICENSE` are verbatim from Unicode CLDR JSON
49.1.0 at commit `72ac80309c11b63a0a67f64211ac10274fa49bf7`, distributed
under the Unicode License v3. The lookup uses the
territory tender intervals and their published order, intersected with codes
recognized by `github.com/crediterra/money`. Use the UTC civil date as the
reference for suggestions and profile validation. Date-only end dates are
inclusive. No exchange rates or network lookup are used.
[Data source](https://github.com/unicode-org/cldr-json/blob/72ac80309c11b63a0a67f64211ac10274fa49bf7/cldr-json/cldr-core/supplemental/currencyData.json)
[CLDR currency data specification](https://www.unicode.org/reports/tr35/tr35-numbers.html#Supplemental_Currency_Data)

On each CLDR refresh, replace these files from the same
[official release](https://cldr.unicode.org/index/downloads), check changes
to tender and transition dates, and run the currency tests. CLDR's primary
currency becomes EUR on 1 January 2023 for Croatia and 1 January 2026 for
Bulgaria. Parallel circulation ends on 14 January 2023 and 31 January 2026,
respectively. SLE supersedes SLL in Sierra Leone. VES remains Venezuela's
ISO tender code alongside the non-tender VED accounting code.
[ECB Croatia changeover](https://www.ecb.europa.eu/euro/changeover/croatia/html/index.en.html)
[SIX Bulgaria amendment](https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/amendments/dl-currency-iso-amendment-180.pdf)
[SIX Sierra Leone amendment](https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/amendments/dl-currency-iso-amendment-172.pdf)
[SIX Venezuela amendment](https://www.six-group.com/dam/download/financial-information/data-center/iso-currrency/amendments/dl_currency_iso_amendment_170.pdf)
