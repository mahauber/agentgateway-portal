SELECT caller AS caller, SUM(cost) AS cost, SUM(input_tokens + output_tokens) AS tokens 
FROM public.usage_monthly 
WHERE caller_kind = 'virtual_key' AND cost_center IN ('{{cost_centre}}') GROUP BY caller ORDER BY cost DESC 
 LIMIT 1000;
