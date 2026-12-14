SELECT "Tags" ->> 'agentgateway/caller' AS caller, SUM("BilledCost") AS cost, SUM("ConsumedQuantity") AS tokens 
FROM public.focus_v1_5 
WHERE "Tags" ->> 'agentgateway/caller_kind' = 'virtual_key' AND "Tags" ->> 'agentgateway/cost_center' IN ('{{cost_centre}}') GROUP BY "Tags" ->> 'agentgateway/caller' ORDER BY cost DESC 
 LIMIT 1000;
