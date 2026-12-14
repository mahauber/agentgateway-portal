SELECT caller AS caller, model AS model, SUM(input_tokens + output_tokens) AS tokens, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE month >= TO_DATE('{{month}}', 'YYYY-MM-DD') AND month < TO_DATE('{{next_month}}', 'YYYY-MM-DD') AND unpriced_calls > 0 GROUP BY caller, model ORDER BY tokens DESC 
 LIMIT 1000;
