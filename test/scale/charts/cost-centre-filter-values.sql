SELECT cost_center AS cost_center 
FROM public.usage_monthly GROUP BY cost_center ORDER BY cost_center ASC 
 LIMIT 1000;
