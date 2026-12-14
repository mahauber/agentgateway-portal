SELECT DATE_TRUNC('month', month) AS month, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE cost_center IN ('{{cost_centre}}') GROUP BY DATE_TRUNC('month', month) ORDER BY cost DESC 
 LIMIT 10000;
