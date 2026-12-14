SELECT "Tags" ->> 'agentgateway/caller' AS caller, "ResourceName" AS "ResourceName", SUM("ConsumedQuantity") AS tokens, SUM("BilledCost") AS cost 
FROM public.focus_v1_5 
WHERE "ChargePeriodStart" >= TO_TIMESTAMP('{{month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "ChargePeriodStart" < TO_TIMESTAMP('{{next_month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "Tags" ->> 'agentgateway/unpriced' = 'true' GROUP BY "Tags" ->> 'agentgateway/caller', "ResourceName" ORDER BY tokens DESC 
 LIMIT 1000;
