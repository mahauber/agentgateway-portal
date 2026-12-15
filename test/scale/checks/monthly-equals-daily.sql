WITH expected AS (
    SELECT date_trunc('month', day::timestamp)::date AS month, caller_kind, caller_id, cost_center, model, real_model,
        client, gateway, tags, sum(requests) AS requests, sum(unpriced_requests) AS unpriced_requests, sum(input_tokens) AS input_tokens,
        sum(output_tokens) AS output_tokens, sum(cache_read_tokens) AS cache_read_tokens,
        sum(cache_write_tokens) AS cache_write_tokens, sum(cost_eur) AS cost_eur, sum(cost_input_eur) AS cost_input_eur,
        sum(cost_output_eur) AS cost_output_eur, sum(cost_cache_read_eur) AS cost_cache_read_eur,
        sum(cost_cache_write_eur) AS cost_cache_write_eur
    FROM journal_daily
    GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
), actual AS (
    SELECT month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags, requests, unpriced_requests,
        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur, cost_input_eur, cost_output_eur,
        cost_cache_read_eur, cost_cache_write_eur
    FROM journal_monthly
)
(SELECT * FROM expected EXCEPT ALL SELECT * FROM actual)
UNION ALL
(SELECT * FROM actual EXCEPT ALL SELECT * FROM expected)
