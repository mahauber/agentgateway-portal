SELECT DATE_TRUNC('month', "ChargePeriodStart") AS "ChargePeriodStart", SUM("BilledCost") AS cost 
FROM public.focus_v1_5 GROUP BY DATE_TRUNC('month', "ChargePeriodStart") ORDER BY cost DESC 
 LIMIT 10000;
