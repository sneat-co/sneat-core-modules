# Interaction and AI telemetry

## Journey and trust boundary

A client observes a user turn, assigns a random UUID `interactionId`, and
sends it on every related `/v0/ai/decision` and `/v0/ai/chat` request. When
the turn ends it reports one metadata-only `POST /v0/ai/interactions` request,
including turns resolved without any AI call. The server authenticates every
request, derives `user_id` from that identity, creates its own event and
`ai_call_id` values, and observes model events and usage itself. An old client
without context continues to work: the server generates a correlation UUID
for its request. Client-reported detection, action success and outcome remain
claims; the server does not present them as independently verified executions.
The analytics view uses an inferred interaction with unknown outcome when
only a server-observed AI call exists.

The request context is `clientContext`: `installationId`, `sessionId`,
`conversationId`, `feature`, `client.{type,name,version}`,
`platform.{os,arch}`, and `locale`. Product still comes from the existing
`X-AI-Product` header/body contract. Neither request context nor the
interaction report contains a user ID. Client context is bounded and validated
but remains untrusted.

`POST /v0/ai/interactions` accepts `cloudproto.InteractionReport` with
`interactionId`, `product`, `clientContext`, user-message character/word
counts and optional token count, ordered `detectionSteps`, actual
`actionExecutions`, `status`, `outcome`, retry reference and cancellation
flags. It returns 202 after accepting a valid report. It never accepts raw
message text. A future app can use `ai/cloud.Client.ReportInteraction` or
send this JSON contract directly. A separate interaction endpoint is necessary
because a deterministic turn need not call the AI API otherwise.

## Storage and delivery

`bigquery.sql` defines `sneat-eur3-1.ai_telemetry.events` and typed views.
The event table is a hybrid: stable identity and common dimensions are columns,
while each event's bounded, versionable measurements are JSON. One
interaction joins to zero or more `ai_call` and `detection` events. The
client interaction report contains ordered detection and action arrays. Every
event has a server-generated `event_id`; queries use `events_dedup` because
Pub/Sub BigQuery subscriptions deliver at least once.

The host's `AI_TELEMETRY_TOPIC` config points at
`projects/sneat-eur3-1/topics/ai-interactions`. The API publishes a small
JSON event with a 300 ms bound to Pub/Sub; a Pub/Sub BigQuery subscription
writes to the existing table using `--use-table-schema`. Pub/Sub batches
Storage Write API ingestion. A publish failure is logged and never changes
the AI result; no topic means a no-op local/test sink. Pub/Sub backlog and
dead-letter metrics must be monitored. A process crash before Pub/Sub accepts
an event can lose that event; the 300 ms bound chooses user availability over
perfect telemetry completeness. The event ID allows safe replay from the
dead-letter topic. A dashboard is outside this foundation.

The table is daily partitioned by `occurred_at`, clustered by event type,
product, user ID and client version. Raw pseudonymous events expire after 180
days. The separate `model_prices` table is effective-dated; the API preserves
supplier (`provider`), protocol `adapter`, model, timestamp and raw reported input, cache read, cache write,
output and reasoning counts so rates can be populated and costs recalculated.
Provider semantics differ: OpenAI-compatible input includes cached tokens,
Anthropic input excludes cache read/write; reasoning is included in output
for current adapters. Do not sum those subsets blindly. Unknown token counts,
provider cost, charged cost, pricing version, and user-message tokens remain
null until reported or enriched. The API does not invent these values.

## Provisioning and access

Apply `bigquery.sql` in the `sneat-eur3-1` project with `--location=EU`, then create the Pub/Sub
topic and a BigQuery subscription with `--use-table-schema` and a dead-letter
topic. The subscription's Pub/Sub service agent needs BigQuery Data Editor on
the dataset and Pub/Sub Publisher on the dead-letter topic. The Cloud Run
runtime identity needs Pub/Sub Publisher on only `ai-interactions`. Dataset
query access should be granted to a small analytics group, not to CLI users.
BigQuery's `CREATE SCHEMA` seeds `projectReaders` and `projectWriters` ACLs;
inspect and remove those broad dataset grants before enabling publishing in
production. The intended access is project owners, an approved analytics
group, and the Pub/Sub service agent as dataset writer. Do not assume that
table IAM overrides broad dataset ACLs.
Set `AI_TELEMETRY_TOPIC` as a non-secret deployment variable after resources
and IAM exist. Local development and tests leave it unset and inject a fake
`telemetry.Sink` where assertions are needed.

## Privacy

No raw user message, prompt, response, provider payload, token, key, auth
header, error string or raw IP enters BigQuery. `user_id` and the random
installation UUID are pseudonymous personal data; access must be limited as
described above and
events expire after 180 days. An installation ID is stored under the CLI's
configuration directory, survives normal runs, and resets with that
directory. It is not a hardware or physical-device identifier. The first
version stores neither IP nor geography: security logs have separate
operational retention, and long-term interaction analytics do not need raw
addresses. Geo derivation can be added later with explicit policy and
retention. Error categories/codes are bounded; raw provider errors stay in
operational logging, subject to that system's own redaction.

## Query examples

All examples use `events_dedup` indirectly. Restrict dates for cost and
privacy. Price rows must be populated before dollar results are meaningful.

```sql
-- Cost by user/day (change DATE_TRUNC to MONTH for monthly cost).
WITH priced AS (
  SELECT c.*, p.pricing_version,
    CASE WHEN p.provider IS NULL THEN NULL ELSE
      ((c.input_tokens - IF(c.adapter IN ('openai-compatible', 'openai-responses'), COALESCE(c.cache_read_tokens, 0), 0)) * p.input_usd_per_million
       + COALESCE(c.cache_read_tokens, 0) * p.cache_read_usd_per_million
       + COALESCE(c.cache_write_tokens, 0) * p.cache_write_usd_per_million
       + c.output_tokens * p.output_usd_per_million) / 1000000 END cost_usd
  FROM `sneat-eur3-1.ai_telemetry.ai_calls` c
  LEFT JOIN `sneat-eur3-1.ai_telemetry.model_prices` p
    ON p.provider = c.provider AND p.model = c.model
   AND c.occurred_at >= p.effective_from
   AND (p.effective_until IS NULL OR c.occurred_at < p.effective_until)
  WHERE c.occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
)
SELECT DATE(occurred_at) day, user_id, SUM(cost_usd) cost_usd
FROM priced GROUP BY day, user_id;

-- By product, provider/model, installation and client version: change the
-- GROUP BY dimensions as needed; NULL cost means no matching price row.
SELECT product, provider, model, installation_id, client_version,
  COUNT(*) ai_calls, SUM(input_tokens) input_tokens, SUM(output_tokens) output_tokens
FROM `sneat-eur3-1.ai_telemetry.ai_calls`
WHERE occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
GROUP BY 1,2,3,4,5;

-- Detection path distribution and successful action rate.
SELECT product,
  ARRAY_TO_STRING(ARRAY(SELECT JSON_VALUE(step, '$.method')
    FROM UNNEST(detection_steps) step), ' → ') detection_path,
  COUNT(*) interactions,
  COUNTIF(EXISTS(SELECT 1 FROM UNNEST(action_executions) action
    WHERE JSON_VALUE(action, '$.status') = 'succeeded')) action_successes
FROM `sneat-eur3-1.ai_telemetry.interactions`
WHERE occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
GROUP BY 1,2;

-- AI avoidance, retry/correction and context amplification.
SELECT i.product, i.feature, COUNT(*) turns,
  COUNTIF(COALESCE(call_count, 0) = 0 AND NOT EXISTS
    (SELECT 1 FROM UNNEST(i.detection_steps) step
     WHERE JSON_VALUE(step, '$.method') IN ('jev', 'llm-decider', 'llm'))) no_ai,
  COUNTIF(COALESCE(call_count, 0) > 0 OR EXISTS
    (SELECT 1 FROM UNNEST(i.detection_steps) step
     WHERE JSON_VALUE(step, '$.method') IN ('jev', 'llm-decider', 'llm'))) used_ai,
  COUNTIF(i.retry_of_interaction_id IS NOT NULL) retries,
  SAFE_DIVIDE(SUM(c.context_chars), SUM(c.user_message_chars)) context_char_ratio
FROM `sneat-eur3-1.ai_telemetry.interactions` i
LEFT JOIN (SELECT user_id, product, interaction_id, COUNT(*) call_count, SUM(context_chars) context_chars,
           SUM(user_message_chars) user_message_chars
           FROM `sneat-eur3-1.ai_telemetry.ai_calls` GROUP BY user_id, product, interaction_id) c
USING (user_id, product, interaction_id)
WHERE i.occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
GROUP BY 1,2;
```

Cost per successful action uses the first query's priced CTE grouped by
`user_id`, `product` and `interaction_id`, joined to `interactions`, with the denominator counting
successful action executions. A zero-AI successful action has zero AI cost.
Use the same grouping to compare router/prompt versions after those version
fields are supplied by clients or server configuration.

The following query makes the cost-per-success denominator explicit. A null
cost means rates or usage are unavailable; do not silently treat it as zero.

```sql
WITH call_cost AS (
  SELECT c.user_id, c.product, c.interaction_id, c.model_tier,
    CASE WHEN p.provider IS NULL OR c.input_tokens IS NULL OR c.output_tokens IS NULL
      THEN NULL ELSE
      (GREATEST(0, c.input_tokens - IF(c.adapter IN ('openai-compatible', 'openai-responses'),
        COALESCE(c.cache_read_tokens, 0), 0)) * p.input_usd_per_million
       + COALESCE(c.cache_read_tokens, 0) * p.cache_read_usd_per_million
       + COALESCE(c.cache_write_tokens, 0) * p.cache_write_usd_per_million
       + c.output_tokens * p.output_usd_per_million) / 1000000 END cost_usd
  FROM `sneat-eur3-1.ai_telemetry.ai_calls` c
  LEFT JOIN `sneat-eur3-1.ai_telemetry.model_prices` p
    ON p.provider = c.provider AND p.model = c.model
   AND c.occurred_at >= p.effective_from
   AND (p.effective_until IS NULL OR c.occurred_at < p.effective_until)
  WHERE c.occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
), turn_cost AS (
  SELECT user_id, product, interaction_id, SUM(cost_usd) cost_usd,
    COUNTIF(cost_usd IS NULL) unpriced_calls,
    COUNTIF(model_tier = 'decision') decision_calls,
    COUNTIF(model_tier = 'general') general_calls
  FROM call_cost GROUP BY user_id, product, interaction_id
), successful_actions AS (
  SELECT i.user_id, i.product, i.interaction_id, JSON_VALUE(action, '$.action') action,
    EXISTS (SELECT 1 FROM UNNEST(i.detection_steps) step
      WHERE JSON_VALUE(step, '$.method') IN ('jev', 'llm-decider')) reported_decision,
    EXISTS (SELECT 1 FROM UNNEST(i.detection_steps) step
      WHERE JSON_VALUE(step, '$.method') = 'llm') reported_general
  FROM `sneat-eur3-1.ai_telemetry.interactions` i,
    UNNEST(i.action_executions) action
  WHERE i.occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
    AND JSON_VALUE(action, '$.status') = 'succeeded'
)
SELECT action, COUNT(*) successful_actions,
  COUNTIF(COALESCE(t.unpriced_calls, 0) > 0 OR
    (s.reported_decision AND COALESCE(t.decision_calls, 0) = 0) OR
    (s.reported_general AND COALESCE(t.general_calls, 0) = 0)) unpriced_actions,
  SAFE_DIVIDE(SUM(IF(COALESCE(t.unpriced_calls, 0) = 0 AND
    (NOT s.reported_decision OR COALESCE(t.decision_calls, 0) > 0) AND
    (NOT s.reported_general OR COALESCE(t.general_calls, 0) > 0),
    COALESCE(t.cost_usd, 0), NULL)),
    COUNTIF(COALESCE(t.unpriced_calls, 0) = 0 AND
      (NOT s.reported_decision OR COALESCE(t.decision_calls, 0) > 0) AND
      (NOT s.reported_general OR COALESCE(t.general_calls, 0) > 0))) cost_per_priced_success_usd
FROM successful_actions s LEFT JOIN turn_cost t USING (user_id, product, interaction_id)
GROUP BY action;

-- AI use by tier (a decision-only turn differs from a general LLM).
-- Client-reported LLM stages include BYOK inference, whose token use and cost
-- are not observable by this API. Never treat those as zero-cost AI calls.
WITH tier AS (
  SELECT user_id, product, interaction_id,
    COUNTIF(model_tier = 'decision') decision_calls,
    COUNTIF(model_tier = 'general') general_calls
  FROM `sneat-eur3-1.ai_telemetry.ai_calls`
  GROUP BY user_id, product, interaction_id
)
SELECT i.product, i.client_version, COUNT(*) interactions,
  COUNTIF(COALESCE(t.decision_calls, 0) = 0 AND COALESCE(t.general_calls, 0) = 0
    AND NOT EXISTS (SELECT 1 FROM UNNEST(i.detection_steps) step
      WHERE JSON_VALUE(step, '$.method') IN ('jev', 'llm'))) no_ai,
  COUNTIF((COALESCE(t.decision_calls, 0) > 0 OR EXISTS
    (SELECT 1 FROM UNNEST(i.detection_steps) step WHERE JSON_VALUE(step, '$.method') IN ('jev', 'llm-decider')))
    AND COALESCE(t.general_calls, 0) = 0
    AND NOT EXISTS (SELECT 1 FROM UNNEST(i.detection_steps) step
      WHERE JSON_VALUE(step, '$.method') = 'llm')) decision_only,
  COUNTIF(COALESCE(t.general_calls, 0) > 0 OR EXISTS
    (SELECT 1 FROM UNNEST(i.detection_steps) step WHERE JSON_VALUE(step, '$.method') = 'llm')) general_model
FROM `sneat-eur3-1.ai_telemetry.interactions` i LEFT JOIN tier t USING (user_id, product, interaction_id)
WHERE i.occurred_at >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
GROUP BY 1,2;
```

Decision detection methods are `jev` (the real Jev engine), `llm-decider` (the
general-LLM decider, an emulator whose confidence is self-reported), `decision-cache`
(a cached decision: no model ran, so it counts as no AI) and `unknown`. A client
reports its own methods (`deterministic`, `llm`, ...) through the interaction report.

`model_prices` starts empty: an operator must enter effective-dated, verified
provider rates before cost queries can report dollars. The event data still
supports later repricing. Client-reported outcomes and action codes are
observable claims; successful action counts do not prove satisfaction.
