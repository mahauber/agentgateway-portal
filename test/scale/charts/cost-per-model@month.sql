SELECT model AS model, SUM(cost) AS cost, SUM(input_tokens + output_tokens) AS tokens 
FROM public.usage_monthly 
WHERE month >= TO_DATE('{{month}}', 'YYYY-MM-DD') AND month < TO_DATE('{{next_month}}', 'YYYY-MM-DD') GROUP BY model ORDER BY cost DESC 
 LIMIT 1000;
