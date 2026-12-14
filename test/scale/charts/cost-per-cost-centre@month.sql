SELECT "Tags" ->> 'agentgateway/cost_center' AS cost_center, SUM("BilledCost") AS cost 
FROM public.focus_v1_5 
WHERE "ChargePeriodStart" >= TO_TIMESTAMP('{{month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "ChargePeriodStart" < TO_TIMESTAMP('{{next_month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') GROUP BY "Tags" ->> 'agentgateway/cost_center' ORDER BY cost DESC 
 LIMIT 100;
