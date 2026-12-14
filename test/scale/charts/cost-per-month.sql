SELECT DATE_TRUNC('month', month) AS month, SUM(cost) AS cost 
FROM public.usage_monthly GROUP BY DATE_TRUNC('month', month) ORDER BY cost DESC 
 LIMIT 10000;
