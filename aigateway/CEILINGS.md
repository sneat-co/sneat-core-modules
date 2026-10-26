# Conservative inference ceilings

The additive `LookupTariff` / `BuildRequestCeiling` capability is for a future
bounded provider adapter. Existing `Client`, `EstimateCost` and `CostMicroUSD`
behavior is unchanged. No host or product runtime is enabled by this package.

A registered profile requires direct synchronous text Messages, explicit model
and adopted positive output limit, disabled thinking, standard service, no
extra tools/media/pricing modifiers, one physical dispatch, no SDK retries and
no redirects. The host must enforce the profile. Defaults must be resolved
before hashing/reservation. The digest binds the entire adopted request and
registered snapshot; it is not an authorization or secret digest.

The registry is append-only history. Add a new immutable revision for a new
price/model fact; retire admission separately. Never overwrite/delete a prior
snapshot needed by durable attempts. New admission uses the latest nonretired
exact choice; historical reconciliation accepts an exact archived snapshot,
including retired entries, without repricing against today's rate. Caller
snapshots cannot edit rates, envelopes or profiles. Mutable provider aliases
are observable `alias-only` evidence, not proof of a dated vendor family;
unexpected served identities fail `MatchServedModel` rather than silently map.

Prices checked2026-10-26:

- [DeepSeek official pricing](https://api-docs.deepseek.com/quick_start/pricing/):
  `deepseek-flash`, currently V4.1-Flash-1017, peak USD/MTok0.30 uncached,
  0.006 cached,1.20 output. Use peak regardless of discount/time.
- [Haiku4.5 official overview](https://platform.claude.com/docs/en/models/haiku-4-5/overview):
  selected pinned `claude-haiku-4-5-20251001`, USD/MTok1 input,5 output,
  1.25 cache5m write,2 cache1h write,0.10 cache read.
- [Anthropic caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching):
  normalized total input includes uncached+cache creation+read; mixed creation
  TTLs have distinct rates. Unknown write TTL uses the maximum write rate and
  explicitly reports `cache-upper-bound`, never a precise base-input cost.

Whole-context input envelopes are intentionally loose technical upper envelopes:
1048576 for documented DeepSeek1M,204800 for Haiku200K. They are not claims of
exact vendor token capacity or guessed text/token conversions. Full input plus
adopted output is reserved without subtracting output from input. Every input
is charged at the maximum permitted cache/input rate. Even absent cache options
are not treated as proof of free cache writes. For2048 output tokens, peaks are
317031microUSD DeepSeek and419840microUSD Haiku. A small cap can consequently
block a small prompt. A tighter tokenizer/counting capability needs separate
proof of a complete wire-serialization upper bound; provider count estimates
alone cannot reduce these envelopes.

All arithmetic uses integers/big integers, summing before rounding upward once
to microUSD. Unknown tariff/profile, malformed partitions and overflow return
errors, not usable zero ceilings. Known explicit zero usage can price at zero;
missing usage cannot. Usage beyond a frozen bound is recorded honestly, never
clamped. These are estimated admission guards, not provider invoice guarantees,
actual billing evidence, native EUR balances or FX conversions.

Zero-value dispatch evidence is unknown. A local proved failure before transport
may establish not-dispatched. Once dispatch may have occurred, generic SDK/HTTP
errors, timeout, process death or lease expiry do not release the peak by
inference. The product persists dispatch intent/attempt/reservation before any
external work and separately enforces current authorization/native eligibility.

Publish only after independent core review; then independently implement,
review and publish the host adapter enforcing this profile. Consumer runtime
and financial/private-provenance acceptance are separate later gates.
