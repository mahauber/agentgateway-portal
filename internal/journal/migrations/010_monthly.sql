CREATE TABLE journal_monthly (
    month date NOT NULL CHECK (extract(day FROM month) = 1),
    caller_kind text NOT NULL,
    caller_id text NOT NULL,
    cost_center text NOT NULL,
    model text NOT NULL,
    real_model text NOT NULL,
    client text NOT NULL,
    requests bigint NOT NULL,
    unpriced_requests bigint NOT NULL,
    input_tokens bigint NOT NULL,
    output_tokens bigint NOT NULL,
    cache_read_tokens bigint NOT NULL,
    cache_write_tokens bigint NOT NULL,
    cost_eur numeric NOT NULL,
    cost_input_eur numeric NOT NULL,
    cost_output_eur numeric NOT NULL,
    cost_cache_read_eur numeric NOT NULL,
    cost_cache_write_eur numeric NOT NULL,
    PRIMARY KEY (month, caller_kind, caller_id, cost_center, model, real_model, client)
);

CREATE FUNCTION journal_monthly_apply() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client,
            requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
            cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM new_rows
        GROUP BY 1, 2, 3, 4, 5, 6, 7
        ORDER BY 1, 2, 3, 4, 5, 6, 7
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client) DO UPDATE SET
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
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client,
            requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
            cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM (
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client,
                requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
                cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur
            FROM new_rows
            UNION ALL
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client,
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
        GROUP BY 1, 2, 3, 4, 5, 6, 7
        ORDER BY 1, 2, 3, 4, 5, 6, 7
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client) DO UPDATE SET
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
    ELSE
        INSERT INTO journal_monthly AS m (month, caller_kind, caller_id, cost_center, model, real_model, client,
            requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
            cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
        SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model,
            client, sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens),
            sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur),
            sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur)
        FROM (
            SELECT day, caller_kind, caller_id, cost_center, model, real_model, client,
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
        GROUP BY 1, 2, 3, 4, 5, 6, 7
        ORDER BY 1, 2, 3, 4, 5, 6, 7
        ON CONFLICT (month, caller_kind, caller_id, cost_center, model, real_model, client) DO UPDATE SET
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
                model, real_model, client
            FROM old_rows
        ) AS o
        WHERE m.requests = 0 AND m.month = o.month AND m.caller_kind = o.caller_kind AND m.caller_id = o.caller_id
            AND m.cost_center = o.cost_center AND m.model = o.model AND m.real_model = o.real_model
            AND m.client = o.client;
    END IF;

    RETURN NULL;
END
$$;

CREATE TRIGGER journal_monthly_insert AFTER INSERT ON journal_daily
    REFERENCING NEW TABLE AS new_rows
    FOR EACH STATEMENT EXECUTE FUNCTION journal_monthly_apply();

CREATE TRIGGER journal_monthly_update AFTER UPDATE ON journal_daily
    REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
    FOR EACH STATEMENT EXECUTE FUNCTION journal_monthly_apply();

CREATE TRIGGER journal_monthly_delete AFTER DELETE ON journal_daily
    REFERENCING OLD TABLE AS old_rows
    FOR EACH STATEMENT EXECUTE FUNCTION journal_monthly_apply();

INSERT INTO journal_monthly (month, caller_kind, caller_id, cost_center, model, real_model, client, requests,
    unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur, cost_input_eur,
    cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model, client,
    sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens), sum(cache_read_tokens),
    sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur), sum(cost_output_eur), sum(cost_cache_read_eur),
    sum(cost_cache_write_eur)
FROM journal_daily
GROUP BY 1, 2, 3, 4, 5, 6, 7;

CREATE INDEX journal_monthly_caller ON journal_monthly (caller_kind, caller_id, month);

CREATE VIEW usage_monthly AS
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
    cost_cache_write_eur AS cost_cache_write
FROM journal_monthly;
