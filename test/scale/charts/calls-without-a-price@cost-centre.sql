SELECT caller AS caller, model AS model, SUM(input_tokens + output_tokens) AS tokens, SUM(cost) AS cost 
FROM public.usage_monthly 
WHERE unpriced_calls > 0 AND cost_center IN ('{{cost_centre}}') GROUP BY caller, model ORDER BY tokens DESC 
 LIMIT 1000;
