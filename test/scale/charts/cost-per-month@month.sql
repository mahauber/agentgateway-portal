SELECT DATE_TRUNC('month', month) AS month, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE month >= TO_DATE('{{month}}', 'YYYY-MM-DD') AND month < TO_DATE('{{next_month}}', 'YYYY-MM-DD') GROUP BY DATE_TRUNC('month', month) ORDER BY cost DESC 
 LIMIT 10000;
