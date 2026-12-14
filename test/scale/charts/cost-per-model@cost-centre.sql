SELECT model AS model, SUM(cost) AS cost, SUM(input_tokens + output_tokens) AS tokens 
FROM public.usage_monthly 
WHERE cost_center IN ('{{cost_centre}}') GROUP BY model ORDER BY cost DESC 
 LIMIT 1000;
