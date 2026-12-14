SELECT "ResourceName" AS "ResourceName", SUM("BilledCost") AS cost, SUM("ConsumedQuantity") AS tokens 
FROM public.focus_v1_5 GROUP BY "ResourceName" ORDER BY cost DESC 
 LIMIT 1000;
