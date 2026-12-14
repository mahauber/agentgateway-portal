SELECT "Tags" ->> 'agentgateway/cost_center' AS cost_center, SUM("BilledCost") AS cost 
FROM public.focus_v1_5 
WHERE "Tags" ->> 'agentgateway/cost_center' IN ('{{cost_centre}}') GROUP BY "Tags" ->> 'agentgateway/cost_center' ORDER BY cost DESC 
 LIMIT 100;
