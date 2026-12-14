SELECT DATE_TRUNC('month', "ChargePeriodStart") AS "ChargePeriodStart", SUM("BilledCost") AS cost 
FROM public.focus_v1_5 
WHERE "Tags" ->> 'agentgateway/cost_center' IN ('{{cost_centre}}') GROUP BY DATE_TRUNC('month', "ChargePeriodStart") ORDER BY cost DESC 
 LIMIT 10000;
