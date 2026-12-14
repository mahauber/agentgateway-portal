SELECT "Tags" ->> 'agentgateway/cost_center' AS cost_center, SUM("BilledCost") AS cost 
FROM public.focus_v1_5 GROUP BY "Tags" ->> 'agentgateway/cost_center' ORDER BY cost DESC 
 LIMIT 100;
