SELECT cost_center AS cost_center, SUM(cost) AS cost 
FROM public.usage_monthly GROUP BY cost_center ORDER BY cost DESC 
 LIMIT 100;
