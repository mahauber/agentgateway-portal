SELECT cost_center AS cost_center, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE month >= TO_DATE('{{month}}', 'YYYY-MM-DD') AND month < TO_DATE('{{next_month}}', 'YYYY-MM-DD') GROUP BY cost_center ORDER BY cost DESC 
 LIMIT 100;
