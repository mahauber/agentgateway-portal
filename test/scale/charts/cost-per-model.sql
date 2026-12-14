SELECT model AS model, SUM(cost) AS cost, SUM(input_tokens + output_tokens) AS tokens 
FROM public.usage_monthly GROUP BY model ORDER BY cost DESC 
 LIMIT 1000;
