SELECT "Tags" ->> 'agentgateway/caller' AS caller, SUM("BilledCost") AS cost, SUM("ConsumedQuantity") AS tokens 
FROM public.focus_v1_5 
WHERE "ChargePeriodStart" >= TO_TIMESTAMP('{{month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "ChargePeriodStart" < TO_TIMESTAMP('{{next_month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "Tags" ->> 'agentgateway/caller_kind' = 'virtual_key' GROUP BY "Tags" ->> 'agentgateway/caller' ORDER BY cost DESC 
 LIMIT 1000;
