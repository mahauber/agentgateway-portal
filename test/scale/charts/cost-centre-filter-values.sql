SELECT "Tags" ->> 'agentgateway/cost_center' AS cost_center 
FROM public.focus_v1_5 GROUP BY "Tags" ->> 'agentgateway/cost_center' ORDER BY "Tags" ->> 'agentgateway/cost_center' ASC 
 LIMIT 1000;
