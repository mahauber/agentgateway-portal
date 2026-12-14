SELECT caller AS caller, SUM(cost) AS cost, SUM(input_tokens + output_tokens) AS tokens 
FROM public.usage_monthly 
WHERE month >= TO_DATE('{{month}}', 'YYYY-MM-DD') AND month < TO_DATE('{{next_month}}', 'YYYY-MM-DD') AND caller_kind = 'virtual_key' GROUP BY caller ORDER BY cost DESC 
 LIMIT 1000;
