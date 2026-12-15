CREATE FUNCTION focus_key_tags(tags jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $$
    SELECT coalesce(jsonb_object_agg('agentgateway/' || key, value), '{}'::jsonb) FROM jsonb_each(tags)
$$;

CREATE OR REPLACE VIEW focus_token_charge AS
WITH settings AS (
    SELECT
        coalesce(nullif(current_setting('agentgateway_portal.billing_currency', true), ''), 'EUR') AS currency,
        coalesce(nullif(current_setting('agentgateway_portal.billing_account_id', true), ''), 'agentgateway') AS account_id,
        coalesce(nullif(current_setting('agentgateway_portal.billing_account_name', true), ''), 'agentgateway') AS account_name,
        coalesce(nullif(current_setting('agentgateway_portal.provider_name', true), ''), 'agentgateway') AS provider
)
SELECT
    d.day,
    d.caller_kind,
    d.caller_id,
    d.cost_center,
    d.model,
    d.real_model,
    d.client,
    s.currency,
    s.account_id,
    s.account_name,
    s.provider,
    t.sku,
    t.direction,
    t.cache_action,
    t.meter,
    t.quantity,
    t.cost,
    format(CASE WHEN u.unsplit > 0 THEN t.unsplit_description ELSE t.description END, d.model, d.real_model) AS description,
    CASE WHEN d.tags IS NULL THEN b.tags ELSE focus_key_tags(d.tags) || b.tags END AS tags,
    d.gateway
FROM journal_daily d
CROSS JOIN settings s
CROSS JOIN LATERAL (
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'agentgateway/caller', d.caller_id,
        'agentgateway/caller_kind', d.caller_kind,
        'agentgateway/client', d.client,
        'agentgateway/cost_center', nullif(d.cost_center, ''),
        'agentgateway/unpriced', CASE WHEN d.unpriced_requests > 0 THEN true END,
        'agentgateway/gateway', d.gateway
    )) AS tags
) AS b
CROSS JOIN LATERAL (
    SELECT d.cost_eur - d.cost_input_eur - d.cost_output_eur - d.cost_cache_read_eur - d.cost_cache_write_eur AS unsplit
) AS u
CROSS JOIN LATERAL (VALUES
    ('input', 'Input', 'Uncached', 'Input Tokens',
        greatest(d.input_tokens - d.cache_read_tokens - d.cache_write_tokens, 0), d.cost_input_eur + u.unsplit,
        'Input tokens of %s (%s) neither read from nor written to the prompt cache',
        'Input tokens of %s (%s) neither read from nor written to the prompt cache; includes the cost of all token directions of the calls without a cost per direction'),
    ('output', 'Output', NULL, 'Output Tokens', d.output_tokens, d.cost_output_eur,
        'Output tokens of %s (%s)',
        'Output tokens of %s (%s); the cost of the calls without a cost per direction is in the row of the uncached input tokens'),
    ('input-cache-read', 'Input', 'Read', 'Cache Read Tokens', d.cache_read_tokens, d.cost_cache_read_eur,
        'Input tokens of %s (%s) read from the prompt cache',
        'Input tokens of %s (%s) read from the prompt cache; the cost of the calls without a cost per direction is in the row of the uncached input tokens'),
    ('input-cache-write', 'Input', 'Write', 'Cache Write Tokens', d.cache_write_tokens, d.cost_cache_write_eur,
        'Input tokens of %s (%s) written to the prompt cache',
        'Input tokens of %s (%s) written to the prompt cache; the cost of the calls without a cost per direction is in the row of the uncached input tokens')
) AS t (sku, direction, cache_action, meter, quantity, cost, description, unsplit_description)
WHERE t.sku = 'input' OR t.quantity > 0 OR t.cost <> 0;
