CREATE VIEW focus_v1_4 AS
WITH settings AS (
    SELECT
        coalesce(nullif(current_setting('agentgateway_portal.billing_currency', true), ''), 'EUR') AS currency,
        coalesce(nullif(current_setting('agentgateway_portal.billing_account_id', true), ''), 'agentgateway') AS account_id,
        coalesce(nullif(current_setting('agentgateway_portal.billing_account_name', true), ''), 'agentgateway') AS account_name,
        coalesce(nullif(current_setting('agentgateway_portal.provider_name', true), ''), 'agentgateway') AS provider
)
SELECT
    t.cost AS "BilledCost",
    s.account_id AS "BillingAccountId",
    s.account_name AS "BillingAccountName",
    s.currency AS "BillingCurrency",
    (date_trunc('month', d.day::timestamp) + interval '1 month') AT TIME ZONE 'UTC' AS "BillingPeriodEnd",
    date_trunc('month', d.day::timestamp) AT TIME ZONE 'UTC' AS "BillingPeriodStart",
    'Usage'::text AS "ChargeCategory",
    NULL::text AS "ChargeClass",
    format(t.description, d.model, d.real_model) AS "ChargeDescription",
    'Usage-Based'::text AS "ChargeFrequency",
    (d.day + 1)::timestamp AT TIME ZONE 'UTC' AS "ChargePeriodEnd",
    d.day::timestamp AT TIME ZONE 'UTC' AS "ChargePeriodStart",
    t.quantity::numeric AS "ConsumedQuantity",
    'Tokens'::text AS "ConsumedUnit",
    t.cost AS "ContractedCost",
    t.cost AS "EffectiveCost",
    s.provider AS "HostProviderName",
    s.provider AS "InvoiceIssuerName",
    t.cost AS "ListCost",
    t.quantity::numeric AS "PricingQuantity",
    'Tokens'::text AS "PricingUnit",
    d.model AS "ResourceId",
    d.model AS "ResourceName",
    'Model'::text AS "ResourceType",
    'AI and Machine Learning'::text AS "ServiceCategory",
    'agentgateway'::text AS "ServiceName",
    s.provider AS "ServiceProviderName",
    'Generative AI'::text AS "ServiceSubcategory",
    d.real_model || '/' || t.sku AS "SkuId",
    t.meter AS "SkuMeter",
    jsonb_strip_nulls(jsonb_build_object(
        'ModelId', d.real_model,
        'TokenDirection', t.direction,
        'TokenCacheAction', t.cache_action
    )) AS "SkuPriceDetails",
    d.real_model || '/' || t.sku AS "SkuPriceId",
    jsonb_strip_nulls(jsonb_build_object(
        'caller', d.caller_id,
        'caller_kind', d.caller_kind,
        'client', d.client,
        'cost_center', nullif(d.cost_center, '')
    )) AS "Tags"
FROM journal_daily d
CROSS JOIN settings s
CROSS JOIN LATERAL (VALUES
    ('input', 'Input', 'Uncached', 'Input Tokens',
        greatest(d.input_tokens - d.cache_read_tokens - d.cache_write_tokens, 0), d.cost_eur,
        'Input tokens of %s (%s) neither read from nor written to the prompt cache; the cost of all token directions of the day'),
    ('output', 'Output', NULL, 'Output Tokens', d.output_tokens, 0::numeric,
        'Output tokens of %s (%s); their cost is in the row of the uncached input tokens'),
    ('input-cache-read', 'Input', 'Read', 'Cache Read Tokens', d.cache_read_tokens, 0::numeric,
        'Input tokens of %s (%s) read from the prompt cache; their cost is in the row of the uncached input tokens'),
    ('input-cache-write', 'Input', 'Write', 'Cache Write Tokens', d.cache_write_tokens, 0::numeric,
        'Input tokens of %s (%s) written to the prompt cache; their cost is in the row of the uncached input tokens')
) AS t (sku, direction, cache_action, meter, quantity, cost, description)
WHERE t.sku = 'input' OR t.quantity > 0;
