-- Apply with: bq query --project_id=sneat-eur3-1 --location=EU --use_legacy_sql=false < aicloud/telemetry/bigquery.sql
-- Pub/Sub use_table_schema consumes JSON messages and maps the escaped
-- payload JSON string to the JSON column. Keep field names in sync with Event.
CREATE SCHEMA IF NOT EXISTS `sneat-eur3-1.ai_telemetry`
OPTIONS(location = 'EU', description = 'Privacy-bounded AI interaction analytics');

CREATE TABLE IF NOT EXISTS `sneat-eur3-1.ai_telemetry.events` (
  event_id STRING NOT NULL,
  interaction_id STRING NOT NULL,
  event_type STRING NOT NULL,
  occurred_at TIMESTAMP NOT NULL,
  user_id STRING NOT NULL,
  product STRING NOT NULL,
  feature STRING,
  installation_id STRING,
  session_id STRING,
  conversation_id STRING,
  client_type STRING,
  client_name STRING,
  client_version STRING,
  os STRING,
  arch STRING,
  locale STRING,
  payload JSON
)
PARTITION BY DATE(occurred_at)
CLUSTER BY event_type, product, user_id, client_version
OPTIONS(partition_expiration_days = 180,
        description = 'Interaction, detection and AI-call events; no prompt text or IP');

-- A BigQuery subscription has at-least-once delivery. Always query this view
-- or an equivalent event_id deduplication before counting or summing usage.
CREATE OR REPLACE VIEW `sneat-eur3-1.ai_telemetry.events_dedup` AS
SELECT * EXCEPT(row_num)
FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY event_id ORDER BY occurred_at DESC) row_num
  FROM `sneat-eur3-1.ai_telemetry.events`
)
WHERE row_num = 1;

CREATE OR REPLACE VIEW `sneat-eur3-1.ai_telemetry.ai_calls` AS
SELECT
  event_id, interaction_id, occurred_at, user_id, product, feature,
  installation_id, client_version,
  JSON_VALUE(payload, '$.ai_call_id') ai_call_id,
  JSON_VALUE(payload, '$.provider') provider,
  JSON_VALUE(payload, '$.adapter') adapter,
  JSON_VALUE(payload, '$.model') model,
  JSON_VALUE(payload, '$.model_tier') model_tier,
  JSON_VALUE(payload, '$.route_reason') route_reason,
  JSON_VALUE(payload, '$.status') status,
  JSON_VALUE(payload, '$.finish_reason') finish_reason,
  JSON_VALUE(payload, '$.error_code') error_code,
  SAFE_CAST(JSON_VALUE(payload, '$.usage.inputTokens') AS INT64) input_tokens,
  SAFE_CAST(JSON_VALUE(payload, '$.usage.cacheReadTokens') AS INT64) cache_read_tokens,
  SAFE_CAST(JSON_VALUE(payload, '$.usage.cacheWriteTokens') AS INT64) cache_write_tokens,
  SAFE_CAST(JSON_VALUE(payload, '$.usage.outputTokens') AS INT64) output_tokens,
  SAFE_CAST(JSON_VALUE(payload, '$.usage.reasoningTokens') AS INT64) reasoning_tokens,
  SAFE_CAST(JSON_VALUE(payload, '$.user_message_chars') AS INT64) user_message_chars,
  SAFE_CAST(JSON_VALUE(payload, '$.user_message_words') AS INT64) user_message_words,
  SAFE_CAST(JSON_VALUE(payload, '$.context_chars') AS INT64) context_chars,
  SAFE_CAST(JSON_VALUE(payload, '$.context_message_count') AS INT64) context_message_count,
  SAFE_CAST(JSON_VALUE(payload, '$.duration_ms') AS INT64) duration_ms,
  SAFE_CAST(JSON_VALUE(payload, '$.time_to_first_token_ms') AS INT64) time_to_first_token_ms
FROM `sneat-eur3-1.ai_telemetry.events_dedup`
WHERE event_type = 'ai_call';

CREATE OR REPLACE VIEW `sneat-eur3-1.ai_telemetry.interactions` AS
WITH reported AS (
  SELECT event_id, interaction_id, occurred_at, user_id, product, feature,
    installation_id, client_version, payload,
    ROW_NUMBER() OVER (PARTITION BY user_id, product, interaction_id ORDER BY occurred_at DESC) row_num
  FROM `sneat-eur3-1.ai_telemetry.events_dedup`
  WHERE event_type = 'interaction'
), inferred AS (
  SELECT interaction_id, MIN(occurred_at) occurred_at, user_id,
    product, ANY_VALUE(feature) feature,
    ANY_VALUE(installation_id) installation_id,
    ANY_VALUE(client_version) client_version
  FROM `sneat-eur3-1.ai_telemetry.events_dedup`
  WHERE event_type IN ('ai_call', 'detection')
  GROUP BY user_id, product, interaction_id
)
SELECT interaction_id, occurred_at, user_id, product, feature, installation_id,
  client_version, JSON_VALUE(payload, '$.status') status,
  JSON_VALUE(payload, '$.outcome') outcome,
  JSON_QUERY_ARRAY(payload, '$.detectionSteps') detection_steps,
  JSON_QUERY_ARRAY(payload, '$.actionExecutions') action_executions,
  JSON_VALUE(payload, '$.retryOfInteractionId') retry_of_interaction_id,
  SAFE_CAST(JSON_VALUE(payload, '$.userMessageChars') AS INT64) user_message_chars,
  SAFE_CAST(JSON_VALUE(payload, '$.userMessageWords') AS INT64) user_message_words,
  SAFE_CAST(JSON_VALUE(payload, '$.userMessageTokens') AS INT64) user_message_tokens,
  TRUE client_reported
FROM reported WHERE row_num = 1
UNION ALL
SELECT i.interaction_id, i.occurred_at, i.user_id, i.product, i.feature,
  i.installation_id, i.client_version, 'unknown', 'unknown',
  CAST(NULL AS ARRAY<JSON>), CAST(NULL AS ARRAY<JSON>), NULL,
  NULL, NULL, NULL, FALSE
FROM inferred i
WHERE NOT EXISTS (SELECT 1 FROM reported r
  WHERE r.interaction_id = i.interaction_id AND r.user_id = i.user_id AND r.product = i.product);

-- Rates are effective-dated because historic token counts must be
-- repriced when a provider revises pricing or corrects billing data.
CREATE TABLE IF NOT EXISTS `sneat-eur3-1.ai_telemetry.model_prices` (
  provider STRING NOT NULL,
  model STRING NOT NULL,
  pricing_version STRING NOT NULL,
  effective_from TIMESTAMP NOT NULL,
  effective_until TIMESTAMP,
  input_usd_per_million NUMERIC,
  cache_read_usd_per_million NUMERIC,
  cache_write_usd_per_million NUMERIC,
  output_usd_per_million NUMERIC
)
CLUSTER BY provider, model
OPTIONS(description = 'Operator-maintained effective-dated rates; never infer prices from token counts alone');
