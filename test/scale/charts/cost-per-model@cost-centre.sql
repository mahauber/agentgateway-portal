SELECT "ResourceName" AS "ResourceName", SUM("BilledCost") AS cost, SUM("ConsumedQuantity") AS tokens 
FROM public.focus_v1_5 
WHERE "Tags" ->> 'agentgateway/cost_center' IN ('{{cost_centre}}') GROUP BY "ResourceName" ORDER BY cost DESC 
 LIMIT 1000;
