LOCK TABLE journal_daily, journal_monthly IN EXCLUSIVE MODE;

ALTER TABLE journal_event ADD COLUMN caller_name text;

ALTER TABLE journal_daily
    ADD COLUMN last_call_at timestamptz,
    ADD COLUMN caller_name text;

ALTER TABLE journal_monthly
    ADD COLUMN last_call_at timestamptz,
    ADD COLUMN caller_name text;

CREATE OR REPLACE FUNCTION journal_monthly_apply() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
            tags, requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, last_call_at, caller_name)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, gateway, tags, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur), max(last_call_at),
            (array_agg(caller_name ORDER BY last_call_at DESC NULLS LAST) FILTER (WHERE caller_name IS NOT NULL))[1]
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
            cost_cache_write_eur = m.cost_cache_write_eur + excluded.cost_cache_write_eur,
            last_call_at = greatest(m.last_call_at, excluded.last_call_at),
            caller_name = CASE
                WHEN excluded.caller_name IS NOT NULL AND (m.last_call_at IS NULL OR excluded.last_call_at >= m.last_call_at)
                THEN excluded.caller_name ELSE m.caller_name END;
    ELSIF TG_OP = 'UPDATE' THEN
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
            tags, requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, last_call_at, caller_name)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, gateway, tags, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur), max(last_call_at),
            (array_agg(caller_name ORDER BY last_call_at DESC NULLS LAST) FILTER (WHERE caller_name IS NOT NULL))[1]
        FROM (
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags,
                requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
                cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, last_call_at, caller_name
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
                -cost_cache_write_eur AS cost_cache_write_eur,
                NULL::timestamptz AS last_call_at,
                NULL::text AS caller_name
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
            cost_cache_write_eur = m.cost_cache_write_eur + excluded.cost_cache_write_eur,
            last_call_at = greatest(m.last_call_at, excluded.last_call_at),
            caller_name = CASE
                WHEN excluded.caller_name IS NOT NULL AND (m.last_call_at IS NULL OR excluded.last_call_at >= m.last_call_at)
                THEN excluded.caller_name ELSE m.caller_name END;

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

UPDATE journal_monthly m
SET last_call_at = e.last_call_at
FROM (
    SELECT date_trunc('month', occurred_at AT TIME ZONE 'UTC')::date AS month, caller_kind, caller_id, cost_center, model,
        real_model, client, gateway, coalesce(tags, '{}') AS tags, max(occurred_at) AS last_call_at
    FROM journal_event
    GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
) AS e
WHERE m.month = e.month AND m.caller_kind = e.caller_kind AND m.caller_id = e.caller_id
    AND m.cost_center = e.cost_center AND m.model = e.model AND m.real_model = e.real_model
    AND m.client = e.client AND m.gateway = e.gateway AND m.tags = e.tags;
