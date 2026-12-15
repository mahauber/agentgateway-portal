LOCK TABLE journal_daily, journal_monthly IN ACCESS EXCLUSIVE MODE;

ALTER TABLE journal_monthly
    ADD COLUMN tags jsonb NOT NULL DEFAULT '{}',
    DROP CONSTRAINT journal_monthly_pkey,
    ADD PRIMARY KEY (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags);

CREATE OR REPLACE FUNCTION journal_monthly_apply() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
            tags, requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, gateway, tags, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM new_rows
        GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ORDER BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags) DO UPDATE SET
            requests = m.requests + excluded.requests,
            unpriced_requests = m.unpriced_requests + excluded.unpriced_requests,
            input_tokens = m.input_tokens + excluded.input_tokens,
            output_tokens = m.output_tokens + excluded.output_tokens,
            cache_read_tokens = m.cache_read_tokens + excluded.cache_read_tokens,
            cache_write_tokens = m.cache_write_tokens + excluded.cache_write_tokens,
            cost_eur = m.cost_eur + excluded.cost_eur,
            cost_input_eur = m.cost_input_eur + excluded.cost_input_eur,
            cost_output_eur = m.cost_output_eur + excluded.cost_output_eur,
            cost_cache_read_eur = m.cost_cache_read_eur + excluded.cost_cache_read_eur,
            cost_cache_write_eur = m.cost_cache_write_eur + excluded.cost_cache_write_eur;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
            tags, requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, gateway, tags, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM (
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags,
                requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
                cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur
            FROM new_rows
            UNION ALL
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags,
                -requests AS requests,
                -unpriced_requests AS unpriced_requests,
                -input_tokens AS input_tokens,
                -output_tokens AS output_tokens,
                -cache_read_tokens AS cache_read_tokens,
                -cache_write_tokens AS cache_write_tokens,
                -cost_eur AS cost_eur,
                -cost_input_eur AS cost_input_eur,
                -cost_output_eur AS cost_output_eur,
                -cost_cache_read_eur AS cost_cache_read_eur,
                -cost_cache_write_eur AS cost_cache_write_eur
            FROM old_rows
        ) AS d
        GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ORDER BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags) DO UPDATE SET
            requests = m.requests + excluded.requests,
            unpriced_requests = m.unpriced_requests + excluded.unpriced_requests,
            input_tokens = m.input_tokens + excluded.input_tokens,
            output_tokens = m.output_tokens + excluded.output_tokens,
            cache_read_tokens = m.cache_read_tokens + excluded.cache_read_tokens,
            cache_write_tokens = m.cache_write_tokens + excluded.cache_write_tokens,
            cost_eur = m.cost_eur + excluded.cost_eur,
            cost_input_eur = m.cost_input_eur + excluded.cost_input_eur,
            cost_output_eur = m.cost_output_eur + excluded.cost_output_eur,
            cost_cache_read_eur = m.cost_cache_read_eur + excluded.cost_cache_read_eur,
            cost_cache_write_eur = m.cost_cache_write_eur + excluded.cost_cache_write_eur;

        DELETE FROM journal_monthly m
        USING (
            SELECT date_trunc('month', day::timestamp)::date AS month, caller_kind, caller_id, cost_center, model,
                real_model, client, gateway, tags
            FROM old_rows
            EXCEPT
            SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
                client, gateway, tags
            FROM new_rows
        ) AS o
        WHERE m.requests = 0 AND m.month = o.month AND m.caller_kind = o.caller_kind AND m.caller_id = o.caller_id
            AND m.cost_center = o.cost_center AND m.model = o.model AND m.real_model = o.real_model
            AND m.client = o.client AND m.gateway = o.gateway AND m.tags = o.tags;
    ELSE
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
            tags, requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, gateway, tags, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM (
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags,
                -requests AS requests,
                -unpriced_requests AS unpriced_requests,
                -input_tokens AS input_tokens,
                -output_tokens AS output_tokens,
                -cache_read_tokens AS cache_read_tokens,
                -cache_write_tokens AS cache_write_tokens,
                -cost_eur AS cost_eur,
                -cost_input_eur AS cost_input_eur,
                -cost_output_eur AS cost_output_eur,
                -cost_cache_read_eur AS cost_cache_read_eur,
                -cost_cache_write_eur AS cost_cache_write_eur
            FROM old_rows
        ) AS d
        GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ORDER BY 1, 2, 3, 4, 5, 6, 7, 8, 9
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags) DO UPDATE SET
            requests = m.requests + excluded.requests,
            unpriced_requests = m.unpriced_requests + excluded.unpriced_requests,
            input_tokens = m.input_tokens + excluded.input_tokens,
            output_tokens = m.output_tokens + excluded.output_tokens,
            cache_read_tokens = m.cache_read_tokens + excluded.cache_read_tokens,
            cache_write_tokens = m.cache_write_tokens + excluded.cache_write_tokens,
            cost_eur = m.cost_eur + excluded.cost_eur,
            cost_input_eur = m.cost_input_eur + excluded.cost_input_eur,
            cost_output_eur = m.cost_output_eur + excluded.cost_output_eur,
            cost_cache_read_eur = m.cost_cache_read_eur + excluded.cost_cache_read_eur,
            cost_cache_write_eur = m.cost_cache_write_eur + excluded.cost_cache_write_eur;

        DELETE FROM journal_monthly m
        USING (
            SELECT DISTINCT date_trunc('month', day::timestamp)::date AS month, caller_kind, caller_id, cost_center,
                model, real_model, client, gateway, tags
            FROM old_rows
        ) AS o
        WHERE m.requests = 0 AND m.month = o.month AND m.caller_kind = o.caller_kind AND m.caller_id = o.caller_id
            AND m.cost_center = o.cost_center AND m.model = o.model AND m.real_model = o.real_model
            AND m.client = o.client AND m.gateway = o.gateway AND m.tags = o.tags;
    END IF;

    RETURN NULL;
END
$$;

ALTER TABLE journal_daily RENAME COLUMN tags TO tags_newest;

ALTER TABLE journal_daily
    ADD COLUMN tags jsonb NOT NULL DEFAULT '{}',
    DROP CONSTRAINT journal_daily_pkey,
    ADD PRIMARY KEY (caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags);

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
    CASE WHEN d.tags = '{}' THEN b.tags ELSE focus_key_tags(d.tags) || b.tags END AS tags,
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

UPDATE journal_daily SET tags = tags_newest WHERE tags_newest IS NOT NULL;

ALTER TABLE journal_daily
    DROP COLUMN tags_newest,
    DROP COLUMN tags_at;

CREATE OR REPLACE VIEW usage_monthly AS
SELECT
    month,
    caller_kind,
    caller_id AS caller,
    cost_center,
    model,
    real_model,
    client,
    requests AS calls,
    unpriced_requests AS unpriced_calls,
    input_tokens,
    output_tokens,
    cache_read_tokens,
    cache_write_tokens,
    cost_eur AS cost,
    cost_input_eur AS cost_input,
    cost_output_eur AS cost_output,
    cost_cache_read_eur AS cost_cache_read,
    cost_cache_write_eur AS cost_cache_write,
    gateway,
    tags
FROM journal_monthly;
