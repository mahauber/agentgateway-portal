SELECT "ResourceName" AS "ResourceName", SUM("BilledCost") AS cost, SUM("ConsumedQuantity") AS tokens 
FROM public.focus_v1_5 
WHERE "ChargePeriodStart" >= TO_TIMESTAMP('{{month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') AND "ChargePeriodStart" < TO_TIMESTAMP('{{next_month}} 00:00:00.000000', 'YYYY-MM-DD HH24:MI:SS.US') GROUP BY "ResourceName" ORDER BY cost DESC 
 LIMIT 1000;
