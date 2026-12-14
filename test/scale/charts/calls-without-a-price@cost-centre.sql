SELECT "Tags" ->> 'agentgateway/caller' AS caller, "ResourceName" AS "ResourceName", SUM("ConsumedQuantity") AS tokens, SUM("BilledCost") AS cost 
FROM public.focus_v1_5 
WHERE "Tags" ->> 'agentgateway/unpriced' = 'true' AND "Tags" ->> 'agentgateway/cost_center' IN ('{{cost_centre}}') GROUP BY "Tags" ->> 'agentgateway/caller', "ResourceName" ORDER BY tokens DESC 
 LIMIT 1000;
