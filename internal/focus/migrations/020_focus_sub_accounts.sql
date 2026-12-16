CREATE OR REPLACE VIEW focus_v1_5 AS
SELECT
    c.cost AS "BilledCost",
    c.account_id AS "BillingAccountId",
    c.account_name AS "BillingAccountName",
    c.currency AS "BillingCurrency",
    (date_trunc('month', c.day::timestamp) + interval '1 month') AT TIME ZONE 'UTC' AS "BillingPeriodEnd",
    date_trunc('month', c.day::timestamp) AT TIME ZONE 'UTC' AS "BillingPeriodStart",
    'Usage'::text AS "ChargeCategory",
    NULL::text AS "ChargeClass",
    c.description AS "ChargeDescription",
    'Usage-Based'::text AS "ChargeFrequency",
    (c.day + 1)::timestamp AT TIME ZONE 'UTC' AS "ChargePeriodEnd",
    c.day::timestamp AT TIME ZONE 'UTC' AS "ChargePeriodStart",
    c.quantity::numeric AS "ConsumedQuantity",
    'Tokens'::text AS "ConsumedUnit",
    c.cost AS "ContractedCost",
    c.cost AS "EffectiveCost",
    c.provider AS "HostProviderName",
    c.provider AS "InvoiceIssuerName",
    c.cost AS "ListCost",
    c.quantity::numeric AS "PricingQuantity",
    'Tokens'::text AS "PricingUnit",
    c.model AS "ResourceId",
    c.model AS "ResourceName",
    'Model'::text AS "ResourceType",
    'AI and Machine Learning'::text AS "ServiceCategory",
    'agentgateway'::text AS "ServiceName",
    c.provider AS "ServiceProviderName",
    'Generative AI'::text AS "ServiceSubcategory",
    c.real_model || '/' || c.sku AS "SkuId",
    c.meter AS "SkuMeter",
    jsonb_strip_nulls(jsonb_build_object(
        'ModelId', c.real_model,
        'TokenDirection', c.direction,
        'TokenCacheAction', c.cache_action
    )) AS "SkuPriceDetails",
    c.real_model || '/' || c.sku AS "SkuPriceId",
    c.tags AS "Tags",
    NULL::text AS "CredentialId",
    c.caller_kind || ':' || c.caller_id AS "PrincipalId",
    jsonb_build_array(jsonb_build_object(
        'key', 'Principal',
        'value', jsonb_strip_nulls(jsonb_build_object(
            'Type', CASE c.caller_kind
                WHEN 'person' THEN 'User'
                WHEN 'machine' THEN 'Service Account'
                WHEN 'virtual_key' THEN 'API Key'
                WHEN 'agent' THEN 'Agent'
            END,
            'Name', CASE WHEN c.caller_kind IN ('virtual_key', 'agent') THEN c.caller_id END
        ))
    )) AS "RequesterDetails",
    c.gateway AS "SubAccountId",
    coalesce(
        nullif(current_setting('agentgateway_portal.gateway_display_names', true), '')::jsonb ->> c.gateway,
        c.gateway
    ) AS "SubAccountName",
    'Gateway'::text AS "SubAccountType"
FROM focus_token_charge c;
