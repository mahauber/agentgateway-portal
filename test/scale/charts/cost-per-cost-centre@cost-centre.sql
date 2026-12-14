SELECT cost_center AS cost_center, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE cost_center IN ('{{cost_centre}}') GROUP BY cost_center ORDER BY cost DESC 
 LIMIT 100;
